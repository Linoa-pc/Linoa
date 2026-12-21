package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
)

func TestE2EEBackup(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	resp, out := doReq(t, "GET", base+"/api/v1/e2ee/backup/info", alice, nil)
	if resp.StatusCode != http.StatusOK || out["exists"] != false {
		t.Fatalf("initial backup info: %d %v", resp.StatusCode, out)
	}

	payload := []byte("opaque-passphrase-encrypted-e2ee-backup-state")
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])
	req, _ := http.NewRequest("PUT", base+"/api/v1/e2ee/backup", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+alice)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Linoa-Backup-Version", "1")
	req.Header.Set("X-Linoa-Backup-Kdf", "pbkdf2-sha256")
	req.Header.Set("X-Linoa-Backup-Iterations", "600000")
	req.Header.Set("X-Linoa-Backup-Sha256", sha)
	putResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("put backup status %d", putResp.StatusCode)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/e2ee/backup/info", alice, nil)
	if resp.StatusCode != http.StatusOK || out["exists"] != true || int(out["size_bytes"].(float64)) != len(payload) || out["sha256"] != sha {
		t.Fatalf("backup info after upload: %d %v", resp.StatusCode, out)
	}
	getResp, got := rawReq(t, "GET", base+"/api/v1/e2ee/backup", alice, "", nil)
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(got, payload) {
		t.Fatalf("get backup: %d len=%d", getResp.StatusCode, len(got))
	}
	if getResp.Header.Get("X-Linoa-Backup-Sha256") != sha || getResp.Header.Get("X-Linoa-Backup-Iterations") != "600000" {
		t.Fatalf("backup headers: %v", getResp.Header)
	}

	// Backups are per-user.
	resp, out = doReq(t, "GET", base+"/api/v1/e2ee/backup/info", bob, nil)
	if resp.StatusCode != http.StatusOK || out["exists"] != false {
		t.Fatalf("bob backup info: %d %v", resp.StatusCode, out)
	}
	getResp, _ = rawReq(t, "GET", base+"/api/v1/e2ee/backup", bob, "", nil)
	if getResp.StatusCode != http.StatusNotFound {
		t.Fatalf("bob get backup status %d", getResp.StatusCode)
	}

	// Hash mismatch is rejected.
	req, _ = http.NewRequest("PUT", base+"/api/v1/e2ee/backup", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+alice)
	req.Header.Set("X-Linoa-Backup-Sha256", "0000000000000000000000000000000000000000000000000000000000000000")
	req.Header.Set("X-Linoa-Backup-Iterations", "600000")
	badResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad hash status %d", badResp.StatusCode)
	}

	// Unauthenticated requests are rejected.
	resp, _ = doReq(t, "GET", base+"/api/v1/e2ee/backup/info", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth backup info status %d", resp.StatusCode)
	}

	resp, _ = doReq(t, "DELETE", base+"/api/v1/e2ee/backup", alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete backup status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/e2ee/backup/info", alice, nil)
	if resp.StatusCode != http.StatusOK || out["exists"] != false {
		t.Fatalf("backup info after delete: %d %v", resp.StatusCode, out)
	}
}
