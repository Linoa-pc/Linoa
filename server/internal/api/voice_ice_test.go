package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func newIceTestAPI(t *testing.T, turnURLs []string, secret string, ttl int) *httptest.Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureServerSettings(context.Background(), "Server A", "", "open", true); err != nil {
		t.Fatal(err)
	}
	_, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(st, testServerName, ulid.New("key"), priv, testCreatedAt, filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Config{ServerName: testServerName, TurnURLs: turnURLs, TurnSecret: secret, TurnTTL: ttl}, svc, logger)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return ts
}

func TestVoiceIceServers(t *testing.T) {
	const secret = "test-turn-shared-secret"
	ts := newIceTestAPI(t, []string{"stun:stun.example.test:3478", "turn:turn.example.test:3478?transport=udp", "turns:turn.example.test:5349?transport=tcp"}, secret, 600)
	alice, _, _ := registerUser(t, ts.URL, "alice")

	resp, out := doReq(t, "GET", ts.URL+"/api/v1/voice/ice-servers", "", nil)
	if resp.StatusCode != 401 {
		t.Fatalf("unauthenticated ice-servers status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", ts.URL+"/api/v1/voice/ice-servers", alice, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("ice-servers: %d %v", resp.StatusCode, out)
	}
	if int(out["ttl"].(float64)) != 600 || out["turn_configured"] != true {
		t.Fatalf("unexpected ice-servers metadata: %v", out)
	}
	servers := out["ice_servers"].([]any)
	if len(servers) != 2 {
		t.Fatalf("expected STUN + TURN entries, got %v", servers)
	}
	stun := servers[0].(map[string]any)
	if len(stun["urls"].([]any)) != 1 || stun["urls"].([]any)[0] != "stun:stun.example.test:3478" {
		t.Fatalf("unexpected stun entry: %v", stun)
	}
	turn := servers[1].(map[string]any)
	if len(turn["urls"].([]any)) != 2 {
		t.Fatalf("unexpected turn urls: %v", turn)
	}
	username, _ := turn["username"].(string)
	credential, _ := turn["credential"].(string)
	if !strings.Contains(username, ":usr_") {
		t.Fatalf("unexpected TURN username: %q", username)
	}
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(username))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if credential != want {
		t.Fatalf("TURN credential = %q, want %q", credential, want)
	}
	expRaw, _ := out["expires_at"].(string)
	exp, err := time.Parse(time.RFC3339, expRaw)
	if err != nil || time.Until(exp) < 8*time.Minute || time.Until(exp) > 11*time.Minute {
		t.Fatalf("unexpected expires_at: %q err=%v", expRaw, err)
	}

	// No TURN configuration returns an empty server list.
	plain := newTestAPI(t, "open")
	bob, _, _ := registerUser(t, plain.URL, "bob")
	resp, out = doReq(t, "GET", plain.URL+"/api/v1/voice/ice-servers", bob, nil)
	if resp.StatusCode != 200 || out["turn_configured"] != false || len(out["ice_servers"].([]any)) != 0 {
		t.Fatalf("unconfigured ice-servers: %d %v", resp.StatusCode, out)
	}
}
