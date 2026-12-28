package api

import (
	"net/http"
	"net/url"
	"testing"
)

func TestPresenceAndCustomStatus(t *testing.T) {
	base := newTestAPI(t, "open").URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	resp, out := doReq(t, "POST", base+"/api/v1/communities", alice, map[string]any{
		"name": "Presence", "localpart": "presence", "join_policy": "open", "visibility": "unlisted",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create community: %d %v", resp.StatusCode, out)
	}
	communityID := out["community"].(map[string]any)["community_id"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}

	// Update presence + custom status via PATCH /users/@me.
	resp, out = doReq(t, "PATCH", base+"/api/v1/users/@me", alice, map[string]any{
		"presence_status": "dnd", "status_text": "Deep work", "status_emoji": "🎧",
	})
	if resp.StatusCode != http.StatusOK || out["status_text"] != "Deep work" || out["status_emoji"] != "🎧" || out["presence_status"] != "dnd" {
		t.Fatalf("patch status: %d %v", resp.StatusCode, out)
	}
	// Invalid presence rejected.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/users/@me", alice, map[string]any{"presence_status": "away"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid presence status=%d", resp.StatusCode)
	}
	// Member list exposes status and presence.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list members: %d %v", resp.StatusCode, out)
	}
	found := false
	for _, raw := range out["members"].([]any) {
		m := raw.(map[string]any)
		u := m["user"].(map[string]any)
		if u["handle"] == "alice@"+testServerName {
			p := u["profile"].(map[string]any)
			if p["status_text"] != "Deep work" || p["status_emoji"] != "🎧" {
				t.Fatalf("member profile missing status: %v", p)
			}
			if p["presence"] != "offline" {
				t.Fatalf("alice should be offline without gateway: %v", p)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("alice not in members: %v", out)
	}
	// Public profile includes status.
	resp, out = doReq(t, "GET", base+"/api/v1/users/"+url.PathEscape("alice@"+testServerName), bob, nil)
	if resp.StatusCode != http.StatusOK || out["status_text"] != "Deep work" {
		t.Fatalf("profile status: %d %v", resp.StatusCode, out)
	}

}
