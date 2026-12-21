package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	testServerName = "server-a.example"
	testPassword   = "correct horse battery staple"
	testCreatedAt  = "2026-12-17T00:00:00.000Z"
)

func newTestAPI(t *testing.T, mode string) *httptest.Server {
	t.Helper()
	ts, _ := newTestAPIWithPub(t, mode)
	return ts
}

func newTestAPIWithPub(t *testing.T, mode string) (*httptest.Server, ed25519.PublicKey) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureServerSettings(context.Background(), "Server A", "", mode, true); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	kid := ulid.New("key")
	svc, err := core.New(st, testServerName, kid, priv, testCreatedAt, filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Config{ServerName: testServerName}, svc, logger)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return ts, pub
}

var testKeySeq atomic.Uint64

func doReq(t *testing.T, method, rawURL, token string, body any) (*http.Response, map[string]any) {
	t.Helper()
	return doReqKey(t, method, rawURL, token, body, "")
}

func doReqKey(t *testing.T, method, rawURL, token string, body any, key string) (*http.Response, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, rawURL, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		if key == "" {
			key = fmt.Sprintf("test-key-%020d", testKeySeq.Add(1))
		}
		req.Header.Set("Linoa-Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: non-JSON response (%d): %s", method, rawURL, resp.StatusCode, raw)
		}
	}
	return resp, out
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func registerUser(t *testing.T, base, handle string) (access, refresh, deviceID string) {
	t.Helper()
	resp, out := doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": handle, "password": testPassword, "display_name": strings.ToUpper(handle[:1]) + handle[1:],
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register %s: status=%d body=%v", handle, resp.StatusCode, out)
	}
	dev, _ := out["device"].(map[string]any)
	return out["access_token"].(string), out["refresh_token"].(string), dev["device_id"].(string)
}

func TestDescriptorAndHealth(t *testing.T) {
	ts := newTestAPI(t, "open")

	resp, err := http.Get(ts.URL + "/.well-known/linoa")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("descriptor status %d", resp.StatusCode)
	}
	if err := descriptor.VerifyRaw(raw); err != nil {
		t.Fatalf("descriptor signature invalid: %v", err)
	}

	resp, out := doReq(t, "GET", ts.URL+"/healthz", "", nil)
	if resp.StatusCode != http.StatusOK || out["status"] != "ok" {
		t.Fatalf("healthz: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "GET", ts.URL+"/nope", "", nil)
	if resp.StatusCode != http.StatusNotFound || errCode(out) != "not_found" {
		t.Fatalf("404: %d %v", resp.StatusCode, out)
	}
}

func TestRegistrationLoginAndProfileFlow(t *testing.T) {
	ts := newTestAPI(t, "open")

	access, _, deviceID := registerUser(t, ts.URL, "alice")
	if !strings.HasPrefix(deviceID, "dev_") {
		t.Fatalf("bad device id: %q", deviceID)
	}

	// duplicate handle
	resp, out := doReq(t, "POST", ts.URL+"/api/v1/auth/register", "", map[string]any{
		"handle": "alice", "password": testPassword,
	})
	if resp.StatusCode != http.StatusConflict || errCode(out) != "conflict" {
		t.Fatalf("duplicate register: %d %v", resp.StatusCode, out)
	}
	// short password
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/auth/register", "", map[string]any{
		"handle": "bobby", "password": "short",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("short password status %d", resp.StatusCode)
	}

	// WebFinger
	resp, out = doReq(t, "GET", ts.URL+"/.well-known/webfinger?resource="+url.QueryEscape("acct:alice@server-a.example"), "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("webfinger status %d: %v", resp.StatusCode, out)
	}
	links, _ := out["links"].([]any)
	if len(links) != 1 {
		t.Fatalf("webfinger links: %v", out)
	}
	link := links[0].(map[string]any)
	if link["rel"] != "urn:linoa:rel:actor" || link["href"] != "https://server-a.example/federation/v1/users/alice" {
		t.Fatalf("webfinger link: %v", link)
	}
	resp, _ = doReq(t, "GET", ts.URL+"/.well-known/webfinger?resource="+url.QueryEscape("acct:nobody@server-a.example"), "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("webfinger unknown status %d", resp.StatusCode)
	}

	// /users/@me requires auth
	resp, _ = doReq(t, "GET", ts.URL+"/api/v1/users/@me", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated me status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", ts.URL+"/api/v1/users/@me", access, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me status %d: %v", resp.StatusCode, out)
	}
	if out["handle"] != "alice@server-a.example" || out["dm_policy"] != "open" || out["email"] != nil {
		t.Fatalf("me body: %v", out)
	}

	// PATCH profile
	resp, out = doReq(t, "PATCH", ts.URL+"/api/v1/users/@me", access, map[string]any{
		"display_name": "Alice2", "bio": "hello", "dm_policy": "requests",
	})
	if resp.StatusCode != http.StatusOK || out["display_name"] != "Alice2" || out["dm_policy"] != "requests" {
		t.Fatalf("patch me: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "PATCH", ts.URL+"/api/v1/users/@me", access, map[string]any{"dm_policy": "bogus"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid dm_policy status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "PATCH", ts.URL+"/api/v1/users/@me", access, map[string]any{"avatar_attachment_id": "att_x"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("avatar placeholder status %d", resp.StatusCode)
	}

	// public profile
	resp, out = doReq(t, "GET", ts.URL+"/api/v1/users/"+url.PathEscape("alice@server-a.example"), access, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get user status %d: %v", resp.StatusCode, out)
	}
	if out["display_name"] != "Alice2" || out["home_server"] != testServerName {
		t.Fatalf("public profile: %v", out)
	}
	if _, exists := out["dm_policy"]; exists {
		t.Fatalf("dm_policy leaked in public profile: %v", out)
	}

	// login
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"handle": "alice", "password": "wrong password!!",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"handle": "alice@server-a.example", "password": testPassword, "device_name": "Laptop",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status %d: %v", resp.StatusCode, out)
	}
	dev := out["device"].(map[string]any)
	if dev["name"] != "Laptop" || dev["device_id"] == deviceID {
		t.Fatalf("login device: %v", dev)
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	ts := newTestAPI(t, "open")
	access1, refresh1, _ := registerUser(t, ts.URL, "bob")

	resp, out := doReq(t, "POST", ts.URL+"/api/v1/auth/refresh", "", map[string]any{"refresh_token": refresh1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status %d: %v", resp.StatusCode, out)
	}
	access2 := out["access_token"].(string)
	refresh2 := out["refresh_token"].(string)
	if access2 == access1 || refresh2 == refresh1 {
		t.Fatal("refresh did not rotate tokens")
	}

	// Reusing the rotated token must fail and revoke the session family.
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/auth/refresh", "", map[string]any{"refresh_token": refresh1})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused refresh status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", ts.URL+"/api/v1/users/@me", access2, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("access token after reuse detection status %d (session should be revoked)", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/auth/refresh", "", map[string]any{"refresh_token": refresh2})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refresh after revocation status %d", resp.StatusCode)
	}
}

