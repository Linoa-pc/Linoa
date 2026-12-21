package api

import (
	"net/http"
	"testing"
)

func TestBotCommands(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	charlie, _, _ := registerUser(t, base, "charlie")
	communityID, _, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Commands", "join_policy": "open", "visibility": "unlisted",
	})
	otherCommunityID, _, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Other", "join_policy": "open", "visibility": "unlisted",
	})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d", resp.StatusCode)
	}

	resp, out := doReq(t, "POST", base+"/api/v1/server/bots", alice, map[string]any{
		"handle": "helper", "display_name": "Helper Bot",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bot: %d %v", resp.StatusCode, out)
	}
	botToken := out["access_token"].(string)

	// Human accounts cannot use bot command management routes.
	resp, _ = doReq(t, "GET", base+"/api/v1/bots/@me/commands", alice, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("human list own commands status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "PUT", base+"/api/v1/bots/@me/commands/poll", alice, map[string]any{"description": "nope"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("human register command status=%d", resp.StatusCode)
	}

	// Validation.
	resp, _ = doReq(t, "PUT", base+"/api/v1/bots/@me/commands/BadName", botToken, map[string]any{"description": "bad"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid command name status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "PUT", base+"/api/v1/bots/@me/commands/poll", botToken, map[string]any{"description": "  "})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty description status=%d", resp.StatusCode)
	}

	// Register, update, and list commands as the bot.
	resp, out = doReq(t, "PUT", base+"/api/v1/bots/@me/commands/poll", botToken, map[string]any{
		"description": "Create a poll in this channel", "args_hint": "question | option1 | option2",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register command: %d %v", resp.StatusCode, out)
	}
	cmd := out["command"].(map[string]any)
	cmdID := cmd["command_id"].(string)
	if cmd["name"] != "poll" || cmd["args_hint"] != "question | option1 | option2" {
		t.Fatalf("unexpected command: %v", out)
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/bots/@me/commands/poll", botToken, map[string]any{
		"description": "Create a poll", "args_hint": "question | options...",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update command: %d %v", resp.StatusCode, out)
	}
	if out["command"].(map[string]any)["command_id"] != cmdID {
		t.Fatalf("update should preserve command id: %v", out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/bots/@me/commands", botToken, nil)
	if resp.StatusCode != http.StatusOK || len(out["commands"].([]any)) != 1 {
		t.Fatalf("own commands: %d %v", resp.StatusCode, out)
	}

	// Commands are only exposed in communities where the bot is a member.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/commands", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["commands"].([]any)) != 0 {
		t.Fatalf("commands before bot join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", botToken, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bot join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/commands", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list community commands: %d %v", resp.StatusCode, out)
	}
	list := out["commands"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected 1 command, got %v", out)
	}
	c := list[0].(map[string]any)
	botInfo := c["bot"].(map[string]any)
	if c["name"] != "poll" || c["description"] != "Create a poll" || c["args_hint"] != "question | options..." ||
		botInfo["handle"] != "helper@server-a.example" || botInfo["display_name"] != "Helper Bot" {
		t.Fatalf("unexpected community command: %v", c)
	}
	// Non-members cannot list commands.
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/commands", charlie, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member list commands status=%d", resp.StatusCode)
	}
	// The bot has not joined the other community, so its commands are hidden there.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+otherCommunityID+"/commands", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["commands"].([]any)) != 0 {
		t.Fatalf("commands leaked into unrelated community: %d %v", resp.StatusCode, out)
	}

	// Delete removes the command.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/bots/@me/commands/missing", botToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing command status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/bots/@me/commands/poll", botToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete command status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/commands", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["commands"].([]any)) != 0 {
		t.Fatalf("commands after delete: %d %v", resp.StatusCode, out)
	}
}
