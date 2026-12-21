package federation

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
)

const (
	requestTimeout     = 10 * time.Second
	descriptorMaxAge   = 5 * time.Minute
	maxResponseBytes   = 8 << 20
	protocolVersionHdr = "0.2"
)

// IsLocalDevServer reports whether the server name points at a loopback host
// where http/ws is allowed for development.
func IsLocalDevServer(server string) bool {
	host := server
	if h, _, err := net.SplitHostPort(server); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// SchemeFor returns "http" for loopback dev servers and "https" otherwise.
func SchemeFor(server string) string {
	if IsLocalDevServer(server) {
		return "http"
	}
	return "https"
}

// GatewaySchemeFor returns "ws" for loopback dev servers and "wss" otherwise.
func GatewaySchemeFor(server string) string {
	if IsLocalDevServer(server) {
		return "ws"
	}
	return "wss"
}

type cachedDescriptor struct {
	desc      *descriptor.Descriptor
	fetchedAt time.Time
}

// Client performs signed federation requests and caches peer descriptors/keys.
type Client struct {
	serverName string
	keyID      string
	priv       ed25519.PrivateKey
	httpClient *http.Client

	mu            sync.Mutex
	cache         map[string]*cachedDescriptor
	trusted       map[string]map[string]string // server -> key_id -> public_key
	seen          map[string]time.Time         // incoming signature -> expiry (replay cache)
	lastTimestamp time.Time
}

func NewClient(serverName, keyID string, priv ed25519.PrivateKey) *Client {
	return &Client{
		serverName: serverName,
		keyID:      keyID,
		priv:       priv,
		httpClient: &http.Client{Timeout: requestTimeout},
		cache:      map[string]*cachedDescriptor{},
		trusted:    map[string]map[string]string{},
		seen:       map[string]time.Time{},
	}
}

// FetchDescriptor retrieves and verifies a peer's server descriptor.
func (c *Client) FetchDescriptor(ctx context.Context, server string) (*descriptor.Descriptor, error) {
	c.mu.Lock()
	if entry, ok := c.cache[server]; ok && time.Since(entry.fetchedAt) < descriptorMaxAge {
		d := entry.desc
		c.mu.Unlock()
		return d, nil
	}
	c.mu.Unlock()

	u := SchemeFor(server) + "://" + server + "/.well-known/linoa"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("federation: fetch descriptor %s: %w", server, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("federation: descriptor %s returned %d", server, resp.StatusCode)
	}
	if err := descriptor.VerifyRaw(raw); err != nil {
		return nil, fmt.Errorf("federation: invalid descriptor from %s: %w", server, err)
	}
	var d descriptor.Descriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	if d.Server != server {
		return nil, fmt.Errorf("federation: descriptor server %q != %q", d.Server, server)
	}
	if err := c.verifyContinuity(server, &d); err != nil {
		return nil, err
	}
	now := time.Now()
	keys := make(map[string]string, len(d.Keys))
	for _, k := range d.Keys {
		keys[k.KeyID] = k.PublicKey
	}
	c.mu.Lock()
	c.trusted[server] = keys
	c.cache[server] = &cachedDescriptor{desc: &d, fetchedAt: now}
	c.mu.Unlock()
	return &d, nil
}

// verifyContinuity enforces descriptor key continuity (TOFU on first contact,
// rotation_proof chain to a previously trusted key afterwards).
func (c *Client) verifyContinuity(server string, d *descriptor.Descriptor) error {
	c.mu.Lock()
	prior, hadTrust := c.trusted[server]
	priorCopy := make(map[string]string, len(prior))
	for k, v := range prior {
		priorCopy[k] = v
	}
	c.mu.Unlock()
	if !hadTrust || len(priorCopy) == 0 {
		return nil // first contact over TLS/loopback: trust on first use
	}
	if d.Signature == nil {
		return errors.New("federation: descriptor missing signature")
	}
	byID := make(map[string]*descriptor.KeyRecord, len(d.Keys))
	for i := range d.Keys {
		byID[d.Keys[i].KeyID] = &d.Keys[i]
	}
	cur, ok := byID[d.Signature.KeyID]
	if !ok {
		return errors.New("federation: descriptor signing key not listed")
	}
	visited := map[string]bool{}
	anchored := false
	for {
		if visited[cur.KeyID] {
			return errors.New("federation: rotation proof cycle detected")
		}
		visited[cur.KeyID] = true
		if trustedPub, ok := priorCopy[cur.KeyID]; ok && trustedPub == cur.PublicKey {
			anchored = true
			break
		}
		proof := cur.RotationProof
		if proof == nil {
			break // reached a root key that was never trusted
		}
		prev, ok := byID[proof.PreviousKeyID]
		if !ok {
			return errors.New("federation: rotation proof references unknown previous key")
		}
		prevPub, err := signing.PublicKeyFromBase64(prev.PublicKey)
		if err != nil {
			return fmt.Errorf("federation: invalid previous key: %w", err)
		}
		coreObj := map[string]any{
			"kind":           "linoa.key_transition.v1",
			"old_key_id":     prev.KeyID,
			"new_key_id":     cur.KeyID,
			"new_public_key": cur.PublicKey,
			"created_at":     cur.CreatedAt,
			"valid_from":     cur.ValidFrom,
		}
		core, err := jcs.Canonicalize(coreObj)
		if err != nil {
			return err
		}
		if err := signing.VerifyRaw(prevPub, core, proof.Value); err != nil {
			return fmt.Errorf("federation: invalid rotation proof for %s: %w", cur.KeyID, err)
		}
		if prev.Status == descriptor.KeyStatusRevoked {
			if _, alreadyTrusted := priorCopy[cur.KeyID]; !alreadyTrusted {
				return errors.New("federation: revoked key cannot establish trust in a new key")
			}
		}
		cur = prev
	}
	if !anchored {
		return errors.New("federation: descriptor does not chain to a previously trusted key (manual re-trust required)")
	}
	return nil
}

// PublicKeyFor returns the descriptor key record and parsed public key.
func (c *Client) PublicKeyFor(ctx context.Context, server, keyID string) (ed25519.PublicKey, *descriptor.KeyRecord, error) {
	d, err := c.FetchDescriptor(ctx, server)
	if err != nil {
		return nil, nil, err
	}
	for i := range d.Keys {
		if d.Keys[i].KeyID == keyID {
			pub, err := signing.PublicKeyFromBase64(d.Keys[i].PublicKey)
			if err != nil {
				return nil, nil, err
			}
			return pub, &d.Keys[i], nil
		}
	}
	return nil, nil, fmt.Errorf("federation: key %q not found in %s descriptor", keyID, server)
}

// InvalidateDescriptor clears a cached descriptor (e.g., after signature failure).
func (c *Client) InvalidateDescriptor(server string) {
	c.mu.Lock()
	delete(c.cache, server)
	c.mu.Unlock()
}

// VerifyIncoming validates an inbound federation request signature.
func (c *Client) VerifyIncoming(ctx context.Context, caller, keyID, timestamp, signature, method, pathAndQuery string, body []byte) error {
	if caller == "" || keyID == "" || timestamp == "" || signature == "" {
		return errors.New("federation: missing signature headers")
	}
	ts, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return fmt.Errorf("federation: invalid timestamp: %w", err)
	}
	if d := time.Since(ts); d > 300*time.Second || d < -300*time.Second {
		return errors.New("federation: timestamp outside allowed window")
	}
	pub, key, err := c.PublicKeyFor(ctx, caller, keyID)
	if err != nil {
		return err
	}
	if err := descriptor.KeyValidAt(*key, ts); err != nil {
		return fmt.Errorf("federation: key not valid: %w", err)
	}
	if err := signing.VerifyRequest(pub, signature, method, pathAndQuery, caller, keyID, timestamp, body); err != nil {
		return err
	}
	now := time.Now()
	c.mu.Lock()
	if exp, ok := c.seen[signature]; ok && now.Before(exp) {
		c.mu.Unlock()
		return fmt.Errorf("federation: replayed request signature (%s %s)", method, pathAndQuery)
	}
	if len(c.seen) > 2048 {
		for sig, exp := range c.seen {
			if !now.Before(exp) {
				delete(c.seen, sig)
			}
		}
	}
	c.seen[signature] = now.Add(10 * time.Minute)
	c.mu.Unlock()
	return nil
}

