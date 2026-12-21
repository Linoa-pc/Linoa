package api

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestFederationRemoteAdmin(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	C := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	carol, _, _ := registerUser(t, C.url, "carol")
	carolHandle := "carol@" + C.name

	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Gaming", "localpart": "gaming", "join_policy": "open", "visibility": "public",
	})
	// Bob joins from B, Carol joins from C.
	for _, pair := range []struct {
		srv *fedServer
		tok string
	}{{B, bob}, {C, carol}} {
		resp, out := doReq(t, "GET", pair.srv.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("gaming@"+A.name), pair.tok, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("resolve on %s: %d %v", pair.srv.name, resp.StatusCode, out)
		}
		resp, out = doReq(t, "POST", pair.srv.url+"/api/v1/communities/"+communityID+"/join", pair.tok, map[string]any{})
		if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
			t.Fatalf("remote join on %s: %d %v", pair.srv.name, resp.StatusCode, out)
		}
	}

	waitFor(t, 5*time.Second, "host has bob as member", func() bool {
		for _, h := range []string{"bob@" + B.name, carolHandle} {
			if _, err := A.st.GetMember(context.Background(), communityID, h); err != nil {
				return false
			}
		}
		return true
	})

	// Owner Alice creates a Moderator role and grants it to Bob on the host.
	resp, out := doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/roles", alice, map[string]any{
		"name": "Moderator", "position": 5,
		"permissions": []string{"manage_community", "manage_channels", "manage_roles", "moderate_members"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create moderator role: %d %v", resp.StatusCode, out)
	}
	modRoleID := out["role"].(map[string]any)["role_id"].(string)
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape("bob@"+B.name), alice, map[string]any{
		"roles": []string{modRoleID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign moderator: %d %v", resp.StatusCode, out)
	}

	// Wait until B's replica knows about Bob's moderator role before remote admin calls.
	waitFor(t, 5*time.Second, "B sees moderator assignment", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/roles", bob, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		found := false
		for _, raw := range o["roles"].([]any) {
			if raw.(map[string]any)["role_id"] == modRoleID {
				found = true
			}
		}
		if !found {
			return false
		}
		r2, o2 := doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/members", bob, nil)
		if r2.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o2["members"].([]any) {
			m := raw.(map[string]any)
			if m["user"].(map[string]any)["handle"] == "bob@"+B.name {
				roles, _ := m["roles"].([]any)
				for _, rr := range roles {
					if rr == modRoleID {
						return true
					}
				}
			}
		}
		return false
	})

	// --- Bob remotely updates community settings ---
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/communities/"+communityID, bob, map[string]any{"name": "Gaming Hub"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote community update: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host community renamed", func() bool {
		r, o := doReq(t, "GET", A.url+"/api/v1/communities/"+communityID, alice, nil)
		return r.StatusCode == http.StatusOK && o["community"].(map[string]any)["name"] == "Gaming Hub"
	})

	// --- Bob remotely creates and updates a channel ---
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/channels", bob, map[string]any{
		"name": "announcements", "visibility": "public",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote channel create: %d %v", resp.StatusCode, out)
	}
	annChannelID := out["channel"].(map[string]any)["channel_id"].(string)
	waitFor(t, 5*time.Second, "host has remote channel", func() bool {
		_, err := A.st.GetChannel(context.Background(), annChannelID)
		return err == nil
	})
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/channels/"+annChannelID, bob, map[string]any{"name": "news", "topic": "Updates"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote channel update: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host channel updated", func() bool {
		ch, err := A.st.GetChannel(context.Background(), annChannelID)
		return err == nil && ch.Name == "news" && ch.Topic != nil && *ch.Topic == "Updates"
	})

	// --- Bob remotely creates, updates, assigns, and deletes a role below his rank ---
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/roles", bob, map[string]any{
		"name": "Helper", "position": 0, "permissions": []string{"send_messages"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote role create: %d %v", resp.StatusCode, out)
	}
	helperRoleID := out["role"].(map[string]any)["role_id"].(string)
	waitFor(t, 5*time.Second, "host has helper role", func() bool {
		r, err := A.st.GetRole(context.Background(), helperRoleID)
		return err == nil && r.Name == "Helper"
	})
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/communities/"+communityID+"/roles/"+helperRoleID, bob, map[string]any{
		"name": "Helpers", "color": "#336699",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote role update: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host role updated", func() bool {
		r, err := A.st.GetRole(context.Background(), helperRoleID)
		return err == nil && r.Name == "Helpers" && r.Color != nil && *r.Color == "#336699"
	})
	// Restricted channel referencing the helper role, then assign it to Carol remotely.
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/channels/"+annChannelID, bob, map[string]any{
		"visibility": "restricted", "allowed_roles": []string{modRoleID, helperRoleID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote restricted channel update: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape(carolHandle), bob, map[string]any{
		"roles": []string{helperRoleID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote role assignment: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host sees carol role", func() bool {
		m, err := A.st.GetMember(context.Background(), communityID, carolHandle)
		if err != nil {
			return false
		}
		for _, rid := range m.Roles {
			if rid == helperRoleID {
				return true
			}
		}
		return false
	})

	// --- Timeout Carol remotely ---
	until := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339Nano)
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape(carolHandle)+"/timeout", bob, map[string]any{
		"until": until, "reason": "spam",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote timeout: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host sees carol timeout", func() bool {
		m, err := A.st.GetMember(context.Background(), communityID, carolHandle)
		return err == nil && m.TimedOutUntil != nil && *m.TimedOutUntil != ""
	})

	// --- Hierarchy enforcement: Bob cannot create a role above his rank ---
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/roles", bob, map[string]any{
		"name": "Super", "position": 10, "permissions": []string{"send_messages"},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected forbidden for role at/above rank: %d %v", resp.StatusCode, out)
	}

	// --- Carol has no manage permissions and cannot submit admin events ---
	resp, out = doReq(t, "POST", C.url+"/api/v1/communities/"+communityID+"/channels", carol, map[string]any{"name": "nope"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected forbidden for carol channel create: %d %v", resp.StatusCode, out)
	}

	// --- Delete the helper role remotely; host cleans channel/member references ---
	resp, out = doReq(t, "DELETE", B.url+"/api/v1/communities/"+communityID+"/roles/"+helperRoleID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote role delete: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host cleans role references", func() bool {
		if _, err := A.st.GetRole(context.Background(), helperRoleID); err == nil {
			return false
		}
		ch, err := A.st.GetChannel(context.Background(), annChannelID)
		if err != nil {
			return false
		}
		for _, rid := range ch.AllowedRoles {
			if rid == helperRoleID {
				return false
			}
		}
		for _, o := range ch.Overrides {
			if o.RoleID == helperRoleID {
				return false
			}
		}
		m, err := A.st.GetMember(context.Background(), communityID, carolHandle)
		if err == nil {
			for _, rid := range m.Roles {
				if rid == helperRoleID {
					return false
				}
			}
		}
		return true
	})

	// --- Kick Carol remotely; host, C replica converge ---
	resp, out = doReq(t, "DELETE", B.url+"/api/v1/communities/"+communityID+"/members/"+url.PathEscape(carolHandle), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote kick: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host removes kicked carol", func() bool {
		_, err := A.st.GetMember(context.Background(), communityID, carolHandle)
		return err != nil
	})
	waitFor(t, 5*time.Second, "C replica removes kicked carol", func() bool {
		_, err := C.st.GetMember(context.Background(), communityID, carolHandle)
		return err != nil
	})

	// --- Ban and unban Carol remotely ---
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/bans", bob, map[string]any{
		"user": carolHandle, "reason": "raid",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote ban: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host records ban", func() bool {
		banned, err := A.st.IsBanned(context.Background(), communityID, carolHandle)
		return err == nil && banned
	})
	resp, out = doReq(t, "DELETE", B.url+"/api/v1/communities/"+communityID+"/bans/"+url.PathEscape(carolHandle), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote unban: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "host removes ban", func() bool {
		banned, err := A.st.IsBanned(context.Background(), communityID, carolHandle)
		return err == nil && !banned
	})

	// --- C replica sees the channel update made remotely via B ---
	waitFor(t, 5*time.Second, "C replica sees news channel", func() bool {
		ch, err := C.st.GetChannel(context.Background(), annChannelID)
		return err == nil && ch.Name == "news" && ch.Visibility == "restricted"
	})
	_ = channelID
}
