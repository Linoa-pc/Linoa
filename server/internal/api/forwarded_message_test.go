package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestForwardedMessagesLocalAndFederated(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	aliceHandle := ""
	if resp, me := doReq(t, "GET", base+"/api/v1/users/@me", alice, nil); resp.StatusCode == http.StatusOK {
		aliceHandle, _ = me["handle"].(string)
	}
	if aliceHandle == "" {
		t.Fatal("could not determine alice handle")
	}
	_, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Forwarding", "join_policy": "open", "visibility": "unlisted",
	})
	forwarded := map[string]any{
		"event_id":       "evt_01FORWARDEDMESSAGE0000000000",
		"author":         aliceHandle,
		"display_name":   "Alice",
		"channel_name":   "general",
		"community_name": "Forwarding",
		"created_at":     "2026-12-19T02:00:00Z",
	}
	resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{
		"content":         "forwarded body",
		"reply_to":        nil,
		"attachments":     []any{},
		"mentions":        []any{},
		"mention_roles":   []any{},
		"mention_everyone": false,
		"forwarded_from":  forwarded,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send forwarded: %d %v", resp.StatusCode, out)
	}
	ev := eventFrom(t, out)
	var payload map[string]any
	if err := json.Unmarshal(ev.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	ff, ok := payload["forwarded_from"].(map[string]any)
	if !ok || ff["display_name"] != "Alice" || ff["event_id"] != forwarded["event_id"] {
		t.Fatalf("forwarded_from missing or wrong: %v", payload)
	}
	if ff["author"] != ev.Actor {
		t.Fatalf("forwarded_from.author not normalized: %v != %v", ff["author"], ev.Actor)
	}

	// Invalid metadata is rejected.
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{
		"content": "bad forward", "reply_to": nil, "attachments": []any{}, "mentions": []any{}, "mention_roles": []any{},
		"mention_everyone": false,
		"forwarded_from": map[string]any{
			"event_id": "evt_x", "author": aliceHandle, "display_name": "Alice", "created_at": "not-a-date",
		},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid forwarded_from status=%d", resp.StatusCode)
	}

	// Federated forwarding path (home server -> remote host).
	A := startFedServer(t)
	B := startFedServer(t)
	aliceA, _, _ := registerUser(t, A.url, "alice")
	bobB, _, _ := registerUser(t, B.url, "bob")
	fedCommunityID, _, _ := mustCreateCommunity(t, A.url, aliceA, map[string]any{
		"name": "Fed Forward", "localpart": "fedfwd", "join_policy": "open", "visibility": "public",
	})
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!fedfwd@"+A.name), bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/join", bobB, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID, bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get community on B: %d %v", resp.StatusCode, out)
	}
	fedChannelID := out["community"].(map[string]any)["channels"].([]any)[0].(map[string]any)["channel_id"].(string)
	resp, out = doReq(t, "POST", B.url+"/api/v1/channels/"+fedChannelID+"/messages", bobB, map[string]any{
		"content": "remote forward", "reply_to": nil, "attachments": []any{}, "mentions": []any{}, "mention_roles": []any{},
		"mention_everyone": false,
		"forwarded_from": map[string]any{
			"event_id": "evt_01ORIGINAL000000000000000000",
			"author":   "bob@" + B.name,
			"display_name": "Bob", "channel_name": "general", "community_name": "Origin", "created_at": "2026-12-19T02:00:00Z",
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote forward: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host stores forwarded metadata", func() bool {
		r, o := doReq(t, "GET", A.url+"/api/v1/channels/"+fedChannelID+"/messages?limit=10", aliceA, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		evs, _ := o["events"].([]any)
		for _, raw := range evs {
			evm, _ := raw.(map[string]any)
			p, _ := evm["payload"].(map[string]any)
			ff, _ := p["forwarded_from"].(map[string]any)
			if ff != nil && ff["display_name"] == "Bob" {
				return true
			}
		}
		return false
	})
}
