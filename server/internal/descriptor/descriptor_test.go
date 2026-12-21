package descriptor

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func testDescriptor(t *testing.T) (*Descriptor, string) {
	t.Helper()
	pub, _, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	kid := ulid.New("key")
	return &Descriptor{
		Server: "server-a.example",
		Protocol: Protocol{
			Name:     "linoa",
			Versions: []string{"0.2"},
			Features: []string{"federation.host"},
		},
		Endpoints: Endpoints{
			API:        "https://server-a.example/api/v1",
			Federation: "https://server-a.example/federation/v1",
			Gateway:    "wss://server-a.example/gateway/v1",
		},
		Keys: []KeyRecord{{
			KeyID:     kid,
			Alg:       "ed25519",
			PublicKey: signing.PublicKeyToBase64(pub),
			Status:    KeyStatusActive,
			CreatedAt: "2026-12-17T00:00:00.000Z",
			ValidFrom: "2026-12-17T00:00:00.000Z",
		}},
	}, kid
}

func TestSignVerifyDescriptor(t *testing.T) {
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	d, kid := testDescriptor(t)
	d.Keys[0].KeyID = kid
	d.Keys[0].PublicKey = signing.PublicKeyToBase64(pub)
	if err := Sign(d, kid, priv); err != nil {
		t.Fatal(err)
	}
	if d.Signature == nil || d.Signature.KeyID != kid {
		t.Fatalf("signature not set: %+v", d.Signature)
	}
	if err := Verify(d); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	raw, _ := json.Marshal(d)
	if err := VerifyRaw(raw); err != nil {
		t.Fatalf("raw verify failed: %v", err)
	}
	// Any added/changed field (even an extension field) must invalidate the signature.
	raw = []byte(strings.Replace(string(raw), `"server":`, `"x-custom":"kept","server":`, 1))
	if err := VerifyRaw(raw); err == nil {
		t.Fatal("descriptor with unsigned injected field accepted")
	}

	d.Protocol.Features = append(d.Protocol.Features, "tampered")
	if err := Verify(d); err == nil {
		t.Fatal("tampered descriptor accepted")
	}
}

func TestVerifyRejectsUnknownAndRevokedKey(t *testing.T) {
	d, kid := testDescriptor(t)
	_, priv, _ := signing.GenerateKey()
	// Signature made by a key that is not the listed one.
	if err := Sign(d, kid, priv); err != nil {
		t.Fatal(err)
	}
	if err := Verify(d); err == nil {
		t.Fatal("signature by wrong key accepted")
	}

	pub, priv2, _ := signing.GenerateKey()
	d.Keys[0].PublicKey = signing.PublicKeyToBase64(pub)
	if err := Sign(d, kid, priv2); err != nil {
		t.Fatal(err)
	}
	if err := Verify(d); err != nil {
		t.Fatalf("setup sign failed: %v", err)
	}
	rev := "2026-12-17T01:00:00.000Z"
	d.Keys[0].Status = KeyStatusRevoked
	d.Keys[0].RevokedAt = &rev
	if err := Verify(d); err == nil {
		t.Fatal("descriptor signed by revoked key accepted")
	}
}

func TestKeyValidity(t *testing.T) {
	from := "2026-12-17T00:00:00.000Z"
	until := "2026-12-18T00:00:00.000Z"
	rev := "2026-12-17T12:00:00.000Z"
	at := func(s string) time.Time {
		tm, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	active := KeyRecord{Status: KeyStatusActive, ValidFrom: from}
	if err := KeyValidAt(active, at("2026-12-17T05:00:00Z")); err != nil {
		t.Fatal(err)
	}
	retired := KeyRecord{Status: KeyStatusRetired, ValidFrom: from, ValidUntil: &until}
	if err := KeyValidAt(retired, at("2026-12-17T05:00:00Z")); err != nil {
		t.Fatalf("retired within window rejected: %v", err)
	}
	if err := KeyValidAt(retired, at("2026-12-19T00:00:00Z")); err == nil {
		t.Fatal("retired after window accepted for request")
	}
	revoked := KeyRecord{Status: KeyStatusRevoked, ValidFrom: from, ValidUntil: &until, RevokedAt: &rev}
	if err := KeyValidAt(revoked, at("2026-12-17T05:00:00Z")); err == nil {
		t.Fatal("revoked key accepted for request")
	}
	if err := KeyValidForEvent(revoked, at("2026-12-17T05:00:00Z")); err != nil {
		t.Fatalf("pre-revocation event rejected: %v", err)
	}
	if err := KeyValidForEvent(revoked, at("2026-12-17T13:00:00Z")); err == nil {
		t.Fatal("post-revocation event accepted")
	}
}
