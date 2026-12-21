package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/studio-nosa/linoa/server/internal/event"
)

func mustCreateCommunity(t *testing.T, base, token string, body map[string]any) (communityID, channelID, everyoneRoleID string) {
	t.Helper()
	resp, out := doReq(t, "POST", base+"/api/v1/communities", token, body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create community: %d %v", resp.StatusCode, out)
	}
	c := out["community"].(map[string]any)
	communityID = c["community_id"].(string)
	channels := c["channels"].([]any)
	if len(channels) != 1 {
		t.Fatalf("expected default channel, got %v", channels)
	}
	channelID = channels[0].(map[string]any)["channel_id"].(string)
	roles := c["roles"].([]any)
	if len(roles) != 1 {
		t.Fatalf("expected @everyone role, got %v", roles)
	}
	everyoneRoleID = roles[0].(map[string]any)["role_id"].(string)
	return
}

func eventFrom(t *testing.T, out map[string]any) *event.Event {
	t.Helper()
	raw, err := json.Marshal(out["event"])
	if err != nil {
		t.Fatal(err)
	}
	var ev event.Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatalf("unmarshal event: %v (%s)", err, raw)
	}
	return &ev
}

func TestCommunityLifecycleAndMessaging(t *testing.T) {
	ts, pub := newTestAPIWithPub(t, "open")
	base := ts.URL
	aliceAccess, _, _ := registerUser(t, base, "alice")
	bobAccess, _, _ := registerUser(t, base, "bob")
	carolAccess, _, _ := registerUser(t, base, "carol")

	communityID, channelID, everyoneRoleID := mustCreateCommunity(t, base, aliceAccess, map[string]any{
		"name": "Gaming", "description": "A federated gaming community", "visibility": "public", "join_policy": "open",
	})

	// Creator sees it in their list.
	resp, out := doReq(t, "GET", base+"/api/v1/communities", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 1 {
		t.Fatalf("list communities: %d %v", resp.StatusCode, out)
	}

	// Bob joins (open policy).
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bobAccess, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["members"].([]any)) != 2 {
		t.Fatalf("members: %d %v", resp.StatusCode, out)
	}
	// Carol is not a member.
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", carolAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member list members status %d", resp.StatusCode)
	}

	// Bob sends a message.
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", bobAccess, map[string]any{"content": "Hello from Bob"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send message: %d %v", resp.StatusCode, out)
	}
	bobMsg := eventFrom(t, out)
	if bobMsg.Type != "message.created" || bobMsg.Seq == 0 || !strings.HasPrefix(bobMsg.EventID, "evt_") {
		t.Fatalf("unexpected message event: %+v", bobMsg)
	}
	if bobMsg.Actor != "bob@server-a.example" {
		t.Fatalf("actor = %q", bobMsg.Actor)
	}
	// End-to-end signature verification with the server's public key.
	if err := event.Verify(bobMsg, testServerName, pub, pub); err != nil {
		t.Fatalf("canonical event signature invalid: %v", err)
	}

	// Carol (non-member) cannot read messages.
	resp, _ = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages", carolAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member read status %d", resp.StatusCode)
	}

	// Alice replies.
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", aliceAccess, map[string]any{
		"content": "Welcome!", "reply_to": bobMsg.EventID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("alice send: %d %v", resp.StatusCode, out)
	}

	// Bob reacts, duplicate is a no-op, then removes.
	emojiPath := url.PathEscape("👍")
	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["event"] == nil {
		t.Fatalf("reaction add: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["event"] != nil {
		t.Fatalf("duplicate reaction should be no-op: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["event"] == nil {
		t.Fatalf("reaction remove: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["event"] != nil {
		t.Fatalf("duplicate reaction removal should be no-op: %d %v", resp.StatusCode, out)
	}

	// Bob edits; Alice cannot edit Bob's message.
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+bobMsg.EventID, bobAccess, map[string]any{"content": "Hello edited"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "PATCH", base+"/api/v1/messages/"+bobMsg.EventID, aliceAccess, map[string]any{"content": "hijack"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-author edit status %d", resp.StatusCode)
	}

	// Delete triggers verifiable redaction of the message and its edits.
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+bobMsg.EventID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %v", resp.StatusCode, out)
	}
	delEv := eventFrom(t, out)
	if delEv.Type != "message.deleted" {
		t.Fatalf("delete event type %q", delEv.Type)
	}
	// Idempotent repeat delete returns the same deletion event.
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+bobMsg.EventID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK || eventFrom(t, out).EventID != delEv.EventID {
		t.Fatalf("repeat delete: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages?limit=100", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list messages: %d %v", resp.StatusCode, out)
	}
	var sawRedactedCreated, sawRedactedEdit, sawLiveAlice bool
	for _, raw := range out["events"].([]any) {
		m := raw.(map[string]any)
		typ := m["type"].(string)
		payload := m["payload"].(map[string]any)
		if typ == "message.created" && m["event_id"] == bobMsg.EventID {
			if red, _ := payload["redacted"].(bool); red {
				sawRedactedCreated = true
			}
			if m["payload_sha256"] != bobMsg.PayloadSHA256 {
				t.Fatalf("redaction changed payload_sha256")
			}
		}
		if typ == "message.edited" {
			if red, _ := payload["redacted"].(bool); red {
				sawRedactedEdit = true
			}
		}
		if typ == "message.created" && m["actor"] == "alice@server-a.example" {
			sawLiveAlice = true
		}
	}
	if !sawRedactedCreated || !sawRedactedEdit || !sawLiveAlice {
		t.Fatalf("redaction state wrong: created=%v edit=%v alice=%v", sawRedactedCreated, sawRedactedEdit, sawLiveAlice)
	}
	// Reacting to a deleted message is rejected.
	resp, _ = doReq(t, "PUT", base+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, aliceAccess, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reaction on deleted status %d", resp.StatusCode)
	}

	// Community stream: metadata events full, message events stubbed.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/events?since=0&limit=100", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("community events: %d %v", resp.StatusCode, out)
	}
	items := out["events"].([]any)
	gotStub := false
	gotFull := false
	for _, raw := range items {
		m := raw.(map[string]any)
		if m["type"] == "redacted" {
			gotStub = true
			if _, ok := m["event_id"]; ok {
				t.Fatalf("stub must not carry event_id: %v", m)
			}
		} else if m["type"] == "community.created" {
			gotFull = true
		}
	}
	if !gotStub || !gotFull {
		t.Fatalf("stream expected stubs and community event: %v", out)
	}

	// Read state.
	resp, _ = doReq(t, "PUT", base+"/api/v1/channels/"+channelID+"/read", aliceAccess, map[string]any{"last_read_seq": int(bobMsg.Seq)})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("set read state status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/read-states?community_id="+communityID, aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["read_states"].([]any)) != 1 {
		t.Fatalf("read states: %d %v", resp.StatusCode, out)
	}

	// Discovery lists the public community without auth.
	resp, out = doReq(t, "GET", base+"/api/v1/discover/communities", "", nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 1 {
		t.Fatalf("discover: %d %v", resp.StatusCode, out)
	}

	// Bob leaves; owner cannot leave.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/leave", aliceAccess, nil)
	if resp.StatusCode != http.StatusConflict || errCode(out) != "owner_cannot_leave" {
		t.Fatalf("owner leave: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/leave", bobAccess, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("bob leave status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages", bobAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("left member read status %d", resp.StatusCode)
	}
	_ = everyoneRoleID
}

func TestRolesHierarchyTimeoutAndChannelOverrides(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	aliceAccess, _, _ := registerUser(t, base, "alice")
	bobAccess, _, _ := registerUser(t, base, "bob")
	carolAccess, _, _ := registerUser(t, base, "carol")

	communityID, channelID, everyoneRoleID := mustCreateCommunity(t, base, aliceAccess, map[string]any{
		"name": "Ops", "join_policy": "open", "visibility": "unlisted",
	})
	for _, tok := range []string{bobAccess, carolAccess} {
		resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", tok, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("join: %d %v", resp.StatusCode, out)
		}
	}

	// Owner creates a Moderator role.
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/roles", aliceAccess, map[string]any{
		"name": "Moderator", "position": 1, "permissions": []string{"moderate_members", "manage_messages", "manage_roles"}, "mentionable": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create role: %d %v", resp.StatusCode, out)
	}
	modRoleID := out["role"].(map[string]any)["role_id"].(string)

	// Owner assigns Moderator to Bob.
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("bob@server-a.example"), aliceAccess, map[string]any{
		"roles": []string{modRoleID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign role: %d %v", resp.StatusCode, out)
	}

	// Bob (rank 1) cannot create a role at/above his rank or grant missing permissions.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/roles", bobAccess, map[string]any{
		"name": "Super", "position": 2, "permissions": []string{},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("role above rank status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/roles", bobAccess, map[string]any{
		"name": "Escalate", "position": 0, "permissions": []string{"manage_channels"},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("permission escalation status %d", resp.StatusCode)
	}
	// Bob can create a lower role whose permissions are a subset of his own.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/roles", bobAccess, map[string]any{
		"name": "Helper", "position": 0, "permissions": []string{"send_messages"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("lower role create: %d %v", resp.StatusCode, out)
	}

	// Bob cannot kick the owner or a same/higher-ranked member.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("alice@server-a.example"), bobAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("kick owner status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("bob@server-a.example"), bobAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("self kick status %d", resp.StatusCode)
	}

	// Bob times out Carol; Carol cannot send while timed out.
	future := "2099-01-01T00:00:00.000Z"
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("carol@server-a.example")+"/timeout", bobAccess, map[string]any{"until": future})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("timeout: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", carolAccess, map[string]any{"content": "hi"})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "timed_out" {
		t.Fatalf("timed out send: %d %v", resp.StatusCode, out)
	}
	// Clearing timeout restores posting.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("carol@server-a.example")+"/timeout", bobAccess, map[string]any{"until": nil})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear timeout status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", carolAccess, map[string]any{"content": "back"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("post after timeout status %d", resp.StatusCode)
	}

	// Channel override: deny send_messages for @everyone, allow for Moderator.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/channels", aliceAccess, map[string]any{
		"name": "announcements", "visibility": "public",
		"overrides": []map[string]any{
			{"role_id": everyoneRoleID, "allow": []string{}, "deny": []string{"send_messages"}},
			{"role_id": modRoleID, "allow": []string{"send_messages"}, "deny": []string{}},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create announcements: %d %v", resp.StatusCode, out)
	}
	annID := out["channel"].(map[string]any)["channel_id"].(string)
	// Carol is not a moderator: denied.
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+annID+"/messages", carolAccess, map[string]any{"content": "spam"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("override deny status %d", resp.StatusCode)
	}
	// Bob is a moderator: allowed via override allow.
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+annID+"/messages", bobAccess, map[string]any{"content": "announcement"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("override allow: %d %v", resp.StatusCode, out)
	}
	// Owner always allowed.
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+annID+"/messages", aliceAccess, map[string]any{"content": "owner announcement"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner override status %d", resp.StatusCode)
	}

	// Restricted channel: only audiences can read.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/channels", aliceAccess, map[string]any{
		"name": "mod-only", "visibility": "restricted", "allowed_roles": []string{modRoleID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create restricted: %d %v", resp.StatusCode, out)
	}
	restrictedID := out["channel"].(map[string]any)["channel_id"].(string)
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+restrictedID+"/messages", aliceAccess, map[string]any{"content": "secret"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner restricted send status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/channels/"+restrictedID+"/messages", bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("moderator restricted read status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/channels/"+restrictedID+"/messages", carolAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-audience restricted read status %d", resp.StatusCode)
	}

	// Kick then ban Carol.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("carol@server-a.example"), bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kick status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/bans", bobAccess, map[string]any{"user": "carol@server-a.example"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ban status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", carolAccess, map[string]any{})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "user_banned" {
		t.Fatalf("banned rejoin: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/bans", bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["bans"].([]any)) != 1 {
		t.Fatalf("list bans: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/bans", carolAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-mod list bans status %d", resp.StatusCode)
	}
	// Unban allows rejoin.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID+"/bans/"+url.PathEscape("carol@server-a.example"), bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unban status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/bans", bobAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["bans"].([]any)) != 0 {
		t.Fatalf("list bans after unban: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", carolAccess, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rejoin after unban status %d", resp.StatusCode)
	}
}

func containsString(list []any, want string) bool {
	for _, item := range list {
		if s, _ := item.(string); s == want {
			return true
		}
	}
	return false
}

func TestChannelManagementPermissions(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	aliceAccess, _, _ := registerUser(t, base, "alice")
	bobAccess, _, _ := registerUser(t, base, "bob")

	communityID, channelID, _ := mustCreateCommunity(t, base, aliceAccess, map[string]any{
		"name": "Ops", "join_policy": "open", "visibility": "unlisted",
	})
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bobAccess, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join: %d %v", resp.StatusCode, out)
	}

	// Owner has full permissions; a plain member cannot manage channels.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID, aliceAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner get community: %d %v", resp.StatusCode, out)
	}
	if perms, _ := out["community"].(map[string]any)["permissions"].([]any); !containsString(perms, "manage_channels") {
		t.Fatalf("owner permissions missing manage_channels: %v", out["community"])
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob get community: %d %v", resp.StatusCode, out)
	}
	if perms, _ := out["community"].(map[string]any)["permissions"].([]any); containsString(perms, "manage_channels") {
		t.Fatalf("plain member must not have manage_channels: %v", perms)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/channels", bobAccess, map[string]any{"name": "nope"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("plain member create channel status %d", resp.StatusCode)
	}

	// Grant Bob a role with manage_channels.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/roles", aliceAccess, map[string]any{
		"name": "Channel Admin", "position": 1, "permissions": []string{"manage_channels"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create role: %d %v", resp.StatusCode, out)
	}
	roleID := out["role"].(map[string]any)["role_id"].(string)
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("bob@server-a.example"), aliceAccess, map[string]any{
		"roles": []string{roleID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign role: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob get community after role: %d %v", resp.StatusCode, out)
	}
	if perms, _ := out["community"].(map[string]any)["permissions"].([]any); !containsString(perms, "manage_channels") {
		t.Fatalf("channel admin permissions missing manage_channels: %v", perms)
	}

	// Channel administrator can create and delete channels.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/channels", bobAccess, map[string]any{"name": "ops-chat"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("channel admin create: %d %v", resp.StatusCode, out)
	}
	newChannelID := out["channel"].(map[string]any)["channel_id"].(string)
	resp, out = doReq(t, "DELETE", base+"/api/v1/channels/"+newChannelID, bobAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("channel admin delete: %d %v", resp.StatusCode, out)
	}
	if eventFrom(t, out).Type != "channel.deleted" {
		t.Fatalf("expected channel.deleted event")
	}

	// The last remaining channel cannot be deleted.
	resp, out = doReq(t, "DELETE", base+"/api/v1/channels/"+channelID, bobAccess, nil)
	if resp.StatusCode != http.StatusConflict || errCode(out) != "conflict" {
		t.Fatalf("delete last channel: %d %v", resp.StatusCode, out)
	}
}
