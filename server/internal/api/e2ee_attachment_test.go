package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
)

func TestE2EEEncryptedAttachments(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	carol, _, _ := registerUser(t, base, "carol")

	ciphertext := []byte("opaque-encrypted-bytes-not-plaintext-0123456789")
	sum := sha256.Sum256(ciphertext)
	sha := hex.EncodeToString(sum[:])

	resp, out := doReq(t, "POST", base+"/api/v1/e2ee/attachments", alice, map[string]any{
		"size_bytes": len(ciphertext), "sha256": sha,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create e2ee attachment: %d %v", resp.StatusCode, out)
	}
	id := out["attachment_id"].(string)
	uploadURL := out["upload_url"].(string)

	// Another user cannot upload the pending blob.
	upResp, _ := rawReq(t, "PUT", base+uploadURL, bob, "application/octet-stream", ciphertext)
	if upResp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign upload status %d", upResp.StatusCode)
	}
	// Wrong bytes are rejected.
	upResp, _ = rawReq(t, "PUT", base+uploadURL, alice, "application/octet-stream", []byte("tampered"))
	if upResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mismatched upload status %d", upResp.StatusCode)
	}
	upResp, _ = rawReq(t, "PUT", base+uploadURL, alice, "application/octet-stream", ciphertext)
	if upResp.StatusCode != http.StatusNoContent {
		t.Fatalf("upload status %d", upResp.StatusCode)
	}
	// Idempotent repeat.
	upResp, _ = rawReq(t, "PUT", base+uploadURL, alice, "application/octet-stream", ciphertext)
	if upResp.StatusCode != http.StatusNoContent {
		t.Fatalf("idempotent upload status %d", upResp.StatusCode)
	}

	// A recipient (any authenticated user knowing the unguessable ID) can fetch
	// the opaque ciphertext; unauthenticated callers cannot.
	getResp, got := rawReq(t, "GET", base+"/api/v1/e2ee/attachments/"+id, bob, "", nil)
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(got, ciphertext) {
		t.Fatalf("bob download: status=%d len=%d", getResp.StatusCode, len(got))
	}
	if getResp.Header.Get("X-Content-Type-Options") != "nosniff" || getResp.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("missing hardening headers: %v", getResp.Header)
	}
	getResp, _ = rawReq(t, "GET", base+"/api/v1/e2ee/attachments/"+id, carol, "", nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("carol download status %d", getResp.StatusCode)
	}
	getResp, _ = rawReq(t, "GET", base+"/api/v1/e2ee/attachments/"+id, "", "", nil)
	if getResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download status %d", getResp.StatusCode)
	}
}
