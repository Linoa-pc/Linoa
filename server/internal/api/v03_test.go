package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func newTestAPIService(t *testing.T, mode string) (*httptest.Server, *core.Service) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureServerSettings(context.Background(), "Server A", "", mode, true); err != nil {
		t.Fatal(err)
	}
	_, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(st, testServerName, ulid.New("key"), priv, testCreatedAt, filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{ServerName: testServerName}, svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return ts, svc
}

func TestChannelSlowmode(t *testing.T) {
	base := newTestAPI(t, "open").URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	resp, out := doReq(t, "POST", base+"/api/v1/communities", alice, map[string]any{
		"name": "Slow", "localpart": "slow", "join_policy": "open", "visibility": "unlisted",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create community: %d %v", resp.StatusCode, out)
	}
	communityID := out["community"].(map[string]any)["community_id"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/channels", alice, map[string]any{
		"name": "slow", "slowmode_seconds": 60,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create slow channel: %d %v", resp.StatusCode, out)
	}
	ch := out["channel"].(map[string]any)
	if int(ch["slowmode_seconds"].(float64)) != 60 {
		t.Fatalf("slowmode_seconds not returned: %v", ch)
	}
	channelID := ch["channel_id"].(string)

	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "first"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first bob message: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "second"})
	if resp.StatusCode != http.StatusTooManyRequests || errCode(out) != "rate_limited" {
		t.Fatalf("second bob message should be rate limited: %d %v", resp.StatusCode, out)
	}
	// Owner bypasses slow mode.
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "owner 1"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner first: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "owner 2"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner second: %d %v", resp.StatusCode, out)
	}
	// Clearing slow mode allows Bob to send again immediately.
	resp, out = doReq(t, "PATCH", base+"/api/v1/channels/"+channelID, alice, map[string]any{"slowmode_seconds": 0})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear slowmode: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "now allowed"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob after clearing slowmode: %d %v", resp.StatusCode, out)
	}
}

func TestScheduledMessages(t *testing.T) {
	ts, svc := newTestAPIService(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")

	resp, out := doReq(t, "POST", base+"/api/v1/communities", alice, map[string]any{
		"name": "Scheduled", "localpart": "scheduled", "join_policy": "open", "visibility": "unlisted",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create community: %d %v", resp.StatusCode, out)
	}
	community := out["community"].(map[string]any)
	channelID := community["channels"].([]any)[0].(map[string]any)["channel_id"].(string)

	when := formatTime(time.Now().UTC().Add(time.Hour))
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/scheduled-messages", alice, map[string]any{
		"content": "future hello", "scheduled_for": when,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("schedule message: %d %v", resp.StatusCode, out)
	}
	schedule := out["scheduled_message"].(map[string]any)
	scheduleID := schedule["schedule_id"].(string)
	if schedule["content"] != "future hello" {
		t.Fatalf("unexpected scheduled message: %v", schedule)
	}
	// Past timestamps are rejected.
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/scheduled-messages", alice, map[string]any{
		"content": "past", "scheduled_for": formatTime(time.Now().UTC().Add(-time.Minute)),
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("past schedule status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/scheduled-messages", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["scheduled_messages"].([]any)) != 1 {
		t.Fatalf("list scheduled: %d %v", resp.StatusCode, out)
	}
	// Cancel flow.
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/scheduled-messages", alice, map[string]any{
		"content": "cancel me", "scheduled_for": when,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("schedule cancel target: %d %v", resp.StatusCode, out)
	}
	cancelID := out["scheduled_message"].(map[string]any)["schedule_id"].(string)
	resp, _ = doReq(t, "DELETE", base+"/api/v1/scheduled-messages/"+cancelID, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel scheduled status=%d", resp.StatusCode)
	}
	// Make the remaining scheduled message due, then run the worker once.
	if _, err := svc.Store().DB().Exec(`UPDATE scheduled_messages SET scheduled_for = ? WHERE schedule_id = ?`,
		formatTime(time.Now().UTC().Add(-time.Minute)), scheduleID); err != nil {
		t.Fatal(err)
	}
	if err := svc.ProcessScheduledMessagesOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list messages: %d %v", resp.StatusCode, out)
	}
	found := false
	for _, raw := range out["events"].([]any) {
		ev := raw.(map[string]any)
		if ev["type"] == "message.created" {
			if payload, ok := ev["payload"].(map[string]any); ok && payload["content"] == "future hello" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("scheduled message was not sent: %v", out["events"])
	}
	resp, out = doReq(t, "GET", base+"/api/v1/scheduled-messages", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["scheduled_messages"].([]any)) != 0 {
		t.Fatalf("scheduled queue should be empty: %d %v", resp.StatusCode, out)
	}
}

func TestMessageEditHistory(t *testing.T) {
	base := newTestAPI(t, "open").URL
	alice, _, _ := registerUser(t, base, "alice")
	resp, out := doReq(t, "POST", base+"/api/v1/communities", alice, map[string]any{
		"name": "History", "localpart": "history", "join_policy": "open", "visibility": "unlisted",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create community: %d %v", resp.StatusCode, out)
	}
	community := out["community"].(map[string]any)
	channelID := community["channels"].([]any)[0].(map[string]any)["channel_id"].(string)

	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "v1"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send: %d %v", resp.StatusCode, out)
	}
	eventID := out["event"].(map[string]any)["event_id"].(string)
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+eventID, alice, map[string]any{"content": "v2"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit 1: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+eventID, alice, map[string]any{"content": "v3"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit 2: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/messages/"+eventID+"/history", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("history: %d %v", resp.StatusCode, out)
	}
	versions := out["versions"].([]any)
	if len(versions) != 3 {
		t.Fatalf("expected 3 versions, got %v", versions)
	}
	want := []string{"v1", "v2", "v3"}
	for i, raw := range versions {
		v := raw.(map[string]any)
		if v["content"] != want[i] {
			t.Fatalf("version %d content=%v want=%s", i, v["content"], want[i])
		}
	}
	if versions[0].(map[string]any)["kind"] != "original" || versions[1].(map[string]any)["kind"] != "edit" {
		t.Fatalf("unexpected kinds: %v", versions)
	}
	// Deleted messages hide history content.
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+eventID, alice, map[string]any{})
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/messages/"+eventID+"/history", alice, nil)
	if resp.StatusCode != http.StatusOK || out["deleted"] != true || len(out["versions"].([]any)) != 0 {
		t.Fatalf("deleted history: %d %v", resp.StatusCode, out)
	}
}
