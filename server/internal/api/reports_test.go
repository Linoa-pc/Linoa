package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func sendTestMessage(t *testing.T, base, token, channelID, content string) string {
	t.Helper()
	resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", token, map[string]any{
		"content": content, "reply_to": nil, "attachments": []any{}, "mentions": []any{}, "mention_roles": []any{}, "mention_everyone": false,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send message: %d %v", resp.StatusCode, out)
	}
	return out["event"].(map[string]any)["event_id"].(string)
}

func TestModerationReportsLocalAndFederated(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Reports", "join_policy": "open", "visibility": "unlisted",
	})
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}
	resp, me := doReq(t, "GET", base+"/api/v1/users/@me", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me: %d", resp.StatusCode)
	}
	aliceHandle := me["handle"].(string)
	resp, meBob := doReq(t, "GET", base+"/api/v1/users/@me", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me bob: %d", resp.StatusCode)
	}
	bobHandle := meBob["handle"].(string)

	msgID := sendTestMessage(t, base, alice, channelID, "spam message body")

	// Bob reports the message.
	resp, out = doReq(t, "POST", base+"/api/v1/messages/"+msgID+"/report", bob, map[string]any{"reason": "spam link"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("report message: %d %v", resp.StatusCode, out)
	}
	report := out["report"].(map[string]any)
	reportID := report["report_id"].(string)
	if report["status"] != "open" || report["reporter"] != bobHandle || report["reason"] != "spam link" {
		t.Fatalf("unexpected report: %v", report)
	}
	msg, _ := report["message"].(map[string]any)
	if msg == nil || msg["content"] != "spam message body" || msg["actor"] != aliceHandle {
		t.Fatalf("unexpected report message snapshot: %v", report["message"])
	}

	// Duplicate report by the same user returns the existing record.
	resp, out = doReq(t, "POST", base+"/api/v1/messages/"+msgID+"/report", bob, map[string]any{"reason": "spam again"})
	if resp.StatusCode != http.StatusOK || out["report"].(map[string]any)["report_id"] != reportID || out["created"] != false {
		t.Fatalf("duplicate report: %d %v", resp.StatusCode, out)
	}

	// Empty reason is rejected.
	resp, _ = doReq(t, "POST", base+"/api/v1/messages/"+msgID+"/report", bob, map[string]any{"reason": "  "})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty reason status=%d", resp.StatusCode)
	}

	// A regular member cannot list reports.
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/reports?status=open", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-moderator report list status=%d", resp.StatusCode)
	}
	// Owner can list open reports.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/reports?status=open", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["reports"].([]any)) != 1 {
		t.Fatalf("owner report list: %d %v", resp.StatusCode, out)
	}
	// Resolve the report.
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID+"/reports/"+reportID, alice, map[string]any{
		"status": "resolved", "note": "handled",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve report: %d %v", resp.StatusCode, out)
	}
	updated := out["report"].(map[string]any)
	if updated["status"] != "resolved" || updated["resolved_by"] != aliceHandle || updated["resolution_note"] != "handled" {
		t.Fatalf("unexpected resolved report: %v", updated)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/reports?status=open", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["reports"].([]any)) != 0 {
		t.Fatalf("open reports after resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/reports?status=all", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["reports"].([]any)) != 1 {
		t.Fatalf("all reports after resolve: %d %v", resp.StatusCode, out)
	}
	// Reopen clears resolution metadata.
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID+"/reports/"+reportID, alice, map[string]any{"status": "open"})
	if resp.StatusCode != http.StatusOK || out["report"].(map[string]any)["status"] != "open" || out["report"].(map[string]any)["resolved_by"] != nil {
		t.Fatalf("reopen report: %d %v", resp.StatusCode, out)
	}

	// Deleted messages cannot be reported.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/messages/"+msgID, alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete message: %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/messages/"+msgID+"/report", bob, map[string]any{"reason": "late report"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("report deleted message status=%d", resp.StatusCode)
	}

	// Federated: report filed through the home server reaches the host and
	// its moderation queue can be read and resolved through the participant.
	A := startFedServer(t)
	B := startFedServer(t)
	aliceA, _, _ := registerUser(t, A.url, "alice")
	bobB, _, _ := registerUser(t, B.url, "bob")
	fedCommunityID, fedChannelID, _ := mustCreateCommunity(t, A.url, aliceA, map[string]any{
		"name": "Fed Reports", "localpart": "fedreports", "join_policy": "open", "visibility": "public",
	})
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!fedreports@"+A.name), bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/join", bobB, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join fed: %d %v", resp.StatusCode, out)
	}
	fedMsgID := sendTestMessage(t, A.url, aliceA, fedChannelID, "remote reported message")
	waitFor(t, 5*time.Second, "B replica sees reported message", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/channels/"+fedChannelID+"/messages?limit=10", bobB, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		evs, _ := o["events"].([]any)
		for _, raw := range evs {
			if evm, _ := raw.(map[string]any); evm["event_id"] == fedMsgID {
				return true
			}
		}
		return false
	})
	resp, out = doReq(t, "POST", B.url+"/api/v1/messages/"+fedMsgID+"/report", bobB, map[string]any{"reason": "federated spam"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote report via B: %d %v", resp.StatusCode, out)
	}
	fedReportID := out["report"].(map[string]any)["report_id"].(string)
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+fedCommunityID+"/reports?status=open", aliceA, nil)
	if resp.StatusCode != http.StatusOK || len(out["reports"].([]any)) != 1 {
		t.Fatalf("host report list: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/reports?status=open", bobB, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("remote non-moderator list status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+fedCommunityID+"/roles", aliceA, map[string]any{
		"name": "Mods", "permissions": []string{"manage_messages", "send_messages"}, "position": 10, "color": "#8bf3e6", "mentionable": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create mod role: %d %v", resp.StatusCode, out)
	}
	roleID := out["role"].(map[string]any)["role_id"].(string)
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/communities/"+fedCommunityID+"/members/"+url.PathEscape("bob@"+B.name), aliceA, map[string]any{"roles": []string{roleID}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign mod role: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/reports?status=open", bobB, nil)
	if resp.StatusCode != http.StatusOK || len(out["reports"].([]any)) != 1 {
		t.Fatalf("remote moderator list: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/communities/"+fedCommunityID+"/reports/"+fedReportID, bobB, map[string]any{
		"status": "dismissed", "note": "not spam",
	})
	if resp.StatusCode != http.StatusOK || out["report"].(map[string]any)["status"] != "dismissed" {
		t.Fatalf("remote moderator update: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+fedCommunityID+"/reports?status=all", aliceA, nil)
	if resp.StatusCode != http.StatusOK || len(out["reports"].([]any)) != 1 {
		t.Fatalf("host all reports: %d %v", resp.StatusCode, out)
	}
	hostRep := out["reports"].([]any)[0].(map[string]any)
	if hostRep["status"] != "dismissed" || hostRep["resolved_by"] != "bob@"+B.name {
		t.Fatalf("unexpected host report after remote update: %v", hostRep)
	}
}
