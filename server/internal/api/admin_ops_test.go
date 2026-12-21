package api

import (
	"bytes"
	"net/http"
	"testing"
)

func TestAdminAuditMetricsAndBackup(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, _, _ := mustCreateCommunity(t, base, alice, map[string]any{"name": "Ops", "join_policy": "open"})

	// Non-admins are rejected.
	resp, _ := doReq(t, "GET", base+"/api/v1/server/audit-logs", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin audit status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/server/metrics", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin metrics status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/server/backup", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin backup status %d", resp.StatusCode)
	}

	// Trigger an auditable admin action.
	resp, out := doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{"display_name": "Ops Server"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update settings: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/audit-logs?action=settings", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit logs: %d %v", resp.StatusCode, out)
	}
	logs := out["logs"].([]any)
	if len(logs) == 0 {
		t.Fatalf("expected audit log entry: %v", out)
	}
	entry := logs[0].(map[string]any)
	if entry["action"] != "server.settings.updated" || entry["actor_handle"] != "alice@"+testServerName {
		t.Fatalf("unexpected audit entry: %v", entry)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/server/metrics", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics: %d %v", resp.StatusCode, out)
	}
	m := out["metrics"].(map[string]any)
	if int(m["users"].(float64)) != 2 || int(m["communities"].(float64)) != 1 || int(m["messages"].(float64)) != 0 {
		t.Fatalf("unexpected metrics: %v", m)
	}
	if int(m["audit_logs"].(float64)) < 1 {
		t.Fatalf("expected audit count: %v", m)
	}
	_ = communityID

	getResp, body := rawReq(t, "GET", base+"/api/v1/server/backup", alice, "", nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("backup status %d", getResp.StatusCode)
	}
	if ct := getResp.Header.Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("backup content-type = %q", ct)
	}
	if len(body) < 4 || !bytes.HasPrefix(body, []byte("PK")) {
		t.Fatalf("backup is not a zip archive (len=%d)", len(body))
	}
	if !bytes.Contains(body, []byte("manifest.json")) || !bytes.Contains(body, []byte("linoa.db")) {
		t.Fatalf("backup archive missing manifest/database entries")
	}
}
