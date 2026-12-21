package api

import (
	"net/http"
	"strings"
	"testing"
)

func TestBookmarks(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Saved", "join_policy": "open", "visibility": "unlisted",
	})
	resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "original saved message"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send: %d %v", resp.StatusCode, out)
	}
	eventID := out["event"].(map[string]any)["event_id"].(string)

	// Non-member cannot bookmark.
	resp, _ = doReq(t, "PUT", base+"/api/v1/messages/"+eventID+"/bookmark", bob, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("non-member bookmark should fail")
	}

	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+eventID+"/bookmark", alice, nil)
	if resp.StatusCode != http.StatusOK || out["bookmarked"] != true {
		t.Fatalf("bookmark: %d %v", resp.StatusCode, out)
	}
	// Idempotent repeat.
	resp, _ = doReq(t, "PUT", base+"/api/v1/messages/"+eventID+"/bookmark", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("repeat bookmark: %d", resp.StatusCode)
	}

	// Edited content is reflected in saved messages.
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+eventID, alice, map[string]any{"content": "edited saved message"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/bookmarks", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list bookmarks: %d %v", resp.StatusCode, out)
	}
	list := out["bookmarks"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected 1 bookmark, got %d: %v", len(list), list)
	}
	bm := list[0].(map[string]any)
	if bm["event_id"] != eventID || bm["content"] != "edited saved message" || bm["channel_name"] != "general" || bm["community_id"] != communityID {
		t.Fatalf("unexpected bookmark view: %v", bm)
	}

	// Another member can bookmark too and only sees own list.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/bookmarks", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["bookmarks"].([]any)) != 0 {
		t.Fatalf("bob should have no bookmarks: %d %v", resp.StatusCode, out)
	}

	// Deleted messages disappear from saved messages.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/messages/"+eventID, alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/bookmarks", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["bookmarks"].([]any)) != 0 {
		t.Fatalf("deleted bookmark should be hidden: %d %v", resp.StatusCode, out)
	}

	// Unbookmark is idempotent.
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+eventID+"/bookmark", alice, nil)
	if resp.StatusCode != http.StatusOK || out["bookmarked"] != false {
		t.Fatalf("unbookmark: %d %v", resp.StatusCode, out)
	}
	if strings.TrimSpace(eventID) == "" {
		t.Fatal("empty event id")
	}
}
