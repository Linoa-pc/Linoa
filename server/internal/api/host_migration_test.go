package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestFederationHostMigration(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	C := startFedServer(t)
	ctx := context.Background()

	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	carol, _, _ := registerUser(t, C.url, "carol")

	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Gaming", "localpart": "gaming", "join_policy": "open", "visibility": "public",
	})
	oldHandle := "gaming@" + A.name

	// Bob (via B) and Carol (via C) join the community hosted on A.
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape(oldHandle), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", C.url+"/api/v1/communities/resolve?handle="+url.QueryEscape(oldHandle), carol, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("carol resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", C.url+"/api/v1/communities/"+communityID+"/join", carol, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("carol join: %d %v", resp.StatusCode, out)
	}

	// Seed an event and an invite on the old host before migrating.
	resp, out = doReq(t, "POST", A.url+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "hello before migration"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send pre-migration message: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/invites", alice, map[string]any{})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite: %d %v", resp.StatusCode, out)
	}
	inviteCode := out["invite"].(map[string]any)["code"].(string)

	// Trigger the operator-driven migration from A to B.
	resp, out = doReq(t, "POST", A.url+"/api/v1/server/communities/"+communityID+"/migrate", alice, map[string]any{
		"new_host": B.name, "new_localpart": "gaming",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("migrate: %d %v", resp.StatusCode, out)
	}
	mig := out["migration"].(map[string]any)
	if mig["status"] != "imported" || mig["new_host"] != B.name || mig["new_handle"] != "gaming@"+B.name {
		t.Fatalf("unexpected migration result: %v", mig)
	}
	if mig["commit_event_id"] == "" {
		t.Fatalf("missing commit event id: %v", mig)
	}

	// New host B now serves the community with the same ID, migrated_from and history.
	bc, err := B.st.GetCommunity(ctx, communityID)
	if err != nil {
		t.Fatalf("B community missing: %v", err)
	}
	if bc.AuthorityHost != B.name || bc.Localpart != "gaming" || bc.MigratedFrom != A.name {
		t.Fatalf("unexpected B community row: %+v", bc)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("B get community: %d %v", resp.StatusCode, out)
	}
	view := out["community"].(map[string]any)
	if view["handle"] != "gaming@"+B.name || view["authority"].(map[string]any)["host"] != B.name || view["migrated_from"] != A.name {
		t.Fatalf("unexpected B view: %v", view)
	}
	if int(view["member_count"].(float64)) != 3 {
		t.Fatalf("member_count after migration = %v", view["member_count"])
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/channels/"+channelID+"/messages", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("B list messages: %d %v", resp.StatusCode, out)
	}
	if !eventsContainContent(out, "hello before migration") {
		t.Fatalf("pre-migration message missing from import: %v", out)
	}
	if _, err := B.st.GetInviteByCode(ctx, inviteCode); err != nil {
		t.Fatalf("invite not preserved across migration: %v", err)
	}

	// Old host A responds 301 moved to federation requests.
	status, body, err := A.svc.Federation().SignedRequest(ctx, http.MethodGet, A.url+"/federation/v1/communities/"+communityID, nil)
	if err != nil {
		t.Fatalf("old host request: %v", err)
	}
	if status != http.StatusMovedPermanently {
		t.Fatalf("old host community status = %d body=%s", status, body)
	}
	var moved struct {
		MovedTo struct {
			CommunityID string `json:"community_id"`
			Handle      string `json:"handle"`
			Host        string `json:"host"`
		} `json:"moved_to"`
	}
	if err := json.Unmarshal(body, &moved); err != nil || moved.MovedTo.Host != B.name || moved.MovedTo.Handle != "gaming@"+B.name || moved.MovedTo.CommunityID != communityID {
		t.Fatalf("unexpected moved response: %s (err=%v)", body, err)
	}
	status, body, err = A.svc.Federation().SignedRequest(ctx, http.MethodGet, A.url+"/federation/v1/communities/by-handle/gaming", nil)
	if err != nil || status != http.StatusMovedPermanently {
		t.Fatalf("old host by-handle status=%d err=%v body=%s", status, err, body)
	}

	// A federation client receiving 301 follows it to the new host.
	desc, err := A.svc.Federation().GetCommunity(ctx, A.name, communityID)
	if err != nil {
		t.Fatalf("federation redirect follow: %v", err)
	}
	if desc.Handle != "gaming@"+B.name || desc.Authority.Host != B.name {
		t.Fatalf("redirected descriptor: %+v", desc)
	}

	// Old host resolves the old handle for local clients to the new canonical handle.
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/resolve?handle="+url.QueryEscape(oldHandle), alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("old host resolve after migration: %d %v", resp.StatusCode, out)
	}
	rv := out["community"].(map[string]any)
	if rv["handle"] != "gaming@"+B.name || rv["authority"].(map[string]any)["host"] != B.name {
		t.Fatalf("old host resolve view after migration: %v", rv)
	}

	// Participant C follows community.authority_changed delivered by A.
	waitFor(t, 5*time.Second, "participant C authority switch", func() bool {
		cc, err := C.st.GetCommunity(ctx, communityID)
		return err == nil && cc.AuthorityHost == B.name && cc.Localpart == "gaming@"+B.name
	})

	// Members on the old host and on participant C can still post through federation to B.
	resp, out = doReq(t, "POST", A.url+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "from old host after migration"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("old host send after migration: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", C.url+"/api/v1/channels/"+channelID+"/messages", carol, map[string]any{"content": "from participant C after migration"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("participant C send after migration: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "B receives migrated messages", func() bool {
		resp, out := doReq(t, "GET", B.url+"/api/v1/channels/"+channelID+"/messages", bob, nil)
		if resp.StatusCode != http.StatusOK {
			return false
		}
		return eventsContainContent(out, "from old host after migration") && eventsContainContent(out, "from participant C after migration")
	})
}

func eventsContainContent(out map[string]any, content string) bool {
	rawEvents, ok := out["events"].([]any)
	if !ok {
		return false
	}
	for _, raw := range rawEvents {
		ev, ok := raw.(map[string]any)
		if !ok || ev["type"] != "message.created" {
			continue
		}
		payload, ok := ev["payload"].(map[string]any)
		if ok && payload["content"] == content {
			return true
		}
	}
	return false
}
