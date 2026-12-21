package api

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/auth"
)

func TestPasswordChangeRecoveryCodesAndRecover(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	const oldPassword = testPassword
	const newPassword = "new correct horse battery staple"
	const recoveredPassword = "recovered password 12345"

	resp, reg := doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{"handle": "alice", "password": oldPassword, "display_name": "Alice"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %v", resp.StatusCode, reg)
	}
	access1 := reg["access_token"].(string)
	refresh1 := reg["refresh_token"].(string)
	_ = refresh1

	// Second session, to verify other sessions are revoked on password change.
	resp, login2 := doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "alice", "password": oldPassword, "device_name": "Second"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second login: %d %v", resp.StatusCode, login2)
	}
	access2 := login2["access_token"].(string)

	// Wrong current password.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/password/change", access1, map[string]any{"current_password": "wrong password!", "new_password": newPassword})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong current password status %d", resp.StatusCode)
	}
	// Short new password.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/password/change", access1, map[string]any{"current_password": oldPassword, "new_password": "short"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("short new password status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/password/change", access1, map[string]any{"current_password": oldPassword, "new_password": newPassword})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("password change status %d", resp.StatusCode)
	}
	// Current session stays valid; other session revoked.
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", access1, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("current session after password change status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", access2, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("other session after password change status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "alice", "password": oldPassword})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password login status %d", resp.StatusCode)
	}
	resp, loginNew := doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "alice", "password": newPassword})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new password login: %d %v", resp.StatusCode, loginNew)
	}
	access3 := loginNew["access_token"].(string)

	// Rotate recovery codes.
	resp, out := doReq(t, "POST", base+"/api/v1/auth/recovery-codes", access3, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate recovery codes: %d %v", resp.StatusCode, out)
	}
	codes := out["recovery_codes"].([]any)
	if len(codes) != 10 {
		t.Fatalf("expected 10 recovery codes, got %d", len(codes))
	}
	code0 := codes[0].(string)
	// Rotate again: previous codes are invalidated.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/recovery-codes", access3, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second rotate: %d", resp.StatusCode)
	}
	codes = out["recovery_codes"].([]any)
	newCode0 := codes[0].(string)

	resp, _ = doReq(t, "POST", base+"/api/v1/auth/recover", "", map[string]any{
		"handle": "alice", "recovery_code": code0, "new_password": recoveredPassword,
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalidated recovery code status %d", resp.StatusCode)
	}
	// Recover with a valid code (lowercase/space-insensitive).
	messy := strings.ToLower(strings.ReplaceAll(newCode0, "-", " "))
	resp, out = doReq(t, "POST", base+"/api/v1/auth/recover", "", map[string]any{
		"handle": "alice@server-a.example", "recovery_code": messy, "new_password": recoveredPassword,
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("recover: %d %v", resp.StatusCode, out)
	}
	// All sessions revoked.
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", access3, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after recover status %d", resp.StatusCode)
	}
	// Old password fails, recovered password works.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "alice", "password": newPassword})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("previous password after recover status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "alice", "password": recoveredPassword})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recovered password login status %d", resp.StatusCode)
	}
	// Consumed code cannot be reused.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/recover", "", map[string]any{
		"handle": "alice", "recovery_code": newCode0, "new_password": "another password 123",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused recovery code status %d", resp.StatusCode)
	}
}

