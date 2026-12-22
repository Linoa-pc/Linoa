package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	maxE2EEEnvelopeBytes = 1 << 20
	maxE2EERecipients    = 100
	e2eeContentTypeMLS   = "application/mls"
)

// ---- Identity key, device keys, certificates ----

type IdentityKeyBody struct {
	KeyID     string `json:"key_id"`
	Alg       string `json:"alg"`
	PublicKey string `json:"public_key"`
	CreatedAt string `json:"created_at"`
}

type IdentityKeyInput struct {
	IdentityKey *IdentityKeyBody `json:"identity_key"`
	Proof       *struct {
		Alg   string `json:"alg"`
		Value string `json:"value"`
	} `json:"proof"`
}

// RegisterIdentityKey verifies the possession proof and stores the user's master identity key.
func (s *Service) RegisterIdentityKey(ctx context.Context, actor *store.User, in IdentityKeyInput) error {
	if actor == nil {
		return ErrForbidden
	}
	if in.IdentityKey == nil || in.Proof == nil {
		return fmt.Errorf("%w: identity_key and proof are required", ErrInvalid)
	}
	ik := in.IdentityKey
	if ik.Alg != "ed25519" || in.Proof.Alg != "ed25519" {
		return fmt.Errorf("%w: alg must be ed25519", ErrInvalid)
	}
	if !ulid.ValidID("ikey", ik.KeyID) {
		return fmt.Errorf("%w: invalid identity key_id", ErrInvalid)
	}
	pub, err := signing.PublicKeyFromBase64(ik.PublicKey)
	if err != nil {
		return fmt.Errorf("%w: invalid identity public_key", ErrInvalid)
	}
	if _, perr := time.Parse(time.RFC3339Nano, ik.CreatedAt); perr != nil {
		return fmt.Errorf("%w: invalid created_at", ErrInvalid)
	}
	coreObj := map[string]any{
		"kind":       "linoa.identity_key.v1",
		"handle":     s.userHandle(actor),
		"key_id":     ik.KeyID,
		"public_key": ik.PublicKey,
		"created_at": ik.CreatedAt,
	}
	canon, err := jcs.Canonicalize(coreObj)
	if err != nil {
		return fmt.Errorf("%w: canonicalization failed", ErrInvalid)
	}
	if err := signing.VerifyRaw(pub, canon, in.Proof.Value); err != nil {
		return fmt.Errorf("%w: identity key proof is invalid", ErrInvalid)
	}
	// A user has one portable identity key. Do not let another device or
	// session silently replace it (which would break actor signatures and
	// device certificates on existing devices). Re-registering the same key is
	// idempotent; changing it requires deleting the old key first.
	if actor.IdentityKeyJSON != nil && strings.TrimSpace(*actor.IdentityKeyJSON) != "" {
		var existing IdentityKeyBody
		if err := json.Unmarshal([]byte(*actor.IdentityKeyJSON), &existing); err == nil {
			if existing.KeyID != ik.KeyID || existing.PublicKey != ik.PublicKey {
				return fmt.Errorf("%w: an identity key is already registered; delete it before registering a different key", ErrConflict)
			}
		}
	}
	raw, err := json.Marshal(map[string]any{"key_id": ik.KeyID, "alg": "ed25519", "public_key": ik.PublicKey, "created_at": ik.CreatedAt})
	if err != nil {
		return err
	}
	encoded := string(raw)
	return mapStoreErr(s.st.SetUserIdentityKey(ctx, actor.UserID, &encoded))
}

// RemoveIdentityKey deletes the user's registered identity key.
func (s *Service) RemoveIdentityKey(ctx context.Context, actor *store.User) error {
	if actor == nil {
		return ErrForbidden
	}
	return mapStoreErr(s.st.SetUserIdentityKey(ctx, actor.UserID, nil))
}

// DeviceKeyResult is returned when a device publishes its signing key.
type DeviceKeyResult struct {
	DeviceID    string `json:"device_id"`
	DeviceKeyID string `json:"device_key_id"`
	IdentityKey string `json:"identity_key"`
}

