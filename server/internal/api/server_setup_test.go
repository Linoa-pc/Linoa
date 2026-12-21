package api

import (
	"io"
	"net/http"
	"testing"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
)

func TestFirstUserAdminAndSetupFlow(t *testing.T) {
	ts, _ := newTestAPIWithPub(t, "open")
	base := ts.URL

	// Fresh server descriptor advertises that setup is required.
	resp, out := doReq(t, "GET", base+"/.well-known/linoa", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fresh descriptor status %d", resp.StatusCode)
	}
	if out["setup_required"] != true {
		t.Fatalf("fresh descriptor should have setup_required=true: %v", out)
	}
	raw, err := http.Get(base + "/.well-known/linoa")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(raw.Body)
	raw.Body.Close()
	if err := descriptor.VerifyRaw(body); err != nil {
		t.Fatalf("descriptor signature invalid: %v", err)
	}

	// First account becomes server administrator.
	aliceAccess, _, _ := registerUser(t, base, "alice")
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["is_server_admin"] != true {
		t.Fatalf("first user should be server admin: %d %v", resp.StatusCode, out)
	}
	bobAccess, _, _ := registerUser(t, base, "bob")
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me", bobAccess, nil)
	if resp.StatusCode != http.StatusOK || out["is_server_admin"] != false {
		t.Fatalf("second user should not be server admin: %d %v", resp.StatusCode, out)
	}

	// Admin can read the setup state; non-admin cannot.
	resp, out = doReq(t, "GET", base+"/api/v1/server/setup", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin get setup: %d %v", resp.StatusCode, out)
	}
	if out["setup_required"] != true || out["display_name"] != "Server A" || out["registration_mode"] != "open" || out["directory_enabled"] != true {
		t.Fatalf("unexpected setup state: %v", out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/server/setup", bobAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin get setup status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/server/setup", bobAccess, map[string]any{"display_name": "Hijack"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin setup status %d", resp.StatusCode)
	}

	// Admin completes first-run setup.
	resp, out = doReq(t, "POST", base+"/api/v1/server/setup", aliceAccess, map[string]any{
		"display_name": "My Linoa", "description": "A private server",
		"registration_mode": "closed", "directory_enabled": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("complete setup: %d %v", resp.StatusCode, out)
	}
	if out["setup_required"] != false || out["display_name"] != "My Linoa" || out["description"] != "A private server" ||
		out["registration_mode"] != "closed" || out["directory_enabled"] != false {
		t.Fatalf("unexpected setup result: %v", out)
	}

	// Descriptor reflects the new settings (and is re-signed).
	resp, out = doReq(t, "GET", base+"/.well-known/linoa", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("descriptor after setup status %d", resp.StatusCode)
	}
	if out["display_name"] != "My Linoa" || out["description"] != "A private server" {
		t.Fatalf("descriptor display fields not updated: %v", out)
	}
	if reg, _ := out["registration"].(map[string]any); reg["mode"] != "closed" {
		t.Fatalf("descriptor registration not updated: %v", out["registration"])
	}
	if _, present := out["setup_required"]; present {
		t.Fatalf("setup_required should be false/omitted after setup: %v", out)
	}
	features, _ := out["protocol"].(map[string]any)["features"].([]any)
	for _, f := range features {
		if f == "discovery.directory" {
			t.Fatalf("directory feature should be disabled: %v", features)
		}
	}

	// Closed registration now blocks new accounts, and directory is disabled.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "charlie", "password": testPassword,
	})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "registration_disabled" {
		t.Fatalf("register after closed setup: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/discover/communities", "", nil)
	if resp.StatusCode != http.StatusNotFound || errCode(out) != "not_found" {
		t.Fatalf("disabled directory: %d %v", resp.StatusCode, out)
	}

	// Admin later updates settings via PATCH.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/server/settings", bobAccess, map[string]any{"registration_mode": "open"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin patch settings status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "PATCH", base+"/api/v1/server/settings", aliceAccess, map[string]any{
		"registration_mode": "open", "directory_enabled": true, "description": "updated",
	})
	if resp.StatusCode != http.StatusOK || out["registration_mode"] != "open" || out["directory_enabled"] != true || out["description"] != "updated" {
		t.Fatalf("patch settings: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "charlie", "password": testPassword,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register after reopening: %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/discover/communities", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled directory status %d: %v", resp.StatusCode, out)
	}

	// Validation errors on settings.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/server/settings", aliceAccess, map[string]any{"display_name": ""})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty display_name status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "PATCH", base+"/api/v1/server/settings", aliceAccess, map[string]any{"registration_mode": "bogus"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad registration_mode status %d", resp.StatusCode)
	}
}

func TestServerAdminUsersAndCommunities(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	aliceAccess, _, _ := registerUser(t, base, "alice")
	bobAccess, _, _ := registerUser(t, base, "bob")

	// Admin lists local users oldest-first and can search.
	resp, out := doReq(t, "GET", base+"/api/v1/server/users", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["total"] != float64(2) {
		t.Fatalf("admin list users: %d %v", resp.StatusCode, out)
	}
	users := out["users"].([]any)
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
	first := users[0].(map[string]any)
	if first["is_server_admin"] != true || first["handle"] == nil {
		t.Fatalf("first user should be server admin: %v", first)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/users?q=bob", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["users"].([]any)) != 1 || out["total"] != float64(2) {
		t.Fatalf("admin search users: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/server/users", bobAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin list users status %d", resp.StatusCode)
	}

	// Admin lists hosted communities with owner and member counts.
	communityID, _, _ := mustCreateCommunity(t, base, bobAccess, map[string]any{
		"name": "Bob Guild", "join_policy": "open", "visibility": "unlisted",
	})
	resp, out = doReq(t, "GET", base+"/api/v1/server/communities", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || out["total"] != float64(1) {
		t.Fatalf("admin list communities: %d %v", resp.StatusCode, out)
	}
	comms := out["communities"].([]any)
	if len(comms) != 1 {
		t.Fatalf("expected 1 community, got %d", len(comms))
	}
	c := comms[0].(map[string]any)
	if c["community_id"] != communityID || c["member_count"] != float64(1) {
		t.Fatalf("unexpected community view: %v", c)
	}
	if owner, _ := c["owner"].(string); owner == "" || c["visibility"] != "unlisted" {
		t.Fatalf("community owner/visibility missing: %v", c)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/communities?q=bob", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 1 {
		t.Fatalf("admin search communities: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/server/communities?q=nomatch", aliceAccess, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 0 {
		t.Fatalf("admin search no match: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/server/communities", bobAccess, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin list communities status %d", resp.StatusCode)
	}
}
