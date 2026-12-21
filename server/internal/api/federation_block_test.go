package api

import (
	"net/http"
	"net/url"
	"testing"
)

func TestFederationBlocklist(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	adminAccess, _, _ := registerUser(t, base, "alice")
	memberAccess, _, _ := registerUser(t, base, "bob")

	resp, out := doReq(t, "POST", base+"/api/v1/server/blocks", adminAccess, map[string]any{
		"server": "Blocked.Example",
		"reason": "spam",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create block: %d %v", resp.StatusCode, out)
	}
	block := out["block"].(map[string]any)
	if block["server"] != "blocked.example" || block["reason"] != "spam" {
		t.Fatalf("unexpected block: %v", block)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/blocks", adminAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["blocks"].([]any)) != 1 {
		t.Fatalf("list blocks: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/server/blocks", memberAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin list blocks status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/server/blocks", adminAccess, map[string]any{"server": "server-a.example"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("block self status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/server/blocks/blocked.example", adminAccess, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete block status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/blocks", adminAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["blocks"].([]any)) != 0 {
		t.Fatalf("list after delete: %d %v", resp.StatusCode, out)
	}
}

func TestFederationBlockedServerRejected(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	communityID, _, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "BlockTest", "localpart": "blocktest", "join_policy": "open", "visibility": "public",
	})
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!blocktest@"+A.name), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve before block: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/server/blocks", alice, map[string]any{
		"server": B.name, "reason": "test",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("block B: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "server_blocked" {
		t.Fatalf("blocked server join: %d %v", resp.StatusCode, out)
	}
}