// VerifyEvent checks a canonical event's authority and origin signatures using
// cached peer descriptor keys.
func (c *Client) VerifyEvent(ctx context.Context, ev *event.Event, authorityHost string) error {
	if err := event.ValidatePayload(ev); err != nil {
		return err
	}
	var authSig *event.AuthoritySignature
	for i := range ev.Signatures {
		if ev.Signatures[i].Role == event.RoleAuthority {
			authSig = &ev.Signatures[i]
			break
		}
	}
	if authSig == nil || authSig.Signer != authorityHost {
		return errors.New("federation: missing or mismatched authority signature")
	}
	authPub, authKey, err := c.PublicKeyFor(ctx, authorityHost, authSig.KeyID)
	if err != nil {
		return err
	}
	if err := event.VerifyAuthority(ev, authorityHost, authPub); err != nil {
		return err
	}
	at, perr := time.Parse(time.RFC3339Nano, ev.CreatedAt)
	if perr == nil {
		if err := descriptor.KeyValidForEvent(*authKey, at); err != nil {
			return err
		}
	}
	originPub, originKey, err := c.PublicKeyFor(ctx, ev.OriginServer, ev.OriginSignature.KeyID)
	if err != nil {
		return err
	}
	if err := event.VerifyOrigin(ev, originPub); err != nil {
		return err
	}
	if perr == nil {
		if err := descriptor.KeyValidForEvent(*originKey, at); err != nil {
			return err
		}
	}
	return nil
}

