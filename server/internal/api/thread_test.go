package api

import (
	"net/http"
	"net/url"
	"testing"
)

func TestMessageThread(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	carol, _, _ := registerUser(t, base, "carol")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Threads", "join_policy": "open", "visibility": "public",
	})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join status %d", resp.StatusCode)
	}
	resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "thread root"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send root: %d %v", resp.StatusCode, out)
	}
	rootID := out["event"].(map[string]any)["event_id"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "first reply", "reply_to": rootID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send reply1: %d %v", resp.StatusCode, out)
	}
	replyID := out["event"].(map[string]any)["event_id"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "second reply", "reply_to": rootID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send reply2: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+replyID, bob, map[string]any{"content": "edited reply"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit reply: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+rootID+"/reactions/"+url.PathEscape("👍"), alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("react root: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/messages/"+rootID+"/thread", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get thread: %d %v", resp.StatusCode, out)
	}
	if out["root_event_id"] != rootID || int(out["reply_count"].(float64)) != 2 {
		t.Fatalf("unexpected thread view: %v", out)
	}
	events := out["events"].([]any)
	types := map[string]int{}
	for _, raw := range events {
		ev := raw.(map[string]any)
		types[ev["type"].(string)]++
	}
	if types["message.created"] != 3 || types["message.edited"] != 1 || types["reaction.added"] != 1 {
		t.Fatalf("unexpected thread events: %v (%v)", types, events)
	}
	// Non-members cannot read the thread.
	resp, _ = doReq(t, "GET", base+"/api/v1/messages/"+rootID+"/thread", carol, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member thread status %d", resp.StatusCode)
	}
	// Non-message targets are not threads.
	resp, _ = doReq(t, "GET", base+"/api/v1/messages/evt_missing/thread", bob, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing thread root status %d", resp.StatusCode)
	}
}