func TestTOTPMFAFlow(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	resp, reg := doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{"handle": "bob", "password": testPassword})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d", resp.StatusCode)
	}
	access := reg["access_token"].(string)

	// Setup.
	resp, out := doReq(t, "POST", base+"/api/v1/auth/mfa/totp/setup", access, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("totp setup: %d %v", resp.StatusCode, out)
	}
	secret := out["secret"].(string)
	if !strings.Contains(out["otpauth_uri"].(string), "secret="+secret) {
		t.Fatalf("otpauth uri missing secret: %v", out)
	}

	// Enabling with a wrong code fails.
	current, _ := auth.TOTPCode(secret, time.Now())
	wrong := "000000"
	if current == wrong {
		wrong = "111111"
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/totp/enable", access, map[string]any{"code": wrong})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("enable with wrong code status %d", resp.StatusCode)
	}
	// Enabling without setup fails for a fresh user (far future: skip).
	code, _ := auth.TOTPCode(secret, time.Now())
	resp, out = doReq(t, "POST", base+"/api/v1/auth/mfa/totp/enable", access, map[string]any{"code": code})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable MFA: %d %v", resp.StatusCode, out)
	}
	recovery := out["recovery_codes"].([]any)
	if len(recovery) != 10 {
		t.Fatalf("expected 10 recovery codes, got %d", len(recovery))
	}
	// Setup again while enabled conflicts.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/totp/setup", access, map[string]any{})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("setup while enabled status %d", resp.StatusCode)
	}

	// Login now returns an MFA challenge instead of tokens.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "bob", "password": testPassword, "device_name": "MFA Device"})
	if resp.StatusCode != http.StatusOK || out["mfa_required"] != true {
		t.Fatalf("login with MFA: %d %v", resp.StatusCode, out)
	}
	if _, hasToken := out["access_token"]; hasToken {
		t.Fatalf("login with MFA returned access token")
	}
	mfaToken := out["mfa_token"].(string)
	// Bad code rejected without consuming the challenge.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/verify", "", map[string]any{"mfa_token": mfaToken, "code": "abcdef"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad MFA code status %d", resp.StatusCode)
	}
	code, _ = auth.TOTPCode(secret, time.Now())
	resp, out = doReq(t, "POST", base+"/api/v1/auth/mfa/verify", "", map[string]any{"mfa_token": mfaToken, "code": code})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("MFA verify: %d %v", resp.StatusCode, out)
	}
	if out["access_token"] == nil || out["device"].(map[string]any)["name"] != "MFA Device" {
		t.Fatalf("MFA verify response: %v", out)
	}
	// Challenge token is single use.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/verify", "", map[string]any{"mfa_token": mfaToken, "code": code})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused MFA challenge status %d", resp.StatusCode)
	}

	// Recovery code can complete an MFA login.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "bob", "password": testPassword})
	if resp.StatusCode != http.StatusOK || out["mfa_required"] != true {
		t.Fatalf("second MFA login: %d %v", resp.StatusCode, out)
	}
	token2 := out["mfa_token"].(string)
	recCode := recovery[1].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/auth/mfa/verify", "", map[string]any{"mfa_token": token2, "code": recCode})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("MFA verify with recovery code: %d %v", resp.StatusCode, out)
	}
	// Reusing the same recovery code fails.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "bob", "password": testPassword})
	token3 := out["mfa_token"].(string)
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/verify", "", map[string]any{"mfa_token": token3, "code": recCode})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused recovery code status %d", resp.StatusCode)
	}

	// Disable MFA.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/totp/disable", access, map[string]any{"password": "wrong password!"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disable with wrong password status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/mfa/totp/disable", access, map[string]any{"password": testPassword})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("disable MFA status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "bob", "password": testPassword})
	if resp.StatusCode != http.StatusOK || out["mfa_required"] != nil || out["access_token"] == nil {
		t.Fatalf("login after disabling MFA: %d %v", resp.StatusCode, out)
	}
}

