package api

import (
	"net/http"
	"testing"
	"time"
)

func TestPinnedMessages(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Pins", "join_policy": "open", "visibility": "public",
	})
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "important announcement"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send: %d %v", resp.StatusCode, out)
	}
	msgID := out["event"].(map[string]any)["event_id"].(string)

	// Members without manage_messages cannot pin.
	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+msgID+"/pin", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob pin status %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+msgID+"/pin", alice, nil)
	if resp.StatusCode != http.StatusOK || out["event"] == nil {
		t.Fatalf("alice pin: %d %v", resp.StatusCode, out)
	}
	pinEv := out["event"].(map[string]any)
	if pinEv["type"] != "x-linoa-pins.pinned" || pinEv["channel_id"] != channelID {
		t.Fatalf("unexpected pin event: %v", pinEv)
	}
	// Idempotent no-op returns event: null.
	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+msgID+"/pin", alice, nil)
	if resp.StatusCode != http.StatusOK || out["event"] != nil {
		t.Fatalf("duplicate pin should be no-op: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/pins", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list pins: %d %v", resp.StatusCode, out)
	}
	pins := out["pins"].([]any)
	if len(pins) != 1 {
		t.Fatalf("expected 1 pin, got %v", pins)
	}
	pin := pins[0].(map[string]any)
	if pin["event_id"] != msgID || pin["content"] != "important announcement" || pin["pinned_by"] != "alice@"+testServerName || pin["channel_name"] != "general" {
		t.Fatalf("unexpected pin view: %v", pin)
	}

	// Unpin returns event, list becomes empty.
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+msgID+"/pin", alice, nil)
	if resp.StatusCode != http.StatusOK || out["event"] == nil {
		t.Fatalf("unpin: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/pins", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["pins"].([]any)) != 0 {
		t.Fatalf("pins after unpin: %d %v", resp.StatusCode, out)
	}

	// Pinned then deleted messages are omitted from the pin list.
	resp, _ = doReq(t, "PUT", base+"/api/v1/messages/"+msgID+"/pin", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-pin status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/messages/"+msgID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete message status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/pins", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["pins"].([]any)) != 0 {
		t.Fatalf("deleted pinned message should be omitted: %d %v", resp.StatusCode, out)
	}
}

func TestFederationPinnedMessages(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Pins Fed", "localpart": "pinsfed", "join_policy": "open", "visibility": "public",
	})
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle=pinsfed@"+A.name, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "federated pinned message"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send: %d %v", resp.StatusCode, out)
	}
	msgID := out["event"].(map[string]any)["event_id"].(string)
	waitFor(t, 5*time.Second, "replica receives message", func() bool {
		resp, out := doReq(t, "GET", B.url+"/api/v1/channels/"+channelID+"/messages?limit=50", bob, nil)
		if resp.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range out["events"].([]any) {
			ev := raw.(map[string]any)
			if ev["type"] == "message.created" && ev["event_id"] == msgID {
				return true
			}
		}
		return false
	})
	// Bob (non-moderator) cannot pin via remote submission.
	resp, _ = doReq(t, "PUT", B.url+"/api/v1/messages/"+msgID+"/pin", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("remote non-moderator pin status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "PUT", A.url+"/api/v1/messages/"+msgID+"/pin", alice, nil)
	if resp.StatusCode != http.StatusOK || out["event"] == nil {
		t.Fatalf("pin: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "replica pin list", func() bool {
		resp, out := doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/pins", bob, nil)
		if resp.StatusCode != http.StatusOK {
			return false
		}
		pins, _ := out["pins"].([]any)
		return len(pins) == 1 && pins[0].(map[string]any)["content"] == "federated pinned message"
	})
}