// PublishDeviceKey registers the device's public signing key and mints a device_key_id.
func (s *Service) PublishDeviceKey(ctx context.Context, actor *store.User, deviceID, identityKey string) (*DeviceKeyResult, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	dev, err := s.st.GetDevice(ctx, deviceID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if dev.UserID != actor.UserID || dev.RevokedAt != nil {
		return nil, ErrForbidden
	}
	if _, err := signing.PublicKeyFromBase64(identityKey); err != nil {
		return nil, fmt.Errorf("%w: identity_key must be a base64url Ed25519 public key", ErrInvalid)
	}
	keyID := ""
	if dev.DeviceKeyID != nil {
		keyID = *dev.DeviceKeyID
	}
	if keyID == "" {
		keyID = ulid.New("dkey")
	}
	if err := s.st.SetDeviceKey(ctx, actor.UserID, deviceID, keyID, identityKey); err != nil {
		return nil, mapStoreErr(err)
	}
	return &DeviceKeyResult{DeviceID: deviceID, DeviceKeyID: keyID, IdentityKey: identityKey}, nil
}

// PublishDeviceCertificate verifies and stores a device certificate cross-signed by the user's identity key.
func (s *Service) PublishDeviceCertificate(ctx context.Context, actor *store.User, sessionDeviceID, deviceID string, certRaw json.RawMessage) error {
	if actor == nil {
		return ErrForbidden
	}
	if sessionDeviceID != deviceID {
		return fmt.Errorf("%w: certificate must be uploaded by the session bound to that device", ErrForbidden)
	}
	dev, err := s.st.GetDevice(ctx, deviceID)
	if err != nil {
		return mapStoreErr(err)
	}
	if dev.UserID != actor.UserID || dev.RevokedAt != nil {
		return ErrForbidden
	}
	if actor.IdentityKeyJSON == nil {
		return fmt.Errorf("%w: register an identity key first", ErrInvalid)
	}
	var master IdentityKeyBody
	if err := json.Unmarshal([]byte(*actor.IdentityKeyJSON), &master); err != nil {
		return fmt.Errorf("%w: stored identity key is invalid", ErrInvalid)
	}
	var cert struct {
		Statement struct {
			Kind        string `json:"kind"`
			Handle      string `json:"handle"`
			DeviceID    string `json:"device_id"`
			DeviceKeyID string `json:"device_key_id"`
			IdentityKey string `json:"identity_key"`
			CreatedAt   string `json:"created_at"`
		} `json:"statement"`
		Signature struct {
			KeyID string `json:"key_id"`
			Alg   string `json:"alg"`
			Value string `json:"value"`
		} `json:"signature"`
	}
	if err := json.Unmarshal(certRaw, &cert); err != nil {
		return fmt.Errorf("%w: malformed device certificate", ErrInvalid)
	}
	stmt := cert.Statement
	if stmt.Kind != "linoa.device_cert.v1" || stmt.Handle != s.userHandle(actor) || stmt.DeviceID != deviceID {
		return fmt.Errorf("%w: certificate statement does not match this device", ErrInvalid)
	}
	if dev.DeviceKeyID == nil || dev.DeviceKey == nil || stmt.DeviceKeyID != *dev.DeviceKeyID || stmt.IdentityKey != *dev.DeviceKey {
		return fmt.Errorf("%w: certificate does not match the device key record", ErrInvalid)
	}
	if cert.Signature.KeyID != master.KeyID || cert.Signature.Alg != "ed25519" {
		return fmt.Errorf("%w: certificate must be signed by the registered identity key", ErrInvalid)
	}
	if _, err := time.Parse(time.RFC3339Nano, stmt.CreatedAt); err != nil {
		return fmt.Errorf("%w: invalid certificate created_at", ErrInvalid)
	}
	pub, err := signing.PublicKeyFromBase64(master.PublicKey)
	if err != nil {
		return fmt.Errorf("%w: stored identity key is invalid", ErrInvalid)
	}
	canon, err := jcs.Canonicalize(map[string]any{
		"kind":          stmt.Kind,
		"handle":        stmt.Handle,
		"device_id":     stmt.DeviceID,
		"device_key_id": stmt.DeviceKeyID,
		"identity_key":  stmt.IdentityKey,
		"created_at":    stmt.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("%w: canonicalization failed", ErrInvalid)
	}
	if err := signing.VerifyRaw(pub, canon, cert.Signature.Value); err != nil {
		return fmt.Errorf("%w: device certificate signature is invalid", ErrInvalid)
	}
	return mapStoreErr(s.st.SetDeviceCertificate(ctx, actor.UserID, deviceID, string(certRaw)))
}

// ---- KeyPackage publish / list / claim ----

type KeyPackagesInput struct {
	KeyPackages          []string `json:"key_packages"`
	LastResortKeyPackage *string  `json:"last_resort_key_package"`
}

// PublishKeyPackages stores opaque MLS KeyPackages for a device of the authenticated user.
func (s *Service) PublishKeyPackages(ctx context.Context, actor *store.User, sessionDeviceID, deviceID string, in KeyPackagesInput) error {
	if actor == nil {
		return ErrForbidden
	}
	if sessionDeviceID != deviceID {
		return fmt.Errorf("%w: key packages must be uploaded by the session bound to that device", ErrForbidden)
	}
	dev, err := s.st.GetDevice(ctx, deviceID)
	if err != nil {
		return mapStoreErr(err)
	}
	if dev.UserID != actor.UserID || dev.RevokedAt != nil {
		return ErrForbidden
	}
	if len(in.KeyPackages) > 100 {
		return fmt.Errorf("%w: too many key packages in one request", ErrInvalid)
	}
	oneTime := make([]string, 0, len(in.KeyPackages))
	validatePkg := func(pkg string) error {
		if pkg == "" || len(pkg) > 16384 {
			return fmt.Errorf("%w: invalid key package", ErrInvalid)
		}
		b, derr := signing.Decode(pkg)
		if derr != nil || len(b) == 0 {
			return fmt.Errorf("%w: key package must be unpadded base64url", ErrInvalid)
		}
		return nil
	}
	for _, pkg := range in.KeyPackages {
		if err := validatePkg(pkg); err != nil {
			return err
		}
		oneTime = append(oneTime, pkg)
	}
	if in.LastResortKeyPackage != nil {
		if err := validatePkg(*in.LastResortKeyPackage); err != nil {
			return err
		}
	}
	if len(oneTime) == 0 && in.LastResortKeyPackage == nil {
		return fmt.Errorf("%w: no key packages supplied", ErrInvalid)
	}
	return mapStoreErr(s.st.AddKeyPackages(ctx, actor.UserID, deviceID, oneTime, in.LastResortKeyPackage, time.Now().UTC()))
}

// ListE2EEUser returns a target user's device list without consuming KeyPackages.
func (s *Service) ListE2EEUser(ctx context.Context, actor *store.User, rawHandle string) (*federation.E2EEUserResponse, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	localpart, server, err := s.splitUserHandleLoose(rawHandle)
	if err != nil {
		return nil, err
	}
	if server == s.serverName {
		return s.localE2EEView(ctx, localpart)
	}
	resp, ferr := s.fed.GetE2EEUser(ctx, server, localpart)
	if ferr != nil {
		return nil, mapFederationError(ferr)
	}
	if resp.Devices == nil {
		resp.Devices = []federation.E2EEDevice{}
	}
	return resp, nil
}

// HostE2EEUser handles GET /federation/v1/users/{localpart}/e2ee.
func (s *Service) HostE2EEUser(ctx context.Context, caller, rawLocalpart string) (*federation.E2EEUserResponse, error) {
	localpart := handle.NormalizeLocalpart(rawLocalpart)
	if err := handle.ValidateUserLocalpart(localpart); err != nil {
		return nil, ErrNotFound
	}
	return s.localE2EEView(ctx, localpart)
}

func (s *Service) localE2EEView(ctx context.Context, localpart string) (*federation.E2EEUserResponse, error) {
	u, err := s.st.GetUserByLocalpart(ctx, localpart)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if u.DeletedAt != nil {
		return nil, ErrNotFound
	}
	devs, err := s.st.ListE2EEDevices(ctx, u.UserID)
	if err != nil {
		return nil, err
	}
	out := &federation.E2EEUserResponse{User: s.userHandle(u), Devices: make([]federation.E2EEDevice, 0, len(devs))}
	for _, d := range devs {
		item := federation.E2EEDevice{
			DeviceID: d.DeviceID, Name: d.Name, Revoked: d.Revoked,
			DeviceKeyID: d.DeviceKeyID, IdentityKey: d.IdentityKey,
			KeyPackageCount: d.KeyPackageCount, LastResortAvailable: d.LastResortAvailable, CreatedAt: d.CreatedAt,
		}
		if d.IdentityCert != nil {
			item.IdentityCert = json.RawMessage(*d.IdentityCert)
		}
		out.Devices = append(out.Devices, item)
	}
	return out, nil
}

func (s *Service) splitUserHandleLoose(raw string) (localpart, server string, err error) {
	raw = strings.TrimSpace(raw)
	lp, srv, ok := handle.Split(raw)
	if !ok {
		return "", "", fmt.Errorf("%w: handle must be localpart@server", ErrInvalid)
	}
	lp = handle.NormalizeLocalpart(lp)
	if verr := handle.ValidateUserLocalpart(lp); verr != nil {
		return "", "", ErrNotFound
	}
	if verr := validateServerName(srv); verr != nil {
		return "", "", fmt.Errorf("%w: invalid server in handle", ErrInvalid)
	}
	return lp, srv, nil
}

func validateServerName(srv string) error {
	if srv == "" || len(srv) > 255 {
		return errors.New("invalid server")
	}
	for _, r := range srv {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("invalid server")
		}
		switch r {
		case '/', '@', '\\', '?', '#':
			return errors.New("invalid server")
		}
	}
	return nil
}

func (s *Service) localClaimKeyPackages(ctx context.Context, claimingServer, targetHandle, localpart, claimID, deviceID string, count int, now time.Time) (*federation.ClaimKeyPackagesResponse, error) {
	u, err := s.st.GetUserByLocalpart(ctx, localpart)
	if err != nil {
		return nil, ErrKeyPackagesUnavailable
	}
	if u.DeletedAt != nil {
		return nil, ErrKeyPackagesUnavailable
	}
	res, err := s.st.ClaimKeyPackages(ctx, claimingServer, targetHandle, u.UserID, claimID, deviceID, count, now)
	if err != nil {
		if errors.Is(err, store.ErrRateLimited) {
			return nil, ErrRateLimited
		}
		if errors.Is(err, store.ErrKeyPackagesUnavailable) || errors.Is(err, store.ErrNotFound) {
			return nil, ErrKeyPackagesUnavailable
		}
		return nil, err
	}
	return &federation.ClaimKeyPackagesResponse{ClaimID: res.ClaimID, DeviceID: res.DeviceID, KeyPackages: res.KeyPackages, LastResort: res.LastResort}, nil
}

// ClaimKeyPackages claims one-time KeyPackages for a (local or remote) user via the caller's home server.
func (s *Service) ClaimKeyPackages(ctx context.Context, actor *store.User, rawHandle string, req federation.ClaimKeyPackagesRequest) (*federation.ClaimKeyPackagesResponse, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	localpart, server, err := s.splitUserHandleLoose(rawHandle)
	if err != nil {
		return nil, err
	}
	count := req.Count
	if count == 0 {
		count = 1
	}
	if count < 1 || count > 10 {
		return nil, fmt.Errorf("%w: count must be between 1 and 10", ErrInvalid)
	}
	if !ulid.ValidID("dev", req.DeviceID) {
		return nil, fmt.Errorf("%w: invalid device_id", ErrInvalid)
	}
	claimID := strings.TrimSpace(req.ClaimID)
	if claimID == "" {
		claimID = ulid.New("clm")
	}
	if !ulid.ValidID("clm", claimID) {
		return nil, fmt.Errorf("%w: invalid claim_id", ErrInvalid)
	}
	if server == s.serverName {
		return s.localClaimKeyPackages(ctx, s.serverName, handle.Format(localpart, s.serverName), localpart, claimID, req.DeviceID, count, time.Now().UTC())
	}
	resp, ferr := s.fed.ClaimKeyPackages(ctx, server, localpart, federation.ClaimKeyPackagesRequest{ClaimID: claimID, DeviceID: req.DeviceID, Count: count})
	if ferr != nil {
		return nil, mapFederationError(ferr)
	}
	if resp.KeyPackages == nil {
		resp.KeyPackages = []string{}
	}
	return resp, nil
}

// HostClaimKeyPackages handles POST /federation/v1/users/{localpart}/e2ee/key-packages/claim.
func (s *Service) HostClaimKeyPackages(ctx context.Context, caller, rawLocalpart string, req federation.ClaimKeyPackagesRequest) (*federation.ClaimKeyPackagesResponse, error) {
	localpart := handle.NormalizeLocalpart(rawLocalpart)
	if err := handle.ValidateUserLocalpart(localpart); err != nil {
		return nil, ErrKeyPackagesUnavailable
	}
	count := req.Count
	if count == 0 {
		count = 1
	}
	if count < 1 || count > 10 {
		return nil, fmt.Errorf("%w: count must be between 1 and 10", ErrInvalid)
	}
	if !ulid.ValidID("dev", req.DeviceID) {
		return nil, fmt.Errorf("%w: invalid device_id", ErrInvalid)
	}
	if !ulid.ValidID("clm", req.ClaimID) {
		return nil, fmt.Errorf("%w: invalid claim_id", ErrInvalid)
	}
	return s.localClaimKeyPackages(ctx, caller, handle.Format(localpart, s.serverName), localpart, req.ClaimID, req.DeviceID, count, time.Now().UTC())
}

// ---- Envelope sending, sequencing and delivery ----

type SendEnvelopeInput struct {
	ConversationID string   `json:"conversation_id"`
	Sequencer      string   `json:"sequencer"`
	SenderDeviceID string   `json:"sender_device_id"`
	Recipients     []string `json:"recipients"`
	Epoch          int64    `json:"epoch"`
	ContentType    string   `json:"content_type"`
	Ciphertext     string   `json:"ciphertext"`
}

type EnvelopeAck struct {
	EnvelopeID  string `json:"envelope_id"`
	Sequencer   string `json:"sequencer"`
	EnvelopeSeq int64  `json:"envelope_seq"`
}

func normalizeAndValidateEnvelope(env *store.SequencedEnvelope, requireSeq bool) error {
	if !ulid.ValidID("env", env.EnvelopeID) {
		return fmt.Errorf("%w: invalid envelope_id", ErrInvalid)
	}
	if !ulid.ValidID("dm", env.ConversationID) {
		return fmt.Errorf("%w: invalid conversation_id", ErrInvalid)
	}
	if err := validateServerName(env.Sequencer); err != nil {
		return fmt.Errorf("%w: invalid sequencer", ErrInvalid)
	}
	if requireSeq && env.EnvelopeSeq < 1 {
		return fmt.Errorf("%w: invalid envelope_seq", ErrInvalid)
	}
	sender, err := normalizeE2EEHandle(env.Sender)
	if err != nil {
		return err
	}
	env.Sender = sender
	if !ulid.ValidID("dev", env.SenderDeviceID) {
		return fmt.Errorf("%w: invalid sender_device_id", ErrInvalid)
	}
	if len(env.Recipients) == 0 || len(env.Recipients) > maxE2EERecipients {
		return fmt.Errorf("%w: recipients must contain 1-%d handles", ErrInvalid, maxE2EERecipients)
	}
	seen := map[string]bool{}
	recips := make([]string, 0, len(env.Recipients))
	for _, r := range env.Recipients {
		h, herr := normalizeE2EEHandle(r)
		if herr != nil {
			return herr
		}
		if !seen[h] {
			seen[h] = true
			recips = append(recips, h)
		}
	}
	env.Recipients = recips
	if env.Epoch < 0 {
		return fmt.Errorf("%w: epoch must be >= 0", ErrInvalid)
	}
	if env.ContentType == "" || len(env.ContentType) > 128 {
		return fmt.Errorf("%w: invalid content_type", ErrInvalid)
	}
	for _, r := range env.ContentType {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: invalid content_type", ErrInvalid)
		}
	}
	raw, derr := signing.Decode(env.Ciphertext)
	if derr != nil || len(raw) == 0 {
		return fmt.Errorf("%w: ciphertext must be non-empty unpadded base64url", ErrInvalid)
	}
	if len(raw) > maxE2EEEnvelopeBytes {
		return fmt.Errorf("%w: ciphertext exceeds maximum envelope size", ErrInvalid)
	}
	if _, perr := time.Parse(time.RFC3339Nano, env.CreatedAt); perr != nil {
		return fmt.Errorf("%w: invalid created_at", ErrInvalid)
	}
	return nil
}