func TestDevicesAndLogout(t *testing.T) {
	ts := newTestAPI(t, "open")
	access1, _, device1 := registerUser(t, ts.URL, "carol")

	resp, out := doReq(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"handle": "carol", "password": testPassword, "device_name": "Phone",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second login status %d: %v", resp.StatusCode, out)
	}
	access2 := out["access_token"].(string)
	device2 := out["device"].(map[string]any)["device_id"].(string)

	// Reusing an existing device via device_id
	resp, out = doReq(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"handle": "carol", "password": testPassword, "device_id": device2,
	})
	if resp.StatusCode != http.StatusOK || out["device"].(map[string]any)["device_id"] != device2 {
		t.Fatalf("device reuse login: %d %v", resp.StatusCode, out)
	}
	access3 := out["access_token"].(string)
	_ = access3

	resp, out = doReq(t, "GET", ts.URL+"/api/v1/devices", access1, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list devices status %d: %v", resp.StatusCode, out)
	}
	devs, _ := out["devices"].([]any)
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices, got %v", out)
	}
	foundCurrent := false
	for _, raw := range devs {
		d := raw.(map[string]any)
		dev := d["device"].(map[string]any)
		if dev["device_id"] == device1 && d["current"] == true {
			foundCurrent = true
		}
	}
	if !foundCurrent {
		t.Fatalf("current device not marked: %v", out)
	}

	// Device revocation invalidates that device's sessions.
	resp, _ = doReq(t, "DELETE", ts.URL+"/api/v1/devices/"+device2, access1, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke device status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", ts.URL+"/api/v1/users/@me", access2, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("access after device revoke status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"handle": "carol", "password": testPassword, "device_id": device2,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("login with revoked device status %d", resp.StatusCode)
	}
	// Revoking another user's device is a 404.
	resp, _ = doReq(t, "DELETE", ts.URL+"/api/v1/devices/dev_missing", access1, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoke missing device status %d", resp.StatusCode)
	}

	// Logout revokes the session.
	resp, _ = doReq(t, "POST", ts.URL+"/api/v1/auth/logout", access1, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", ts.URL+"/api/v1/users/@me", access1, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("access after logout status %d", resp.StatusCode)
	}
}

func TestRegistrationClosed(t *testing.T) {
	ts := newTestAPI(t, "closed")
	// The first account bootstraps the server even when registration is closed
	// and becomes the server administrator.
	resp, out := doReq(t, "POST", ts.URL+"/api/v1/auth/register", "", map[string]any{
		"handle": "dave", "password": testPassword,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first account bootstrap should succeed: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", ts.URL+"/api/v1/auth/register", "", map[string]any{
		"handle": "erin", "password": testPassword,
	})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "registration_disabled" {
		t.Fatalf("closed registration after bootstrap: %d %v", resp.StatusCode, out)
	}
}
