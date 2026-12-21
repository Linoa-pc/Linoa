package federation

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

type descServer struct {
	name string
	ts   *httptest.Server
	mu   sync.Mutex
	body []byte
}

func (d *descServer) set(body []byte) {
	d.mu.Lock()
	d.body = body
	d.mu.Unlock()
}

func startDescServer(t *testing.T) *descServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &descServer{name: ln.Addr().String()}
	s.ts = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		body := s.body
		s.mu.Unlock()
		if len(body) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	s.ts.Listener = ln
	s.ts.Start()
	t.Cleanup(s.ts.Close)
	return s
}

func newKeyRecord(t *testing.T, status string) (descriptor.KeyRecord, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	const ts = "2020-01-01T00:00:00.000Z"
	return descriptor.KeyRecord{
		KeyID: ulid.New("key"), Alg: "ed25519", PublicKey: signing.PublicKeyToBase64(pub),
		Status: status, CreatedAt: ts, ValidFrom: ts,
	}, priv
}

func makeDescriptor(server, signKeyID string, keys []descriptor.KeyRecord, priv ed25519.PrivateKey) []byte {
	d := &descriptor.Descriptor{
		Server: server,
		Protocol: descriptor.Protocol{
			Name: "linoa", Versions: []string{"0.2"},
			Features: []string{"federation.host", "federation.participant"},
		},
		Endpoints: descriptor.Endpoints{
			API: "http://" + server + "/api/v1", Federation: "http://" + server + "/federation/v1", Gateway: "ws://" + server + "/gateway/v1",
		},
		Keys: keys,
	}
	if err := descriptor.Sign(d, signKeyID, priv); err != nil {
		panic(err)
	}
	raw, _ := json.Marshal(d)
	return raw
}

func rotationProof(t *testing.T, oldKey descriptor.KeyRecord, oldPriv ed25519.PrivateKey, newKey descriptor.KeyRecord) *descriptor.RotationProof {
	t.Helper()
	core, err := jcs.Canonicalize(map[string]any{
		"kind": "linoa.key_transition.v1", "old_key_id": oldKey.KeyID, "new_key_id": newKey.KeyID,
		"new_public_key": newKey.PublicKey, "created_at": newKey.CreatedAt, "valid_from": newKey.ValidFrom,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &descriptor.RotationProof{PreviousKeyID: oldKey.KeyID, Alg: "ed25519", Value: signing.SignRaw(oldPriv, core)}
}

func TestDescriptorContinuity(t *testing.T) {
	srv := startDescServer(t)
	_, clientPriv, _ := signing.GenerateKey()
	client := NewClient("receiver.example", ulid.New("key"), clientPriv)
	ctx := context.Background()

	k1, priv1 := newKeyRecord(t, descriptor.KeyStatusActive)
	srv.set(makeDescriptor(srv.name, k1.KeyID, []descriptor.KeyRecord{k1}, priv1))
	if _, err := client.FetchDescriptor(ctx, srv.name); err != nil {
		t.Fatalf("initial TOFU fetch failed: %v", err)
	}

	// Normal rotation: K1 (retired) -> K2 (active, rotation_proof signed by K1).
	k2, priv2 := newKeyRecord(t, descriptor.KeyStatusActive)
	k2.RotationProof = rotationProof(t, k1, priv1, k2)
	until := "2030-01-01T00:00:00.000Z"
	k1ret := k1
	k1ret.Status = descriptor.KeyStatusRetired
	k1ret.ValidUntil = &until
	srv.set(makeDescriptor(srv.name, k2.KeyID, []descriptor.KeyRecord{k1ret, k2}, priv2))
	client.InvalidateDescriptor(srv.name)
	d, err := client.FetchDescriptor(ctx, srv.name)
	if err != nil {
		t.Fatalf("rotated descriptor rejected: %v", err)
	}
	if d.Signature == nil || d.Signature.KeyID != k2.KeyID {
		t.Fatalf("expected signing key %s, got %+v", k2.KeyID, d.Signature)
	}

	// Unrelated new root key must be rejected (requires manual re-trust).
	k3, priv3 := newKeyRecord(t, descriptor.KeyStatusActive)
	srv.set(makeDescriptor(srv.name, k3.KeyID, []descriptor.KeyRecord{k3}, priv3))
	client.InvalidateDescriptor(srv.name)
	if _, err := client.FetchDescriptor(ctx, srv.name); err == nil || !strings.Contains(err.Error(), "chain") {
		t.Fatalf("untrusted root key was accepted: %v", err)
	}

	// Rotation proof signed by a revoked key must not establish automatic trust.
	k4, priv4 := newKeyRecord(t, descriptor.KeyStatusActive)
	revokedK1 := k1
	revokedK1.Status = descriptor.KeyStatusRevoked
	revAt := "2021-01-01T00:00:00.000Z"
	revokedK1.RevokedAt = &revAt
	k4.RotationProof = rotationProof(t, revokedK1, priv1, k4)
	srv.set(makeDescriptor(srv.name, k4.KeyID, []descriptor.KeyRecord{revokedK1, k2, k4}, priv4))
	client.InvalidateDescriptor(srv.name)
	if _, err := client.FetchDescriptor(ctx, srv.name); err == nil {
		t.Fatal("revoked-key rotation was accepted for an untrusted successor")
	}
}

func TestIncomingReplayProtection(t *testing.T) {
	callerSrv := startDescServer(t)
	callerKey, callerPriv := newKeyRecord(t, descriptor.KeyStatusActive)
	callerSrv.set(makeDescriptor(callerSrv.name, callerKey.KeyID, []descriptor.KeyRecord{callerKey}, callerPriv))

	_, recvPriv, _ := signing.GenerateKey()
	receiver := NewClient("receiver.example", ulid.New("key"), recvPriv)
	ctx := context.Background()

	body := []byte(`{"delivery_id":"dlv_1","community_id":"com_1","events":[]}`)
	path := "/federation/v1/inbox"
	timestamp := time.Now().UTC().Format(time.RFC3339)
	sig := signing.SignRequest(callerPriv, http.MethodPost, path, callerSrv.name, callerKey.KeyID, timestamp, body)
	if err := receiver.VerifyIncoming(ctx, callerSrv.name, callerKey.KeyID, timestamp, sig, http.MethodPost, path, body); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if err := receiver.VerifyIncoming(ctx, callerSrv.name, callerKey.KeyID, timestamp, sig, http.MethodPost, path, body); err == nil || !strings.Contains(err.Error(), "replayed") {
		t.Fatalf("replayed request accepted: %v", err)
	}
	// Tampered body still fails signature verification.
	sig2 := signing.SignRequest(callerPriv, http.MethodPost, path, callerSrv.name, callerKey.KeyID, timestamp, []byte(`{"x":1}`))
	if err := receiver.VerifyIncoming(ctx, callerSrv.name, callerKey.KeyID, timestamp, sig2, http.MethodPost, path, body); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("tampered body accepted: %v", err)
	}
}
