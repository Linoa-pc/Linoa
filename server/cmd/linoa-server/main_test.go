package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
)

func TestServerIdentityPinned(t *testing.T) {
	dir := t.TempDir()
	name, err := loadOrCreateServerIdentity(dir, "LINOA-TEST.studio-nosa.live.")
	if err != nil {
		t.Fatalf("first boot: %v", err)
	}
	if name != "linoa-test.studio-nosa.live" {
		t.Fatalf("normalized name = %q", name)
	}
	if _, err := os.Stat(filepath.Join(dir, "server-identity.json")); err != nil {
		t.Fatalf("identity file missing: %v", err)
	}
	// Same name (with different casing/trailing dot) succeeds.
	if got, err := loadOrCreateServerIdentity(dir, "linoa-test.studio-nosa.live"); err != nil || got != name {
		t.Fatalf("same name boot: got=%q err=%v", got, err)
	}
	// Omitting -server uses the pinned identity.
	if got, err := loadOrCreateServerIdentity(dir, ""); err != nil || got != name {
		t.Fatalf("empty flag boot: got=%q err=%v", got, err)
	}
	// A different server name is refused.
	if _, err := loadOrCreateServerIdentity(dir, "localhost:8081"); err == nil || !strings.Contains(err.Error(), "permanently pinned") {
		t.Fatalf("expected pinned identity error, got %v", err)
	}
	// Even a different port is a different identity.
	if _, err := loadOrCreateServerIdentity(dir, "linoa-test.studio-nosa.live:8443"); err == nil {
		t.Fatalf("expected different host:port to be refused")
	}
}

func TestServerIdentityDefaultPortNormalization(t *testing.T) {
	dir := t.TempDir()
	name, err := loadOrCreateServerIdentity(dir, "Example.COM:443")
	if err != nil {
		t.Fatalf("first boot: %v", err)
	}
	if name != "example.com" {
		t.Fatalf("normalized name = %q", name)
	}
	if _, err := loadOrCreateServerIdentity(dir, "example.com"); err != nil {
		t.Fatalf("default port should match host-only: %v", err)
	}
	if _, err := loadOrCreateServerIdentity(dir, "not a host"); err == nil {
		t.Fatalf("expected invalid server name error")
	}
}

func TestKeyHistoryAndRotation(t *testing.T) {
	dir := t.TempDir()
	ring, err := loadOrCreateKeyRing(dir)
	if err != nil {
		t.Fatalf("loadOrCreateKeyRing: %v", err)
	}
	if len(ring.Keys) != 1 {
		t.Fatalf("expected 1 key, got %d", len(ring.Keys))
	}
	oldKey := ring.Keys[0]
	oldID := oldKey.KeyID
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	newKey, err := ring.rotate(now)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if newKey.KeyID == oldID || len(ring.Keys) != 2 {
		t.Fatalf("unexpected rotation result: %+v", ring.Keys)
	}
	if oldKey.Status != descriptor.KeyStatusRetired || oldKey.ValidUntil == nil {
		t.Fatalf("old key should be retired with valid_until: %+v", oldKey)
	}
	if oldKey.PrivateKey != "" {
		t.Fatalf("retired key private material should be cleared")
	}
	if newKey.Status != descriptor.KeyStatusActive || newKey.RotationProof == nil || newKey.RotationProof.PreviousKeyID != oldID {
		t.Fatalf("new key missing rotation proof: %+v", newKey)
	}
	// Verify the rotation proof with the old public key.
	oldPub, err := signing.PublicKeyFromBase64(oldKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	core, err := jcs.Canonicalize(map[string]any{
		"kind":           "linoa.key_transition.v1",
		"old_key_id":     oldID,
		"new_key_id":     newKey.KeyID,
		"new_public_key": newKey.PublicKey,
		"created_at":     newKey.CreatedAt,
		"valid_from":     newKey.ValidFrom,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := signing.VerifyRaw(oldPub, core, newKey.RotationProof.Value); err != nil {
		t.Fatalf("rotation proof invalid: %v", err)
	}
	if err := saveKeyRing(dir, ring); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadOrCreateKeyRing(dir)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.Keys) != 2 {
		t.Fatalf("reloaded keys = %d", len(reloaded.Keys))
	}
	active, err := reloaded.active()
	if err != nil || active.KeyID != newKey.KeyID {
		t.Fatalf("reloaded active key = %+v err=%v", active, err)
	}
	priv, err := active.privateKey()
	if err != nil {
		t.Fatal(err)
	}
	desc := &descriptor.Descriptor{
		Server:   "example.com",
		Protocol: descriptor.Protocol{Name: "linoa", Versions: []string{"0.2"}},
		Endpoints: descriptor.Endpoints{
			API: "https://example.com/api/v1", Federation: "https://example.com/federation/v1", Gateway: "wss://example.com/gateway/v1",
		},
		Keys: reloaded.records(),
	}
	if err := descriptor.Sign(desc, newKey.KeyID, priv); err != nil {
		t.Fatalf("descriptor sign: %v", err)
	}
	if err := descriptor.Verify(desc); err != nil {
		t.Fatalf("descriptor verify with key history: %v", err)
	}
}

func TestKeyRevocationCreatesNewRoot(t *testing.T) {
	dir := t.TempDir()
	ring, err := loadOrCreateKeyRing(dir)
	if err != nil {
		t.Fatalf("loadOrCreateKeyRing: %v", err)
	}
	oldID := ring.Keys[0].KeyID
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	newKey, err := ring.revokeActive(now)
	if err != nil {
		t.Fatalf("revokeActive: %v", err)
	}
	if len(ring.Keys) != 2 || newKey.KeyID == oldID {
		t.Fatalf("unexpected revoke result: %+v", ring.Keys)
	}
	old := ring.Keys[0]
	if old.Status != descriptor.KeyStatusRevoked || old.RevokedAt == nil || *old.RevokedAt != now.Format(keyTimeLayout) {
		t.Fatalf("old key should be revoked with timestamp: %+v", old)
	}
	if old.PrivateKey != "" {
		t.Fatalf("revoked key private material should be cleared")
	}
	if newKey.Status != descriptor.KeyStatusActive || newKey.RotationProof != nil {
		t.Fatalf("new root key must be active without rotation proof: %+v", newKey)
	}
	if err := saveKeyRing(dir, ring); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadOrCreateKeyRing(dir)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if err := reloaded.validate(); err != nil {
		t.Fatalf("validate reloaded: %v", err)
	}
	active, err := reloaded.active()
	if err != nil || active.KeyID != newKey.KeyID {
		t.Fatalf("active = %+v err=%v", active, err)
	}
	records := reloaded.records()
	if len(records) != 2 || records[0].Status != descriptor.KeyStatusRevoked || records[0].RevokedAt == nil || records[1].RotationProof != nil {
		t.Fatalf("unexpected records: %+v", records)
	}
}
