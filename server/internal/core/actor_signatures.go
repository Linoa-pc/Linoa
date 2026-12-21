package core

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const actorIdentityCacheTTL = 10 * time.Minute

type cachedActorIdentity struct {
	keyID     string
	pub       ed25519.PublicKey
	fetchedAt time.Time
}

func parseIdentityKeyBody(raw []byte) (string, ed25519.PublicKey, error) {
	var ik struct {
		KeyID     string `json:"key_id"`
		Alg       string `json:"alg"`
		PublicKey string `json:"public_key"`
	}
	if err := json.Unmarshal(raw, &ik); err != nil {
		return "", nil, fmt.Errorf("invalid identity key JSON")
	}
	if !ulid.ValidID("ikey", ik.KeyID) || ik.Alg != "ed25519" || ik.PublicKey == "" {
		return "", nil, fmt.Errorf("invalid identity key")
	}
	pub, err := signing.PublicKeyFromBase64(ik.PublicKey)
	if err != nil {
		return "", nil, fmt.Errorf("invalid identity public key")
	}
	return ik.KeyID, pub, nil
}

// actorIdentityKey returns the registered identity key for a local or remote actor.
func (s *Service) actorIdentityKey(ctx context.Context, actorHandle string) (string, ed25519.PublicKey, error) {
	lp, srv, ok := handle.Split(strings.TrimSpace(actorHandle))
	if !ok {
		return "", nil, ErrNotFound
	}
	lp = handle.NormalizeLocalpart(lp)
	server, err := servername.Normalize(srv)
	if err != nil {
		return "", nil, ErrNotFound
	}
	if server == s.serverName {
		u, err := s.st.GetUserByLocalpart(ctx, lp)
		if err != nil {
			return "", nil, mapStoreErr(err)
		}
		if u.DeletedAt != nil || u.IdentityKeyJSON == nil || strings.TrimSpace(*u.IdentityKeyJSON) == "" {
			return "", nil, ErrNotFound
		}
		return parseIdentityKeyBody([]byte(*u.IdentityKeyJSON))
	}

	full := handle.Format(lp, server)
	s.identityMu.Lock()
	if cached, ok := s.identityCache[full]; ok && time.Since(cached.fetchedAt) < actorIdentityCacheTTL {
		s.identityMu.Unlock()
		return cached.keyID, cached.pub, nil
	}
	s.identityMu.Unlock()

	profile, err := s.fed.GetUserProfile(ctx, server, lp)
	if err != nil {
		return "", nil, mapFederationError(err)
	}
	if len(profile.IdentityKey) == 0 || strings.TrimSpace(string(profile.IdentityKey)) == "null" {
		return "", nil, ErrNotFound
	}
	keyID, pub, err := parseIdentityKeyBody(profile.IdentityKey)
	if err != nil {
		return "", nil, err
	}
	s.identityMu.Lock()
	s.identityCache[full] = cachedActorIdentity{keyID: keyID, pub: pub, fetchedAt: time.Now()}
	s.identityMu.Unlock()
	return keyID, pub, nil
}

// isActorSignedEventType reports whether content events of this type may carry
// an optional user identity-key signature.
func isActorSignedEventType(typ string) bool {
	switch typ {
	case "message.created", "message.edited", "message.deleted", "reaction.added", "reaction.removed":
		return true
	}
	return false
}

// verifyActorSignature verifies an optional actor_signature over the content
// event intent. A nil signature is valid because v0.2 keeps it optional.
func (s *Service) verifyActorSignature(ctx context.Context, typ, actor string, channelID *string, payloadSHA string, sig *event.ActorSignature) error {
	if sig == nil {
		return nil
	}
	if !isActorSignedEventType(typ) {
		return fmt.Errorf("%w: actor_signature is only valid on content events", ErrInvalid)
	}
	if sig.Alg != signing.AlgEd25519 || !ulid.ValidID("ikey", sig.KeyID) || sig.Value == "" {
		return fmt.Errorf("%w: malformed actor_signature", ErrInvalid)
	}
	keyID, pub, err := s.actorIdentityKey(ctx, actor)
	if err != nil {
		return fmt.Errorf("%w: cannot verify actor_signature: %v", ErrForbidden, err)
	}
	if keyID != sig.KeyID {
		return fmt.Errorf("%w: actor_signature key_id does not match the registered identity key", ErrForbidden)
	}
	tmp := &event.Event{
		Type:           typ,
		Actor:          actor,
		ChannelID:      channelID,
		PayloadSHA256:  payloadSHA,
		ActorSignature: sig,
	}
	if err := event.VerifyActor(tmp, pub); err != nil {
		return fmt.Errorf("%w: invalid actor_signature", ErrForbidden)
	}
	return nil
}

// verifyActorSignatureForPayload computes the JCS payload hash and verifies an
// optional actor_signature supplied by a client.
func (s *Service) verifyActorSignatureForPayload(ctx context.Context, typ, actor string, channelID *string, payload any, sig *event.ActorSignature) error {
	if sig == nil {
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("core: marshal payload for actor signature: %w", err)
	}
	h, err := event.PayloadHash(b)
	if err != nil {
		return err
	}
	return s.verifyActorSignature(ctx, typ, actor, channelID, h, sig)
}

// verifyFederatedEvent verifies authority/origin signatures and, when present,
// the actor's identity-key signature.
func (s *Service) verifyFederatedEvent(ctx context.Context, ev *event.Event, authorityHost string) error {
	if err := s.fed.VerifyEvent(ctx, ev, authorityHost); err != nil {
		return err
	}
	if ev.ActorSignature != nil {
		if err := s.verifyActorSignature(ctx, ev.Type, ev.Actor, ev.ChannelID, ev.PayloadSHA256, ev.ActorSignature); err != nil {
			return err
		}
	}
	return nil
}
