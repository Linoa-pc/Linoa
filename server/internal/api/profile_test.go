package api

import (
	"bytes"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func memberProfile(t *testing.T, base, token, communityID, handle string) (string, any, bool) {
	t.Helper()
	resp, out := doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list members: %d %v", resp.StatusCode, out)
	}
	for _, raw := range out["members"].([]any) {
		m := raw.(map[string]any)
		u := m["user"].(map[string]any)
		if u["handle"] != handle {
			continue
		}
		profile := u["profile"].(map[string]any)
		name, _ := profile["display_name"].(string)
		return name, profile["avatar"], true
	}
	return "", nil, false
}

func TestProfileUpdateAndFederation(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)

	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	aliceHandle := "alice@" + A.name
	bobHandle := "bob@" + B.name

	communityID, _, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Profiles", "localpart": "profiles", "join_policy": "open", "visibility": "public",
	})
	// Bob joins the A-hosted community from B.
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!"+"profiles@"+A.name), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve community: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}

	// Local profile bio change on A is visible to Bob through B's profile proxy.
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/users/@me", alice, map[string]any{"bio": "Hello from A"})
	if resp.StatusCode != http.StatusOK || out["bio"] != "Hello from A" {
		t.Fatalf("alice bio update: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/users/"+url.PathEscape(aliceHandle), bob, nil)
	if resp.StatusCode != http.StatusOK || out["bio"] != "Hello from A" || out["home_server"] != A.name {
		t.Fatalf("bob fetches alice remote profile: %d %v", resp.StatusCode, out)
	}

	// Display-name change on the host propagates to the remote member's server.
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/users/@me", alice, map[string]any{"display_name": "Alice Renamed"})
	if resp.StatusCode != http.StatusOK || out["display_name"] != "Alice Renamed" {
		t.Fatalf("alice display name update: %d %v", resp.StatusCode, out)
	}
	name, _, ok := memberProfile(t, A.url, alice, communityID, aliceHandle)
	if !ok || name != "Alice Renamed" {
		t.Fatalf("host member profile not updated: ok=%v name=%q", ok, name)
	}
	waitFor(t, 5*time.Second, "B sees alice's new display name", func() bool {
		n, _, found := memberProfile(t, B.url, bob, communityID, aliceHandle)
		return found && n == "Alice Renamed"
	})

	// Remote profile update on B propagates to the host and back as an event.
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/users/@me", bob, map[string]any{
		"display_name": "Bobby",
		"bio":          "Remote bio",
	})
	if resp.StatusCode != http.StatusOK || out["display_name"] != "Bobby" {
		t.Fatalf("bob profile update: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "A sees bob's new display name", func() bool {
		n, _, found := memberProfile(t, A.url, alice, communityID, bobHandle)
		return found && n == "Bobby"
	})
	waitFor(t, 5*time.Second, "B sees bob's own member profile updated", func() bool {
		n, _, found := memberProfile(t, B.url, bob, communityID, bobHandle)
		return found && n == "Bobby"
	})
	resp, out = doReq(t, "GET", A.url+"/api/v1/users/"+url.PathEscape(bobHandle), alice, nil)
	if resp.StatusCode != http.StatusOK || out["bio"] != "Remote bio" || out["display_name"] != "Bobby" {
		t.Fatalf("A fetches bob remote profile: %d %v", resp.StatusCode, out)
	}

	// Avatar upload and proxy on the remote host.
	avatarBytes := []byte("\x89PNG\r\n\x1a\nfake-avatar-data-for-profile-test")
	att := uploadAttachment(t, B.url, bob, "bob.png", "image/png", avatarBytes)
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/users/@me", bob, map[string]any{"avatar_attachment_id": att["attachment_id"]})
	if resp.StatusCode != http.StatusOK || out["avatar"] == nil {
		t.Fatalf("bob avatar update: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "A sees bob's avatar on member", func() bool {
		_, av, found := memberProfile(t, A.url, alice, communityID, bobHandle)
		return found && av != nil
	})
	avResp, avData := rawReq(t, "GET", A.url+"/api/v1/users/"+url.PathEscape(bobHandle)+"/avatar", alice, "", nil)
	if avResp.StatusCode != http.StatusOK || !bytes.Equal(avData, avatarBytes) || avResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("remote avatar proxy: status=%d ct=%q len=%d", avResp.StatusCode, avResp.Header.Get("Content-Type"), len(avData))
	}
	if avResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("remote avatar missing nosniff header")
	}
}
