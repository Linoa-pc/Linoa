package webpush

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/store"
)

func TestUnifiedPushWakeDelivery(t *testing.T) {
	var got []map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if err := st.CreateUser(ctx, &store.User{
		UserID: "usr_1", Localpart: "alice", DisplayName: "Alice", DMPolicy: "open", PasswordHash: "x", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPushSubscription(ctx, &store.PushSubscription{
		SubscriptionID: "psh_1", UserID: "usr_1", DeviceID: "dev_1", Provider: "unifiedpush",
		Endpoint: ts.URL + "/up/abc", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	notifier := NewNotifier(st, nil, nil)
	notifier.SetAllowPrivateEndpoints(true)
	notifier.cooldown = 0
	notifier.WakeUsers(ctx, []string{"usr_1"})
	if len(got) != 1 {
		t.Fatalf("expected 1 unifiedpush delivery, got %d", len(got))
	}
	if got[0]["type"] != "wake" || got[0]["push_id"] == "" {
		t.Fatalf("unexpected payload: %v", got[0])
	}
	if _, ok := got[0]["text"]; ok {
		t.Fatalf("wake payload must not contain message content: %v", got[0])
	}
}

func TestUnifiedPushEndpointRejectsPlainHTTPRemote(t *testing.T) {
	if err := ValidateUnifiedPushEndpoint("http://example.com/up"); err == nil {
		t.Fatalf("expected remote http endpoint to be rejected")
	}
	if err := ValidateUnifiedPushEndpoint("https://push.example.com/up"); err != nil {
		t.Fatalf("https endpoint rejected: %v", err)
	}
	if err := ValidateUnifiedPushEndpoint("http://127.0.0.1:8080/up"); err != nil {
		t.Fatalf("loopback endpoint rejected: %v", err)
	}
}

func TestMobilePushRelayWakeDelivery(t *testing.T) {
	type relayReq struct {
		headers http.Header
		body    map[string]any
		raw     []byte
	}
	var got []relayReq
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		got = append(got, relayReq{headers: r.Header.Clone(), body: body, raw: raw})
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if err := st.CreateUser(ctx, &store.User{
		UserID: "usr_relay", Localpart: "relay", DisplayName: "Relay", DMPolicy: "open", PasswordHash: "x", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []*store.PushSubscription{
		{SubscriptionID: "psh_fcm", UserID: "usr_relay", DeviceID: "dev_fcm", Provider: "fcm", Token: "fcm-token-123", CreatedAt: now, UpdatedAt: now},
		{SubscriptionID: "psh_apns", UserID: "usr_relay", DeviceID: "dev_apns", Provider: "apns", Token: "apns-token-456", CreatedAt: now, UpdatedAt: now},
	} {
		if _, err := st.UpsertPushSubscription(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}

	notifier := NewNotifier(st, nil, nil)
	if err := notifier.SetPushRelay("http://example.com/relay", "secret"); err == nil {
		t.Fatal("expected remote plain-http relay URL to be rejected")
	}
	if err := notifier.SetPushRelay(ts.URL+"/relay", "relay-secret"); err != nil {
		t.Fatalf("configure relay: %v", err)
	}
	notifier.cooldown = 0
	notifier.WakeUsers(ctx, []string{"usr_relay"})
	if len(got) != 2 {
		t.Fatalf("expected 2 relay deliveries, got %d", len(got))
	}
	seen := map[string]bool{}
	for _, req := range got {
		provider, _ := req.body["provider"].(string)
		token, _ := req.body["token"].(string)
		seen[provider+":"+token] = true
		if req.body["type"] != "wake" || req.body["push_id"] == "" {
			t.Fatalf("unexpected relay payload: %v", req.body)
		}
		if _, ok := req.body["content"]; ok {
			t.Fatalf("relay wake payload must not contain content: %v", req.body)
		}
		mac := hmac.New(sha256.New, []byte("relay-secret"))
		_, _ = mac.Write(req.raw)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if req.headers.Get("X-Linoa-Relay-Signature") != want {
			t.Fatalf("relay signature mismatch: %q != %q", req.headers.Get("X-Linoa-Relay-Signature"), want)
		}
		if req.headers.Get("X-Linoa-Provider") != provider {
			t.Fatalf("provider header mismatch: %q", req.headers.Get("X-Linoa-Provider"))
		}
	}
	if !seen["fcm:fcm-token-123"] || !seen["apns:apns-token-456"] {
		t.Fatalf("missing relay deliveries: %v", seen)
	}
	// Without a configured relay, apns/fcm subscriptions are ignored.
	other := NewNotifier(st, nil, nil)
	other.cooldown = 0
	other.WakeUsers(ctx, []string{"usr_relay"})
	if len(got) != 2 {
		t.Fatalf("unexpected delivery without relay configured")
	}
}