func normalizeE2EEHandle(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	lp, srv, ok := handle.Split(raw)
	if !ok {
		return "", fmt.Errorf("%w: invalid handle", ErrInvalid)
	}
	lp = handle.NormalizeLocalpart(lp)
	if err := handle.ValidateUserLocalpart(lp); err != nil {
		return "", fmt.Errorf("%w: invalid user handle", ErrInvalid)
	}
	if err := validateServerName(srv); err != nil {
		return "", fmt.Errorf("%w: invalid server in handle", ErrInvalid)
	}
	return handle.Format(lp, srv), nil
}

// SendEnvelope is the client-facing send path: authenticate, validate, and
// either sequence locally or forward to the conversation's sequencer.
func (s *Service) SendEnvelope(ctx context.Context, actor *store.User, in SendEnvelopeInput, idempotencyKey string) (*EnvelopeAck, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	dev, err := s.st.GetDevice(ctx, in.SenderDeviceID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if dev.UserID != actor.UserID || dev.RevokedAt != nil {
		return nil, ErrForbidden
	}
	envID := ""
	if idempotencyKey != "" {
		envID = ulid.Deterministic("env", s.userHandle(actor)+"\n"+idempotencyKey)
	} else {
		envID = ulid.New("env")
	}
	now := time.Now().UTC()
	env := &store.SequencedEnvelope{
		EnvelopeID: envID, ConversationID: in.ConversationID, Sequencer: in.Sequencer,
		Sender: s.userHandle(actor), SenderDeviceID: in.SenderDeviceID, Recipients: in.Recipients,
		Epoch: in.Epoch, ContentType: in.ContentType, Ciphertext: in.Ciphertext, CreatedAt: nowStamp(),
	}
	if err := normalizeAndValidateEnvelope(env, false); err != nil {
		return nil, err
	}
	if env.Sequencer == s.serverName {
		dup, localStored, err := s.st.SequenceEnvelope(ctx, env, now)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if !dup && localStored > 0 {
			s.wakeE2EEHandles(ctx, env.Recipients, env.Sender)
		}
	} else {
		req := federation.SubmitEnvelopeRequest{
			EnvelopeID: env.EnvelopeID, ConversationID: env.ConversationID, Sequencer: env.Sequencer,
			Sender: env.Sender, SenderDeviceID: env.SenderDeviceID, Recipients: env.Recipients,
			Epoch: env.Epoch, ContentType: env.ContentType, Ciphertext: env.Ciphertext, CreatedAt: env.CreatedAt,
		}
		resp, ferr := s.fed.SubmitEnvelope(ctx, env.Sequencer, req)
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		env.EnvelopeSeq = resp.EnvelopeSeq
	}
	_ = s.st.RecordOutboundPeers(ctx, env.Sender, env.Recipients, now)
	return &EnvelopeAck{EnvelopeID: env.EnvelopeID, Sequencer: env.Sequencer, EnvelopeSeq: env.EnvelopeSeq}, nil
}

// HostSubmitEnvelope handles POST /federation/v1/e2ee/envelopes on the sequencer.
func (s *Service) HostSubmitEnvelope(ctx context.Context, caller string, req federation.SubmitEnvelopeRequest) (int64, bool, error) {
	senderLocal, senderServer, ok := handle.Split(req.Sender)
	if !ok || handle.NormalizeLocalpart(senderLocal) == "" || senderServer != caller {
		return 0, false, fmt.Errorf("%w: caller must be the sender's home server", ErrForbidden)
	}
	if req.Sequencer != s.serverName {
		return 0, false, fmt.Errorf("%w: this server is not the envelope's sequencer", ErrForbidden)
	}
	env := &store.SequencedEnvelope{
		EnvelopeID: req.EnvelopeID, ConversationID: req.ConversationID, Sequencer: req.Sequencer,
		Sender: req.Sender, SenderDeviceID: req.SenderDeviceID, Recipients: req.Recipients,
		Epoch: req.Epoch, ContentType: req.ContentType, Ciphertext: req.Ciphertext, CreatedAt: req.CreatedAt,
	}
	if err := normalizeAndValidateEnvelope(env, false); err != nil {
		return 0, false, err
	}
	dup, localStored, err := s.st.SequenceEnvelope(ctx, env, time.Now().UTC())
	if err != nil {
		return 0, false, mapStoreErr(err)
	}
	if !dup && localStored > 0 {
		s.wakeE2EEHandles(ctx, env.Recipients, env.Sender)
	}
	return env.EnvelopeSeq, dup, nil
}

// HostDeliverEnvelope handles POST /federation/v1/e2ee/deliver on a recipient home server.
func (s *Service) HostDeliverEnvelope(ctx context.Context, caller string, req federation.SubmitEnvelopeRequest) error {
	if req.Sequencer == "" || caller != req.Sequencer {
		return fmt.Errorf("%w: only the envelope's sequencer may deliver envelopes here", ErrForbidden)
	}
	env := &store.SequencedEnvelope{
		EnvelopeID: req.EnvelopeID, ConversationID: req.ConversationID, Sequencer: req.Sequencer, EnvelopeSeq: req.EnvelopeSeq,
		Sender: req.Sender, SenderDeviceID: req.SenderDeviceID, Recipients: req.Recipients,
		Epoch: req.Epoch, ContentType: req.ContentType, Ciphertext: req.Ciphertext, CreatedAt: req.CreatedAt,
	}
	if err := normalizeAndValidateEnvelope(env, true); err != nil {
		return err
	}
	for _, r := range env.Recipients {
		_, srv, _ := handle.Split(r)
		if srv != s.serverName {
			return fmt.Errorf("%w: recipient %q is not local", ErrInvalid, r)
		}
	}
	stored, duplicate, err := s.st.DeliverEnvelopeLocally(ctx, env, s.serverName, time.Now().UTC())
	if err != nil {
		return err
	}
	if duplicate {
		return nil
	}
	if stored == 0 {
		return ErrDMBlocked
	}
	s.wakeE2EEHandles(ctx, env.Recipients, env.Sender)
	return nil
}

// ProcessE2EEDeliveriesOnce fans out pending sequenced envelopes to recipient home servers.
func (s *Service) ProcessE2EEDeliveriesOnce(ctx context.Context) error {
	now := time.Now().UTC()
	pending, err := s.st.ListPendingE2EEDeliveries(ctx, now, 50)
	if err != nil {
		return err
	}
	for _, d := range pending {
		env, gerr := s.st.GetEnvelopeByID(ctx, d.EnvelopeID)
		if gerr != nil {
			_ = s.st.MarkE2EEDeliveryFailed(ctx, d.ID, "envelope missing")
			continue
		}
		var recipients []string
		if jerr := json.Unmarshal([]byte(d.RecipientsJSON), &recipients); jerr != nil {
			_ = s.st.MarkE2EEDeliveryFailed(ctx, d.ID, "invalid recipients")
			continue
		}
		req := federation.SubmitEnvelopeRequest{
			EnvelopeID: env.EnvelopeID, ConversationID: env.ConversationID, Sequencer: env.Sequencer, EnvelopeSeq: env.EnvelopeSeq,
			Sender: env.Sender, SenderDeviceID: env.SenderDeviceID, Recipients: recipients,
			Epoch: env.Epoch, ContentType: env.ContentType, Ciphertext: env.Ciphertext, CreatedAt: env.CreatedAt,
		}
		derr := s.fed.DeliverEnvelope(ctx, d.Destination, req)
		if derr == nil {
			_ = s.st.MarkE2EEDeliveryDone(ctx, d.ID)
			continue
		}
		var ae *federation.APIError
		if errors.As(derr, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != 429 && ae.Status != 408 {
			_ = s.st.MarkE2EEDeliveryFailed(ctx, d.ID, derr.Error())
			continue
		}
		if createdAt, perr := time.Parse(time.RFC3339Nano, d.CreatedAt); perr == nil {
			if now.Sub(createdAt) > 24*time.Hour {
				_ = s.st.MarkE2EEDeliveryFailed(ctx, d.ID, "retention expired: "+derr.Error())
				continue
			}
		}
		attempts := d.Attempts + 1
		shift := attempts
		if shift > 6 {
			shift = 6
		}
		next := now.Add(time.Duration(1<<uint(shift)) * time.Second)
		_ = s.st.MarkE2EEDeliveryRetry(ctx, d.ID, attempts, next, derr.Error())
	}
	return nil
}

// ---- Mailbox, acknowledgements, DM requests and peer policy ----

type EnvelopePage struct {
	Envelopes  []json.RawMessage `json:"envelopes"`
	NextCursor string            `json:"next_cursor"`
}

func parseMailboxCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	if !strings.HasPrefix(cursor, "c") {
		return 0, fmt.Errorf("%w: invalid cursor", ErrInvalid)
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(cursor, "c"), 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("%w: invalid cursor", ErrInvalid)
	}
	return id, nil
}

// PullEnvelopes returns accepted inbound mailbox envelopes for the authenticated user.
func (s *Service) PullEnvelopes(ctx context.Context, actor *store.User, cursor string, limit int) (*EnvelopePage, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	after, err := parseMailboxCursor(cursor)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.st.ListMailbox(ctx, s.userHandle(actor), after, limit, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	page := &EnvelopePage{Envelopes: make([]json.RawMessage, 0, len(rows)), NextCursor: cursor}
	if page.NextCursor == "" {
		page.NextCursor = "c0"
	}
	for _, r := range rows {
		page.Envelopes = append(page.Envelopes, json.RawMessage(r.EnvelopeJSON))
		page.NextCursor = "c" + strconv.FormatInt(r.ID, 10)
	}
	return page, nil
}

// AckEnvelopes acknowledges envelope receipt for the session's device.
func (s *Service) AckEnvelopes(ctx context.Context, actor *store.User, deviceID string, envelopeIDs []string) error {
	if actor == nil {
		return ErrForbidden
	}
	if len(envelopeIDs) > 500 {
		return fmt.Errorf("%w: at most 500 envelope_ids per request", ErrInvalid)
	}
	if deviceID == "" {
		return ErrForbidden
	}
	return s.st.AckMailboxEnvelopes(ctx, actor.UserID, s.userHandle(actor), deviceID, envelopeIDs, time.Now().UTC())
}

type RequestView struct {
	Handle        string `json:"handle"`
	SenderServer  string `json:"sender_server"`
	EnvelopeCount int    `json:"envelope_count"`
	FirstReceived string `json:"first_received_at"`
}

// ListDMRequests lists quarantined senders for the authenticated user.
func (s *Service) ListDMRequests(ctx context.Context, actor *store.User) ([]RequestView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	rows, err := s.st.ListE2EERequests(ctx, s.userHandle(actor))
	if err != nil {
		return nil, err
	}
	out := make([]RequestView, 0, len(rows))
	for _, r := range rows {
		out = append(out, RequestView{Handle: r.Handle, SenderServer: r.SenderServer, EnvelopeCount: r.EnvelopeCount, FirstReceived: r.FirstReceivedAt})
	}
	return out, nil
}

func normalizePeerHandle(raw string) (string, error) {
	h, err := normalizeE2EEHandle(raw)
	if err != nil {
		return "", err
	}
	return h, nil
}

// AcceptDMRequest moves quarantined envelopes into the mailbox and allowlists the sender.
func (s *Service) AcceptDMRequest(ctx context.Context, actor *store.User, senderRaw string) error {
	if actor == nil {
		return ErrForbidden
	}
	peer, err := normalizePeerHandle(senderRaw)
	if err != nil {
		return err
	}
	return s.st.AcceptRequest(ctx, s.userHandle(actor), peer, time.Now().UTC())
}

// RejectDMRequest deletes quarantined envelopes and blocklists the sender.
func (s *Service) RejectDMRequest(ctx context.Context, actor *store.User, senderRaw string) error {
	if actor == nil {
		return ErrForbidden
	}
	peer, err := normalizePeerHandle(senderRaw)
	if err != nil {
		return err
	}
	return s.st.RejectRequest(ctx, s.userHandle(actor), peer, time.Now().UTC())
}

// SetPeerBlock adds or removes a peer from the user's DM blocklist.
func (s *Service) SetPeerBlock(ctx context.Context, actor *store.User, peerRaw string, blocked bool) error {
	if actor == nil {
		return ErrForbidden
	}
	peer, err := normalizePeerHandle(peerRaw)
	if err != nil {
		return err
	}
	return s.st.SetPeerBlock(ctx, s.userHandle(actor), peer, blocked, time.Now().UTC())
}
