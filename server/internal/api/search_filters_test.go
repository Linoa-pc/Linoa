package api

import (
	"net/http"
	"net/url"
	"testing"
)

func TestMessageSearchFilters(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	aliceHandle := "alice@" + testServerName
	bobHandle := "bob@" + testServerName

	communityID, generalID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Filters", "join_policy": "open", "visibility": "unlisted",
	})
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/channels", alice, map[string]any{"name": "random"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create random channel: %d %v", resp.StatusCode, out)
	}
	randomID := out["channel"].(map[string]any)["channel_id"].(string)

	send := func(token, channelID, content string, attachments []map[string]any) string {
		t.Helper()
		body := map[string]any{"content": content}
		if len(attachments) > 0 {
			body["attachments"] = attachments
		}
		resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", token, body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("send message: %d %v", resp.StatusCode, out)
		}
		return out["event"].(map[string]any)["event_id"].(string)
	}

	img := uploadAttachment(t, base, alice, "photo.png", "image/png", []byte("png-data"))
	pdf := uploadAttachment(t, base, bob, "doc.pdf", "application/pdf", []byte("pdf-data"))
	alphaID := send(alice, generalID, "alpha from alice", nil)
	_ = send(bob, generalID, "beta from bob", nil)
	gammaID := send(bob, randomID, "gamma in random", nil)
	deltaID := send(bob, randomID, "delta report", []map[string]any{pdf})
	imgID := send(alice, generalID, "epsilon photo", []map[string]any{img})
	editedID := send(alice, generalID, "zeta original wording", nil)
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+editedID, alice, map[string]any{"content": "zeta updated wording"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit message: %d %v", resp.StatusCode, out)
	}

	scope := "&community_id=" + url.QueryEscape(communityID)
	search := func(q string) []map[string]any {
		t.Helper()
		resp, out := doReq(t, "GET", base+"/api/v1/search?q="+url.QueryEscape(q)+scope, alice, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search %q: status=%d body=%v", q, resp.StatusCode, out)
		}
		raw, _ := out["results"].([]any)
		results := make([]map[string]any, 0, len(raw))
		for _, item := range raw {
			results = append(results, item.(map[string]any))
		}
		return results
	}
	expectOne := func(q, eventID string) {
		t.Helper()
		res := search(q)
		if len(res) != 1 || res[0]["event_id"] != eventID {
			t.Fatalf("search %q: expected [%s], got %v", q, eventID, res)
		}
	}

	// from:
	res := search("from:alice")
	if len(res) != 3 {
		t.Fatalf("from:alice expected 3 results, got %d: %v", len(res), res)
	}
	for _, r := range res {
		if r["actor"] != aliceHandle {
			t.Fatalf("from:alice returned actor %v", r["actor"])
		}
	}
	expectOne("from:"+bobHandle+" report", deltaID)
	expectOne("from:alice alpha", alphaID)

	// in: channel name and ID
	randomRes := search("in:random")
	if len(randomRes) != 2 {
		t.Fatalf("in:random expected 2 results, got %d", len(randomRes))
	}
	for _, r := range randomRes {
		if r["channel_id"] != randomID {
			t.Fatalf("in:random returned channel %v", r["channel_id"])
		}
	}
	expectOne("in:#random report", deltaID)
	expectOne("in:"+randomID+" gamma", gammaID)

	// has: attachment/media
	if got := len(search("has:attachment")); got != 2 {
		t.Fatalf("has:attachment expected 2, got %d", got)
	}
	imgRes := search("has:image")
	if len(imgRes) != 1 || imgRes[0]["event_id"] != imgID {
		t.Fatalf("has:image unexpected: %v", imgRes)
	}
	expectOne("has:file report", deltaID)

	// dates
	expectOne("after:2000-01-01 updated", editedID)
	if got := len(search("before:2000-01-01")); got != 0 {
		t.Fatalf("before:2000-01-01 expected 0, got %d", got)
	}
	expectOne("after:2000-01-01 before:2999-01-01 alpha", alphaID)
	if got := len(search("before:2000-01-01 alpha")); got != 0 {
		t.Fatalf("before old date + text expected 0, got %d", got)
	}

	// Bad filter value.
	resp, out = doReq(t, "GET", base+"/api/v1/search?q="+url.QueryEscape("has:bogus")+scope, alice, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad has filter status=%d body=%v", resp.StatusCode, out)
	}
}
