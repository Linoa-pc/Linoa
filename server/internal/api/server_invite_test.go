package api

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func registerRaw(t *testing.T, base, handle, inviteCode string) (*http.Response, map[string]any) {
	t.Helper()
	body := map[string]any{
		"handle": handle, "password": testPassword, "display_name": strings.ToUpper(handle[:1]) + handle[1:],
	}
	if inviteCode != "" {
		body["invite_code"] = inviteCode
	}
	return doReq(t, "POST", base+"/api/v1/auth/register", "", body)
}

func TestServerRegistrationInvites(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")

	// Switch the server to invite-only registration.
	resp, out := doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{"registration_mode": "invite"})
	if resp.StatusCode != http.StatusOK || out["registration_mode"] != "invite" {
		t.Fatalf("set registration_mode invite: %d %v", resp.StatusCode, out)
	}

	// Registration without an invite code is rejected.
	resp, out = registerRaw(t, base, "bob", "")
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_required" {
		t.Fatalf("register without invite: %d %v", resp.StatusCode, out)
	}

	// Invalid invite expiry is rejected at creation time.
	resp, out = doReq(t, "POST", base+"/api/v1/server/invites", alice, map[string]any{
		"expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create invite with past expiry: %d %v", resp.StatusCode, out)
	}

	// Admin creates a single-use server invite.
	resp, out = doReq(t, "POST", base+"/api/v1/server/invites", alice, map[string]any{"max_uses": 1, "note": "for bob"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server invite: %d %v", resp.StatusCode, out)
	}
	inv := out["invite"].(map[string]any)
	code := inv["code"].(string)
	if !strings.HasPrefix(inv["invite_id"].(string), "sinv_") || len(code) < 20 ||
		inv["note"] != "for bob" || inv["revoked"] != false || inv["uses"].(float64) != 0 ||
		!strings.Contains(inv["url"].(string), "/?invite="+code) {
		t.Fatalf("unexpected server invite shape: %v", inv)
	}
	if !strings.HasPrefix(inv["url"].(string), "https://"+testServerName+"/?invite="+code) {
		t.Fatalf("unexpected server invite URL: %q", inv["url"])
	}

	// Register with the invite code; it is consumed.
	resp, out = registerRaw(t, base, "bob", code)
	if resp.StatusCode != http.StatusCreated || out["access_token"] == nil {
		t.Fatalf("register with invite: %d %v", resp.StatusCode, out)
	}
	bob := out["access_token"].(string)

	// The same single-use code cannot be reused.
	resp, out = registerRaw(t, base, "carol", code)
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_invalid" {
		t.Fatalf("reuse single-use invite: %d %v", resp.StatusCode, out)
	}

	// Unlimited invite works for multiple registrations.
	resp, out = doReq(t, "POST", base+"/api/v1/server/invites", alice, map[string]any{})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create unlimited invite: %d %v", resp.StatusCode, out)
	}
	code2 := out["invite"].(map[string]any)["code"].(string)
	for _, name := range []string{"carol", "dave"} {
		resp, out = registerRaw(t, base, name, code2)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("register %s with unlimited invite: %d %v", name, resp.StatusCode, out)
		}
	}

	// Revoked invites stop working and remain listed as revoked.
	resp, out = doReq(t, "POST", base+"/api/v1/server/invites", alice, map[string]any{"note": "revoke me"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create revocable invite: %d %v", resp.StatusCode, out)
	}
	revInv := out["invite"].(map[string]any)
	revCode := revInv["code"].(string)
	resp, out = doReq(t, "DELETE", base+"/api/v1/server/invites/"+revInv["invite_id"].(string), alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke server invite: %d %v", resp.StatusCode, out)
	}
	resp, out = registerRaw(t, base, "erin", revCode)
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_invalid" {
		t.Fatalf("register with revoked invite: %d %v", resp.StatusCode, out)
	}

	// Listing shows all invites with use counts and revoked state.
	resp, out = doReq(t, "GET", base+"/api/v1/server/invites", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list server invites: %d %v", resp.StatusCode, out)
	}
	list := out["invites"].([]any)
	if len(list) != 3 {
		t.Fatalf("expected 3 server invites, got %d: %v", len(list), list)
	}
	seenRevoked, seenUsed := false, false
	for _, raw := range list {
		item := raw.(map[string]any)
		if item["invite_id"] == revInv["invite_id"] && item["revoked"] == true {
			seenRevoked = true
		}
		if item["code"] == code && item["uses"].(float64) == 1 && item["max_uses"].(float64) == 1 {
			seenUsed = true
		}
	}
	if !seenRevoked || !seenUsed {
		t.Fatalf("server invite list missing expected state: %v", list)
	}

	// Non-admins cannot manage server invites.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/server/invites", nil},
		{"POST", "/api/v1/server/invites", map[string]any{}},
		{"DELETE", "/api/v1/server/invites/" + revInv["invite_id"].(string), nil},
	} {
		resp, out = doReq(t, tc.method, base+tc.path, bob, tc.body)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("non-admin %s %s: %d %v", tc.method, tc.path, resp.StatusCode, out)
		}
	}

	// Closed registration rejects new users even with a valid invite.
	resp, out = doReq(t, "POST", base+"/api/v1/server/invites", alice, map[string]any{})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite before closing: %d %v", resp.StatusCode, out)
	}
	code3 := out["invite"].(map[string]any)["code"].(string)
	resp, out = doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{"registration_mode": "closed"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set registration_mode closed: %d %v", resp.StatusCode, out)
	}
	resp, out = registerRaw(t, base, "frank", code3)
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "registration_disabled" {
		t.Fatalf("register while closed: %d %v", resp.StatusCode, out)
	}

	// Switching back to invite restores redemption.
	resp, out = doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{"registration_mode": "invite"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reopen invite registration: %d %v", resp.StatusCode, out)
	}
	resp, out = registerRaw(t, base, "frank", code3)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register after reopening invite mode: %d %v", resp.StatusCode, out)
	}
}
