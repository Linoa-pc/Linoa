package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestFederationInvites(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	carol, _, _ := registerUser(t, B.url, "carol")
	bobHandle := "bob@" + B.name
	carolHandle := "carol@" + B.name

	communityID, _, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Secret Club", "localpart": "secret", "join_policy": "invite", "visibility": "unlisted",
	})
	communityHandle := "secret@" + A.name

	// Alice creates a single-use invite on the host.
	resp, out := doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/invites", alice, map[string]any{"max_uses": 1})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite: %d %v", resp.StatusCode, out)
	}
	inv := out["invite"].(map[string]any)
	code := inv["code"].(string)
	inviteURL := inv["url"].(string)
	if !strings.HasPrefix(inviteURL, "http://"+A.name+"/invite/"+code) {
		t.Fatalf("unexpected local invite URL: %q", inviteURL)
	}
	if inv["revoked"] != false {
		t.Fatalf("new invite should not be revoked: %v", inv)
	}

	// Bob resolves the cross-server invite through his home server B.
	resp, out = doReq(t, "POST", B.url+"/api/v1/invites/resolve", bob, map[string]any{"host": A.name, "code": code})
	if resp.StatusCode != http.StatusOK || out["invite_valid"] != true {
		t.Fatalf("remote resolve invite: %d %v", resp.StatusCode, out)
	}
	preview := out["community"].(map[string]any)
	if preview["community_id"] != communityID || preview["handle"] != communityHandle {
		t.Fatalf("invite preview mismatch: %v", preview)
	}
	// B cached a replica so the join-by-id flow works.
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cached invite community view on B: %d %v", resp.StatusCode, out)
	}

	// Bob joins with the invite code from B; the host consumes the invite.
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{"invite_code": code})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("remote join with invite: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host has bob as member", func() bool {
		_, err := A.st.GetMember(t.Context(), communityID, bobHandle)
		return err == nil
	})
	hostInv, err := A.st.GetInviteByCode(t.Context(), code)
	if err != nil || hostInv.Uses != 1 {
		t.Fatalf("invite uses = %+v err=%v", hostInv, err)
	}

	// Carol cannot resolve the exhausted invite, and joining with it fails.
	resp, out = doReq(t, "POST", B.url+"/api/v1/invites/resolve", carol, map[string]any{"host": A.name, "code": code})
	if resp.StatusCode != http.StatusNotFound || errCode(out) != "invite_invalid" {
		t.Fatalf("resolve exhausted invite: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", carol, map[string]any{"invite_code": code})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_invalid" {
		t.Fatalf("join exhausted invite via B: %d %v", resp.StatusCode, out)
	}

	// A remote moderator can manage invites through their home server.
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/roles", alice, map[string]any{
		"name": "Inviter", "permissions": []string{"create_invites", "manage_community"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create inviter role: %d %v", resp.StatusCode, out)
	}
	roleID := out["role"].(map[string]any)["role_id"].(string)
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape(bobHandle), alice, map[string]any{
		"roles": []string{roleID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign inviter role: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/invites", bob, map[string]any{"max_uses": 3})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote create invite: %d %v", resp.StatusCode, out)
	}
	bobInv := out["invite"].(map[string]any)
	if bobInv["creator_handle"] != bobHandle || bobInv["max_uses"].(float64) != 3 || !strings.Contains(bobInv["url"].(string), "/invite/") {
		t.Fatalf("remote invite shape: %v", bobInv)
	}
	bobCode := bobInv["code"].(string)
	bobInviteID := bobInv["invite_id"].(string)

	// Carol resolves Bob's invite (valid and not yet used) through B.
	resp, out = doReq(t, "POST", B.url+"/api/v1/invites/resolve", carol, map[string]any{"host": A.name, "code": bobCode})
	if resp.StatusCode != http.StatusOK || out["invite_valid"] != true {
		t.Fatalf("resolve remote-created invite: %d %v", resp.StatusCode, out)
	}

	// Remote list and revoke.
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/invites", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["invites"].([]any)) != 2 {
		t.Fatalf("remote list invites: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "DELETE", B.url+"/api/v1/communities/"+communityID+"/invites/"+bobInviteID, bob, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remote revoke invite: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/invites/resolve", carol, map[string]any{"host": A.name, "code": bobCode})
	if resp.StatusCode != http.StatusNotFound || errCode(out) != "invite_invalid" {
		t.Fatalf("resolve revoked invite: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/invites", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list after revoke: %d %v", resp.StatusCode, out)
	}
	revokedFound := false
	for _, raw := range out["invites"].([]any) {
		item := raw.(map[string]any)
		if item["invite_id"] == bobInviteID && item["revoked"] == true {
			revokedFound = true
		}
	}
	if !revokedFound {
		t.Fatalf("revoked invite not marked in list: %v", out)
	}

	// Carol is not a member and cannot manage invites remotely.
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/invites", carol, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member remote invite create should be forbidden: %d %v", resp.StatusCode, out)
	}
	_ = carolHandle
}
