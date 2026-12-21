package signing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestRequestSigningString(t *testing.T) {
	body := []byte(`{"request_id":"req_1"}`)
	got := RequestSigningString("post", "/federation/v1/communities/com_1/join?x=1", "server-b.example", "key_1", "2026-12-17T12:00:00Z", body)
	sum := sha256.Sum256(body)
	want := "linoa-s2s-v1\nPOST\n/federation/v1/communities/com_1/join?x=1\nserver-b.example\nkey_1\n2026-12-17T12:00:00Z\n" + hex.EncodeToString(sum[:])
	if got != want {
		t.Fatalf("signing string mismatch:\n got: %q\nwant: %q", got, want)
	}
	if empty := RequestSigningString("GET", "/x", "s", "k", "t", nil); empty[len(empty)-2:] != "\n-" {
		t.Fatalf("empty body digest must be '-': %q", empty)
	}
}

func TestSignVerifyRequest(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"hello":"world"}`)
	sig := SignRequest(priv, "POST", "/federation/v1/inbox", "server-a.example", "key_1", "2026-12-17T12:00:00Z", body)
	if err := VerifyRequest(pub, sig, "POST", "/federation/v1/inbox", "server-a.example", "key_1", "2026-12-17T12:00:00Z", body); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyRequest(pub, sig, "POST", "/federation/v1/inbox", "server-a.example", "key_1", "2026-12-17T12:00:01Z", body); err == nil {
		t.Fatal("tampered timestamp accepted")
	}
	if err := VerifyRequest(pub, sig, "POST", "/federation/v1/inbox", "server-a.example", "key_1", "2026-12-17T12:00:00Z", []byte(`{"hello":"there"}`)); err == nil {
		t.Fatal("tampered body accepted")
	}
}

func TestPublicKeyRoundTrip(t *testing.T) {
	pub, _, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	enc := PublicKeyToBase64(pub)
	if len(enc) != 43 {
		t.Fatalf("expected 43-char base64url public key, got %d (%q)", len(enc), enc)
	}
	back, err := PublicKeyFromBase64(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(back) {
		t.Fatal("public key round-trip mismatch")
	}
	if _, err := PublicKeyFromBase64("short"); err == nil {
		t.Fatal("invalid key accepted")
	}
	var _ ed25519.PublicKey = pub
}