func TestAccountDeletion(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	carol, _, _ := registerUser(t, base, "carol")

	communityID, _, _ := mustCreateCommunity(t, base, alice, map[string]any{"name": "Home", "join_policy": "open"})
	for _, tok := range []string{bob, carol} {
		resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", tok, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("join status %d", resp.StatusCode)
		}
	}

	// Owner cannot delete account while owning a community.
	resp, out := doReq(t, "DELETE", base+"/api/v1/users/@me", alice, map[string]any{"password": testPassword})
	if resp.StatusCode != http.StatusConflict || errCode(out) != "owner_has_communities" {
		t.Fatalf("owner delete account: %d %v", resp.StatusCode, out)
	}
	// Wrong password rejected.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/users/@me", bob, map[string]any{"password": "wrong password!"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("delete with wrong password status %d", resp.StatusCode)
	}

	// Carol (non-owner) deletes her account.
	resp, out = doReq(t, "DELETE", base+"/api/v1/users/@me", carol, map[string]any{"password": testPassword})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("carol delete: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", carol, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted account token status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/"+url.PathEscape("carol@server-a.example"), alice, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted public profile status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/.well-known/webfinger?resource="+url.QueryEscape("acct:carol@server-a.example"), "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted webfinger status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"handle": "carol", "password": testPassword})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted login status %d", resp.StatusCode)
	}
	// Handle remains reserved.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{"handle": "carol", "password": testPassword})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("re-register deleted handle status %d", resp.StatusCode)
	}
	// Carol left the community.
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID+"/members", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["members"].([]any)) != 2 {
		t.Fatalf("members after deletion: %d %v", resp.StatusCode, out)
	}
}

func TestCommunitySettingsAndIcon(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	communityID, _, _ := mustCreateCommunity(t, base, alice, map[string]any{"name": "Settings", "join_policy": "open", "visibility": "public"})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join status %d", resp.StatusCode)
	}

	// Non-manager cannot update.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, bob, map[string]any{"name": "Hijacked"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-manager update status %d", resp.StatusCode)
	}
	// Validation.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"visibility": "bogus"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad visibility status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"join_policy": "bogus"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad join_policy status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty update status %d", resp.StatusCode)
	}

	// Owner updates settings.
	resp, out := doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{
		"name": "Updated", "description": "new description", "visibility": "unlisted", "join_policy": "invite",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update community: %d %v", resp.StatusCode, out)
	}
	comm := out["community"].(map[string]any)
	if comm["name"] != "Updated" || comm["description"] != "new description" || comm["visibility"] != "unlisted" || comm["join_policy"] != "invite" {
		t.Fatalf("updated community: %v", comm)
	}
	ev := eventFrom(t, out)
	if ev.Type != "community.updated" {
		t.Fatalf("event type %q", ev.Type)
	}
	// Unlisted communities disappear from the directory.
	resp, out = doReq(t, "GET", base+"/api/v1/discover/communities", "", nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 0 {
		t.Fatalf("directory after unlisted: %d %v", resp.StatusCode, out)
	}

	// Icon upload and retrieval.
	img := []byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4, 5}
	imgRef := uploadAttachment(t, base, alice, "icon.png", "image/png", img)
	imgID := imgRef["attachment_id"].(string)
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"icon_attachment_id": imgID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set icon: %d %v", resp.StatusCode, out)
	}
	icon := out["community"].(map[string]any)["icon"].(map[string]any)
	if icon["attachment_id"] != imgID || icon["content_type"] != "image/png" {
		t.Fatalf("community icon ref: %v", icon)
	}
	resp, data := rawReq(t, "GET", base+"/api/v1/communities/"+communityID+"/icon", bob, "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(data, img) || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("get icon: %d type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	// Non-image icon rejected.
	textRef := uploadAttachment(t, base, alice, "not-image.txt", "text/plain", []byte("nope"))
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"icon_attachment_id": textRef["attachment_id"]})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-image icon status %d", resp.StatusCode)
	}
	// Non-uploader (even if manager) cannot use another user's attachment as icon.
	bobImg := uploadAttachment(t, base, bob, "bob.png", "image/png", img)
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"icon_attachment_id": bobImg["attachment_id"]})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other's icon attachment status %d", resp.StatusCode)
	}
	// Clearing the icon.
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"icon_attachment_id": ""})
	if resp.StatusCode != http.StatusOK || out["community"].(map[string]any)["icon"] != nil {
		t.Fatalf("clear icon: %d %v", resp.StatusCode, out)
	}
	resp, _ = rawReq(t, "GET", base+"/api/v1/communities/"+communityID+"/icon", bob, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("icon after clear status %d", resp.StatusCode)
	}
}
