package api

import (
	"net/http"
	"testing"
)

func TestBotAccounts(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Bots", "join_policy": "open", "visibility": "unlisted",
	})

	// Only server admins manage bots.
	resp, _ := doReq(t, "GET", base+"/api/v1/server/bots", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin list bots status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/server/bots", bob, map[string]any{"handle": "nope", "display_name": "Nope"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin create bot status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/server/bots", alice, map[string]any{"handle": "admin", "display_name": "Reserved"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("reserved bot handle status=%d", resp.StatusCode)
	}

	resp, out := doReq(t, "POST", base+"/api/v1/server/bots", alice, map[string]any{
		"handle": "helper", "display_name": "Helper Bot",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bot: %d %v", resp.StatusCode, out)
	}
	bot := out["bot"].(map[string]any)
	botToken := out["access_token"].(string)
	if bot["handle"] != "helper@server-a.example" || bot["is_bot"] != true || botToken == "" || out["device_id"] == "" {
		t.Fatalf("unexpected bot response: %v", out)
	}
	botID := bot["user_id"].(string)
	// Duplicate handle is rejected.
	resp, _ = doReq(t, "POST", base+"/api/v1/server/bots", alice, map[string]any{"handle": "helper", "display_name": "Again"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate bot status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/bots", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["bots"].([]any)) != 1 {
		t.Fatalf("list bots: %d %v", resp.StatusCode, out)
	}

	// Bot tokens work with the normal Client API.
	resp, me := doReq(t, "GET", base+"/api/v1/users/@me", botToken, nil)
	if resp.StatusCode != http.StatusOK || me["is_bot"] != true {
		t.Fatalf("bot me: %d %v", resp.StatusCode, me)
	}
	// Bots cannot log in as users.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{
		"handle": "helper", "password": testPassword, "device_name": "X",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bot login status=%d", resp.StatusCode)
	}
	// Bot joins an open community and posts a message.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", botToken, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bot join: %d %v", resp.StatusCode, out)
	}
	msgID := sendTestMessage(t, base, botToken, channelID, "hello from bot")
	resp, out = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages?limit=10", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list messages: %d", resp.StatusCode)
	}
	found := false
	for _, raw := range out["events"].([]any) {
		evm, _ := raw.(map[string]any)
		if evm["event_id"] == msgID && evm["actor"] == "helper@server-a.example" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bot message missing: %v", out)
	}
	// Member list exposes the bot flag in the profile.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("members: %d %v", resp.StatusCode, out)
	}
	sawBot := false
	for _, raw := range out["members"].([]any) {
		m := raw.(map[string]any)
		u := m["user"].(map[string]any)
		if u["handle"] == "helper@server-a.example" {
			prof := u["profile"].(map[string]any)
			if prof["is_bot"] == true {
				sawBot = true
			}
		}
	}
	if !sawBot {
		t.Fatalf("member list missing is_bot profile flag: %v", out)
	}

	// Deleting the bot revokes its token and removes its membership.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/server/bots/"+botID, bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin delete bot status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/server/bots/"+botID, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete bot status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", botToken, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted bot token status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/bots", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["bots"].([]any)) != 0 {
		t.Fatalf("bots after delete: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("members after delete: %d", resp.StatusCode)
	}
	for _, raw := range out["members"].([]any) {
		m := raw.(map[string]any)
		u := m["user"].(map[string]any)
		if u["handle"] == "helper@server-a.example" {
			t.Fatalf("deleted bot still in members: %v", out)
		}
	}
}