// SignedRequest sends a signed federation request to fullURL.
func (c *Client) SignedRequest(ctx context.Context, method, fullURL string, body []byte) (int, []byte, error) {
	status, data, _, err := c.signedRequest(ctx, method, fullURL, body)
	return status, data, err
}

func (c *Client) signedRequest(ctx context.Context, method, fullURL string, body []byte) (int, []byte, http.Header, error) {
	u, err := url.Parse(fullURL)
	if err != nil {
		return 0, nil, nil, err
	}
	c.mu.Lock()
	now := time.Now().UTC()
	if !now.After(c.lastTimestamp) {
		now = c.lastTimestamp.Add(time.Nanosecond)
	}
	c.lastTimestamp = now
	c.mu.Unlock()
	timestamp := now.Format(time.RFC3339Nano)
	sig := signing.SignRequest(c.priv, method, u.RequestURI(), c.serverName, c.keyID, timestamp, body)
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, rdr)
	if err != nil {
		return 0, nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(signing.HeaderServer, c.serverName)
	req.Header.Set(signing.HeaderKeyID, c.keyID)
	req.Header.Set(signing.HeaderTimestamp, timestamp)
	req.Header.Set(signing.HeaderSignature, sig)
	req.Header.Set(signing.HeaderVersion, protocolVersionHdr)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return resp.StatusCode, nil, resp.Header, err
	}
	return resp.StatusCode, data, resp.Header, nil
}

func parseAPIError(status int, body []byte) *APIError {
	ae := &APIError{Status: status}
	var resp struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err == nil && resp.Error.Code != "" {
		ae.Code = resp.Error.Code
		ae.Message = resp.Error.Message
		return ae
	}
	if ae.Code == "" {
		ae.Code = "http_" + strconv.Itoa(status)
	}
	return ae
}

func (c *Client) federationBase(ctx context.Context, server string) (string, error) {
	d, err := c.FetchDescriptor(ctx, server)
	if err != nil {
		return "", err
	}
	if d.Endpoints.Federation == "" {
		return "", errors.New("federation: peer has no federation endpoint")
	}
	return strings.TrimRight(d.Endpoints.Federation, "/"), nil
}

func (c *Client) doJSON(ctx context.Context, server, method, path string, in any, out any) (int, error) {
	return c.doJSONRedirect(ctx, server, method, path, in, out, 0)
}

