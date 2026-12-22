package api

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func oauthCodeFromRedirect(t *testing.T, out map[string]any) string {
	t.Helper()
	raw, _ := out["redirect_url"].(string)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse redirect_url %q: %v", raw, err)
	}
	code := u.Query().Get("code")
	if code == "" {
		t.Fatalf("missing code in redirect_url %q", raw)
	}
	return code
}

func authorizeOAuthCode(t *testing.T, base, userToken, clientID, redirectURI, scope, verifier, state string) string {
	t.Helper()
	challenge := pkceChallenge(verifier)
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scope)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	resp, out := doReq(t, "GET", base+"/api/v1/oauth/authorize?"+q.Encode(), userToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorize info: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/authorize", userToken, map[string]any{
		"response_type": "code", "client_id": clientID, "redirect_uri": redirectURI,
		"scope": scope, "state": state, "code_challenge": challenge,
		"code_challenge_method": "S256", "decision": "approve",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authorize approve: %d %v", resp.StatusCode, out)
	}
	return oauthCodeFromRedirect(t, out)
}

func TestOAuthThirdPartyAppConnection(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	// App registration validation.
	resp, _ := doReq(t, "POST", base+"/api/v1/oauth/apps", alice, map[string]any{
		"name": "Bad App", "redirect_uris": []string{"http://example.com/cb"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("insecure redirect URI status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/oauth/apps", alice, map[string]any{
		"name": "Bad App", "redirect_uris": []string{"https://example.com/cb"}, "scopes": []string{"admin"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid scope status=%d", resp.StatusCode)
	}

	// Public client (PKCE, no secret).
	resp, out := doReq(t, "POST", base+"/api/v1/oauth/apps", alice, map[string]any{
		"name": "Profile Viewer", "description": "Reads your profile",
		"redirect_uris": []string{"https://client.example/callback"},
		"scopes":        []string{"profile"},
		"client_type":   "public",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create public app: %d %v", resp.StatusCode, out)
	}
	app := out["app"].(map[string]any)
	clientID := app["client_id"].(string)
	if out["client_secret"] != nil || app["client_type"] != "public" {
		t.Fatalf("unexpected public app: %v", out)
	}

	// Confidential client gets a one-time secret.
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/apps", alice, map[string]any{
		"name": "Full Client", "redirect_uris": []string{"https://client.example/full"},
		"scopes":      []string{"profile", "read", "write", "gateway", "e2ee"},
		"client_type": "confidential",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create confidential app: %d %v", resp.StatusCode, out)
	}
	fullApp := out["app"].(map[string]any)
	fullClientID := fullApp["client_id"].(string)
	fullSecret := out["client_secret"].(string)
	if fullApp["client_type"] != "confidential" || !strings.HasPrefix(fullSecret, "csec_") {
		t.Fatalf("unexpected confidential app: %v", out)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/oauth/apps", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["apps"].([]any)) != 2 {
		t.Fatalf("list apps: %d %v", resp.StatusCode, out)
	}

	// Authorize info + denial redirect.
	verifier := strings.Repeat("v", 16) + "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcd"
	challenge := pkceChallenge(verifier)
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", "https://client.example/callback")
	q.Set("scope", "profile")
	q.Set("state", "s1")
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	resp, out = doReq(t, "GET", base+"/api/v1/oauth/authorize?"+q.Encode(), alice, nil)
	if resp.StatusCode != http.StatusOK || out["app"].(map[string]any)["name"] != "Profile Viewer" {
		t.Fatalf("authorize info: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/authorize", alice, map[string]any{
		"response_type": "code", "client_id": clientID, "redirect_uri": "https://client.example/callback",
		"scope": "profile", "state": "s1", "code_challenge": challenge,
		"code_challenge_method": "S256", "decision": "deny",
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(out["redirect_url"].(string), "error=access_denied") {
		t.Fatalf("deny: %d %v", resp.StatusCode, out)
	}

	// Wrong redirect URI is rejected before consent.
	badQ := url.Values{}
	badQ.Set("response_type", "code")
	badQ.Set("client_id", clientID)
	badQ.Set("redirect_uri", "https://evil.example/callback")
	badQ.Set("scope", "profile")
	badQ.Set("code_challenge", challenge)
	badQ.Set("code_challenge_method", "S256")
	resp, _ = doReq(t, "GET", base+"/api/v1/oauth/authorize?"+badQ.Encode(), alice, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mismatched redirect URI status=%d", resp.StatusCode)
	}

	// Approve and exchange code (single use, PKCE checked).
	code := authorizeOAuthCode(t, base, alice, clientID, "https://client.example/callback", "profile", verifier, "s2")
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/token", "", map[string]any{
		"grant_type": "authorization_code", "code": code,
		"redirect_uri": "https://client.example/callback", "client_id": clientID,
		"code_verifier": verifier,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token exchange: %d %v", resp.StatusCode, out)
	}
	profileToken := out["access_token"].(string)
	profileRefresh := out["refresh_token"].(string)
	if out["token_type"] != "Bearer" || out["scope"] != "profile" {
		t.Fatalf("unexpected token response: %v", out)
	}
	// Code cannot be replayed.
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/token", "", map[string]any{
		"grant_type": "authorization_code", "code": code,
		"redirect_uri": "https://client.example/callback", "client_id": clientID,
		"code_verifier": verifier,
	})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Fatalf("code replay: %d %v", resp.StatusCode, out)
	}

	// Scope enforcement: profile allows /users/@me but not reading communities or account security routes.
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me", profileToken, nil)
	if resp.StatusCode != http.StatusOK || out["handle"] != "alice@server-a.example" {
		t.Fatalf("profile token me: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities", profileToken, nil)
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "insufficient_scope" {
		t.Fatalf("profile token communities: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/oauth/apps", profileToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("oauth token app management status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/password/change", profileToken, map[string]any{"current_password": "x", "new_password": "abcdef"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("oauth token password change status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/users/@me", profileToken, map[string]any{"password": "x"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("oauth token delete account status=%d", resp.StatusCode)
	}

	// Refresh token rotation and reuse detection.
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/token", "", map[string]any{
		"grant_type": "refresh_token", "refresh_token": profileRefresh, "client_id": clientID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh: %d %v", resp.StatusCode, out)
	}
	rotatedAccess := out["access_token"].(string)
	if rotatedAccess == profileToken {
		t.Fatalf("refresh did not rotate access token")
	}
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/token", "", map[string]any{
		"grant_type": "refresh_token", "refresh_token": profileRefresh, "client_id": clientID,
	})
	if resp.StatusCode != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Fatalf("refresh replay: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", rotatedAccess, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token family should be revoked after refresh replay, status=%d", resp.StatusCode)
	}

	// Confidential client requires its secret and reads/writes with full scopes.
	verifier2 := strings.Repeat("z", 16) + "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcd"
	code2 := authorizeOAuthCode(t, base, alice, fullClientID, "https://client.example/full", "profile read write gateway e2ee", verifier2, "s3")
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/token", "", map[string]any{
		"grant_type": "authorization_code", "code": code2,
		"redirect_uri": "https://client.example/full", "client_id": fullClientID,
		"client_secret": "wrong", "code_verifier": verifier2,
	})
	if resp.StatusCode != http.StatusUnauthorized || out["error"] != "invalid_client" {
		t.Fatalf("wrong client secret: %d %v", resp.StatusCode, out)
	}
	code3 := authorizeOAuthCode(t, base, alice, fullClientID, "https://client.example/full", "profile read write gateway e2ee", verifier2, "s4")
	resp, out = doReq(t, "POST", base+"/api/v1/oauth/token", "", map[string]any{
		"grant_type": "authorization_code", "code": code3,
		"redirect_uri": "https://client.example/full", "client_id": fullClientID,
		"client_secret": fullSecret, "code_verifier": verifier2,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confidential token exchange: %d %v", resp.StatusCode, out)
	}
	fullToken := out["access_token"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/communities", fullToken, map[string]any{
		"name": "OAuth Community", "localpart": "oauth-community", "join_policy": "open", "visibility": "unlisted",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("oauth write create community: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities", fullToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("oauth read communities: %d %v", resp.StatusCode, out)
	}

	// Connected apps list + revoke.
	resp, out = doReq(t, "GET", base+"/api/v1/oauth/connected", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["connections"].([]any)) < 1 {
		t.Fatalf("connected list: %d %v", resp.StatusCode, out)
	}
	tokenID := out["connections"].([]any)[0].(map[string]any)["token_id"].(string)
	resp, _ = doReq(t, "DELETE", base+"/api/v1/oauth/connected/"+tokenID, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke connection status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/@me", fullToken, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked connection token status=%d", resp.StatusCode)
	}
	// Bob cannot delete Alice's app.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/oauth/apps/"+fullApp["app_id"].(string), bob, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("other user's app delete status=%d", resp.StatusCode)
	}
	// Owner deletes app.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/oauth/apps/"+fullApp["app_id"].(string), alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete app status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/oauth/apps", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["apps"].([]any)) != 1 {
		t.Fatalf("apps after delete: %d %v", resp.StatusCode, out)
	}
}
