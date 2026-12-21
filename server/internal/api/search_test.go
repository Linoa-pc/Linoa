package api

import (
	"net/http"
	"net/url"
	"testing"
)

func TestMessageSearchPermissions(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	aliceAccess, _, _ := registerUser(t, base, "alice")
	bobAccess, _, _ := registerUser(t, base, "bob")
	carolAccess, _, _ := registerUser(t, base, "carol")

	communityID, channelID, _ := mustCreateCommunity(t, base, aliceAccess, map[string]any{
		"name": "Search", "join_policy": "open", "visibility": "unlisted",
	})
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bobAccess, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join: %d %v", resp.StatusCode, out)
	}
	for _, content := range []string{"hello searchable world", "another message"} {
		resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", aliceAccess, map[string]any{"content": content})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("send: %d %v", resp.StatusCode, out)
		}
	}
	resp, out = doReq(t, "GET", base+"/api/v1/search?q="+url.QueryEscape("SEARCHABLE")+"&community_id="+communityID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["results"].([]any)) != 1 {
		t.Fatalf("member search: %d %v", resp.StatusCode, out)
	}
	result := out["results"].([]any)[0].(map[string]any)
	if result["channel_id"] != channelID || result["channel_name"] != "general" || result["content"] != "hello searchable world" {
		t.Fatalf("unexpected search result: %v", result)
	}
	// Non-members must not see messages.
	resp, out = doReq(t, "GET", base+"/api/v1/search?q=searchable", carolAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["results"].([]any)) != 0 {
		t.Fatalf("non-member search: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/search?q=nomatch", bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["results"].([]any)) != 0 {
		t.Fatalf("no-match search: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/search?q=", bobAccess, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty query status %d", resp.StatusCode)
	}

	// Edited content replaces the original for search.
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", aliceAccess, map[string]any{"content": "original wording"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send editable: %d %v", resp.StatusCode, out)
	}
	editableID := out["event"].(map[string]any)["event_id"].(string)
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+editableID, aliceAccess, map[string]any{"content": "updated phrasing"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit message: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/search?q="+url.QueryEscape("updated phrasing")+"&community_id="+communityID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["results"].([]any)) != 1 {
		t.Fatalf("search edited content: %d %v", resp.StatusCode, out)
	}
	if got := out["results"].([]any)[0].(map[string]any)["content"]; got != "updated phrasing" {
		t.Fatalf("search should return edited content, got %v", got)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/search?q="+url.QueryEscape("original wording")+"&community_id="+communityID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["results"].([]any)) != 0 {
		t.Fatalf("old edited-away content should not match: %d %v", resp.StatusCode, out)
	}

	// Attachment filenames are searchable.
	ref := uploadAttachment(t, base, aliceAccess, "quarterly-report.pdf", "application/pdf", []byte("pdf-bytes"))
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", aliceAccess, map[string]any{
		"content": "see attached", "attachments": []map[string]any{ref},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send attachment: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/search?q="+url.QueryEscape("quarterly-report")+"&community_id="+communityID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["results"].([]any)) != 1 {
		t.Fatalf("search attachment filename: %d %v", resp.StatusCode, out)
	}
	if got := out["results"].([]any)[0].(map[string]any)["content"].(string); got == "" {
		t.Fatalf("attachment search result missing filename context: %v", out)
	}
}