func (c *Client) doJSONRedirect(ctx context.Context, server, method, path string, in any, out any, depth int) (int, error) {
	base, err := c.federationBase(ctx, server)
	if err != nil {
		return 0, err
	}
	var body []byte
	if in != nil {
		body, err = json.Marshal(in)
		if err != nil {
			return 0, err
		}
	}
	status, respBody, err := c.SignedRequest(ctx, method, base+path, body)
	if err != nil {
		return status, err
	}
	if status == http.StatusMovedPermanently && depth < 3 {
		var moved struct {
			MovedTo struct {
				Host string `json:"host"`
			} `json:"moved_to"`
		}
		if json.Unmarshal(respBody, &moved) == nil && moved.MovedTo.Host != "" && moved.MovedTo.Host != server {
			return c.doJSONRedirect(ctx, moved.MovedTo.Host, method, path, in, out, depth+1)
		}
	}
	if status >= 200 && status < 300 {
		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return status, fmt.Errorf("federation: decode response: %w", err)
			}
		}
		return status, nil
	}
	return status, parseAPIError(status, respBody)
}

func (c *Client) GetCommunityByHandle(ctx context.Context, host, localpart string) (*CommunityDescriptor, error) {
	var d CommunityDescriptor
	_, err := c.doJSON(ctx, host, http.MethodGet, "/communities/by-handle/"+url.PathEscape(localpart), nil, &d)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *Client) GetCommunity(ctx context.Context, host, communityID string) (*CommunityDescriptor, error) {
	var d CommunityDescriptor
	_, err := c.doJSON(ctx, host, http.MethodGet, "/communities/"+url.PathEscape(communityID), nil, &d)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (c *Client) Join(ctx context.Context, host, communityID string, req JoinRequest) (*JoinResponse, error) {
	var out JoinResponse
	_, err := c.doJSON(ctx, host, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/join", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Leave(ctx context.Context, host, communityID string, req LeaveRequest) error {
	_, err := c.doJSON(ctx, host, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/leave", req, nil)
	return err
}

func (c *Client) SubmitEvent(ctx context.Context, host, communityID string, req SubmitEventRequest) (*event.Event, error) {
	var out SubmitEventResponse
	_, err := c.doJSON(ctx, host, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/events", req, &out)
	if err != nil {
		return nil, err
	}
	return out.Event, nil
}

func (c *Client) PullEvents(ctx context.Context, host, communityID string, since uint64, limit int) (*EventsResponse, error) {
	var out EventsResponse
	path := fmt.Sprintf("/communities/%s/events?since=%d&limit=%d", url.PathEscape(communityID), since, limit)
	_, err := c.doJSON(ctx, host, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetCommunityCheckpoint fetches the latest host-signed checkpoint known by a server.
func (c *Client) GetCommunityCheckpoint(ctx context.Context, host, communityID string) (*CommunityCheckpoint, error) {
	var out CheckpointResponse
	_, err := c.doJSON(ctx, host, http.MethodGet, "/communities/"+url.PathEscape(communityID)+"/checkpoint", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out.Checkpoint, nil
}

// GetCommunityCheckpoints fetches checkpoints observed by a server for a community.
func (c *Client) GetCommunityCheckpoints(ctx context.Context, host, communityID string) ([]CommunityCheckpoint, error) {
	var out CheckpointsResponse
	_, err := c.doJSON(ctx, host, http.MethodGet, "/communities/"+url.PathEscape(communityID)+"/checkpoints", nil, &out)
	if err != nil {
		return nil, err
	}
	return out.Checkpoints, nil
}

func (c *Client) GetMembers(ctx context.Context, host, communityID string) (*MembersResponse, error) {
	var out MembersResponse
	_, err := c.doJSON(ctx, host, http.MethodGet, "/communities/"+url.PathEscape(communityID)+"/members", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) RegisterAttachment(ctx context.Context, host, communityID string, req AttachmentRegisterRequest) error {
	_, err := c.doJSON(ctx, host, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/attachments", req, nil)
	return err
}

func (c *Client) UploadAttachmentContent(ctx context.Context, host, communityID, attachmentID string, data []byte) error {
	base, err := c.federationBase(ctx, host)
	if err != nil {
		return err
	}
	full := base + "/communities/" + url.PathEscape(communityID) + "/attachments/" + url.PathEscape(attachmentID) + "/content"
	status, respBody, err := c.SignedRequest(ctx, http.MethodPut, full, data)
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return parseAPIError(status, respBody)
}

func (c *Client) FetchAttachmentContent(ctx context.Context, host, communityID, attachmentID string) ([]byte, error) {
	base, err := c.federationBase(ctx, host)
	if err != nil {
		return nil, err
	}
	full := base + "/communities/" + url.PathEscape(communityID) + "/attachments/" + url.PathEscape(attachmentID)
	status, respBody, err := c.SignedRequest(ctx, http.MethodGet, full, nil)
	if err != nil {
		return nil, err
	}
	if status >= 200 && status < 300 {
		return respBody, nil
	}
	return nil, parseAPIError(status, respBody)
}

func (c *Client) SendInbox(ctx context.Context, target string, req InboxRequest) error {
	_, err := c.doJSON(ctx, target, http.MethodPost, "/inbox", req, nil)
	return err
}

func (c *Client) GetJoinRequestStatus(ctx context.Context, host, communityID, requestID string) (*JoinStatusResponse, error) {
	var out JoinStatusResponse
	path := "/communities/" + url.PathEscape(communityID) + "/join-requests/" + url.PathEscape(requestID)
	_, err := c.doJSON(ctx, host, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// AcceptMigration asks a prospective new host to sign the authority acceptance statement.
func (c *Client) AcceptMigration(ctx context.Context, newHost, communityID string, req MigrationAcceptRequest) (*MigrationAcceptResponse, error) {
	var out MigrationAcceptResponse
	_, err := c.doJSON(ctx, newHost, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/migration/accept", req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ImportMigration sends the export and commit event to the new host.
func (c *Client) ImportMigration(ctx context.Context, newHost, communityID string, req MigrationImportRequest) error {
	_, err := c.doJSON(ctx, newHost, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/migration/import", req, nil)
	return err
}

// GetCommunityAssetImage fetches a custom emoji/sticker image from the host.
func (c *Client) GetCommunityAssetImage(ctx context.Context, server, communityID, assetID string) ([]byte, string, error) {
	base, err := c.federationBase(ctx, server)
	if err != nil {
		return nil, "", err
	}
	full := base + "/communities/" + url.PathEscape(communityID) + "/assets/" + url.PathEscape(assetID) + "/image"
	status, data, headers, err := c.signedRequest(ctx, http.MethodGet, full, nil)
	if err != nil {
		return nil, "", err
	}
	if status != http.StatusOK {
		return nil, "", parseAPIError(status, data)
	}
	if len(data) > 512<<10 {
		return nil, "", errors.New("federation: asset image exceeds 512 KiB")
	}
	contentType := headers.Get("Content-Type")
	switch contentType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return nil, "", fmt.Errorf("federation: unsupported asset image content type %q", contentType)
	}
	return data, contentType, nil
}

// GetUserProfile fetches a public actor profile from the user's home server.
func (c *Client) GetUserProfile(ctx context.Context, server, localpart string) (*UserProfile, error) {
	var out UserProfile
	_, err := c.doJSON(ctx, server, http.MethodGet, "/users/"+url.PathEscape(localpart), nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetUserAvatar fetches a user's avatar bytes from their home server.
func (c *Client) GetUserAvatar(ctx context.Context, server, localpart string) ([]byte, string, error) {
	base, err := c.federationBase(ctx, server)
	if err != nil {
		return nil, "", err
	}
	status, data, headers, err := c.signedRequest(ctx, http.MethodGet, base+"/users/"+url.PathEscape(localpart)+"/avatar", nil)
	if err != nil {
		return nil, "", err
	}
	if status != http.StatusOK {
		return nil, "", parseAPIError(status, data)
	}
	if len(data) > 2<<20 {
		return nil, "", errors.New("federation: avatar exceeds 2 MiB")
	}
	contentType := headers.Get("Content-Type")
	switch contentType {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return nil, "", fmt.Errorf("federation: unsupported avatar content type %q", contentType)
	}
	return data, contentType, nil
}
