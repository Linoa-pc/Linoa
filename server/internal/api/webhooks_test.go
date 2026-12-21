package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestWebhooksLocalAndFederated(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Webhooks", "join_policy": "open", "visibility": "unlisted",
	})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d", resp.StatusCode)
	}

	// Non-manager cannot manage webhooks.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/webhooks", bob, map[string]any{
		"name": "Bob Hook", "channel_id": channelID,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-manager create webhook status=%d", resp.StatusCode)
	}
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/webhooks", alice, map[string]any{
		"name": "CI Bot", "channel_id": channelID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create webhook: %d %v", resp.StatusCode, out)
	}
	hook := out["webhook"].(map[string]any)
	webhookID := hook["webhook_id"].(string)
	token := hook["token"].(string)
	hookURL := hook["url"].(string)
	if !strings.HasPrefix(webhookID, "whk_") || !strings.HasPrefix(token, "whsec_") ||
		!strings.Contains(hookURL, "/api/v1/webhooks/"+webhookID+"/"+token) {
		t.Fatalf("unexpected webhook: %v", hook)
	}
	localHookURL := base + "/api/v1/webhooks/" + webhookID + "/" + token

	// Listing is manager-only and hides secrets.
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/webhooks", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-manager list webhooks status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/webhooks", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["webhooks"].([]any)) != 1 {
		t.Fatalf("list webhooks: %d %v", resp.StatusCode, out)
	}
	listed := out["webhooks"].([]any)[0].(map[string]any)
	if listed["name"] != "CI Bot" || listed["url"] != nil || listed["token"] != nil {
		t.Fatalf("unexpected listed webhook: %v", listed)
	}

	// Valid token posts as the webhook actor with metadata.
	resp, out = doReq(t, "POST", localHookURL, "", map[string]any{"content": "Build finished"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("execute webhook: %d %v", resp.StatusCode, out)
	}
	ev := eventFrom(t, out)
	if ev.ChannelID == nil || *ev.ChannelID != channelID || !strings.HasPrefix(ev.Actor, "wh_") {
		t.Fatalf("unexpected webhook event: actor=%s channel=%v", ev.Actor, ev.ChannelID)
	}
	payload := map[string]any{}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	meta, _ := payload["webhook"].(map[string]any)
	if payload["content"] != "Build finished" || meta == nil || meta["name"] != "CI Bot" || meta["webhook_id"] != webhookID {
		t.Fatalf("unexpected webhook payload: %v", payload)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages?limit=10", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list webhook channel messages: %d %v", resp.StatusCode, out)
	}
	foundMessage := false
	for _, raw := range out["events"].([]any) {
		if evm, _ := raw.(map[string]any); evm["event_id"] == ev.EventID && evm["type"] == "message.created" {
			foundMessage = true
		}
	}
	if !foundMessage {
		t.Fatalf("webhook message missing: %v", out)
	}

	// Invalid token or mismatched ID is rejected.
	resp, out = doReq(t, "POST", base+"/api/v1/webhooks/"+webhookID+"/whsec_bad", "", map[string]any{"content": "nope"})
	if resp.StatusCode != http.StatusUnauthorized || errCode(out) != "invalid_webhook" {
		t.Fatalf("bad token status=%d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/webhooks/whk_01OTHER/"+token, "", map[string]any{"content": "nope"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mismatched webhook id status=%d", resp.StatusCode)
	}

	// Revoking disables execution.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID+"/webhooks/"+webhookID, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete webhook status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", localHookURL, "", map[string]any{"content": "after delete"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("execute deleted webhook status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/webhooks", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["webhooks"].([]any)) != 0 {
		t.Fatalf("list after delete: %d %v", resp.StatusCode, out)
	}

	// Federated: remote manager creates a webhook on the host; executing it on
	// the host replicates the message to the participant server.
	A := startFedServer(t)
	B := startFedServer(t)
	aliceA, _, _ := registerUser(t, A.url, "alice")
	bobB, _, _ := registerUser(t, B.url, "bob")
	fedCommunityID, _, _ := mustCreateCommunity(t, A.url, aliceA, map[string]any{
		"name": "Fed Webhooks", "localpart": "fedhooks", "join_policy": "open", "visibility": "public",
	})
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!fedhooks@"+A.name), bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/join", bobB, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join fed: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+fedCommunityID+"/roles", aliceA, map[string]any{
		"name": "Managers", "permissions": []string{"manage_community", "send_messages"}, "position": 10, "color": "#8bf3e6", "mentionable": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create manager role: %d %v", resp.StatusCode, out)
	}
	roleID := out["role"].(map[string]any)["role_id"].(string)
	bobHandle := "bob@" + B.name
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/communities/"+fedCommunityID+"/members/"+url.PathEscape(bobHandle), aliceA, map[string]any{"roles": []string{roleID}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign manager role: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID, bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob community view: %d %v", resp.StatusCode, out)
	}
	fedChannelID := out["community"].(map[string]any)["channels"].([]any)[0].(map[string]any)["channel_id"].(string)
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/webhooks", bobB, map[string]any{
		"name": "Remote Bot", "channel_id": fedChannelID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote create webhook: %d %v", resp.StatusCode, out)
	}
	fedHook := out["webhook"].(map[string]any)
	fedHookURL := fedHook["url"].(string)
	if !strings.Contains(fedHookURL, A.name) {
		t.Fatalf("remote webhook url should target host %s: %v", A.name, fedHookURL)
	}
	resp, out = doReq(t, "POST", fedHookURL, "", map[string]any{"content": "hello from remote hook"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("execute remote webhook: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "replica receives webhook message", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/channels/"+fedChannelID+"/messages?limit=10", bobB, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			evm, _ := raw.(map[string]any)
			p, _ := evm["payload"].(map[string]any)
			meta, _ := p["webhook"].(map[string]any)
			if meta != nil && meta["name"] == "Remote Bot" {
				return true
			}
		}
		return false
	})
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/webhooks", bobB, nil)
	if resp.StatusCode != http.StatusOK || len(out["webhooks"].([]any)) != 1 {
		t.Fatalf("remote list webhooks: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "DELETE", B.url+"/api/v1/communities/"+fedCommunityID+"/webhooks/"+fedHook["webhook_id"].(string), bobB, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remote delete webhook status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+fedCommunityID+"/webhooks", aliceA, nil)
	if resp.StatusCode != http.StatusOK || len(out["webhooks"].([]any)) != 0 {
		t.Fatalf("host webhooks after remote delete: %d %v", resp.StatusCode, out)
	}
}
