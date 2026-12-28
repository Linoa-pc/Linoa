package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const testServer = "server-a.example"

type testEnv struct {
	gw        *Gateway
	svc       *core.Service
	st        *store.Store
	ts        *httptest.Server
	user      *store.User
	token     string
	deviceID  string
	community *core.CommunityView
	channelID string
}

func setupGateway(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(st, testServer, ulid.New("key"), priv, "2026-12-17T00:00:00.000Z", filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}
	gw := New(svc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.SetPublisher(gw)
	ts := httptest.NewServer(gw)
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})

	ctx := context.Background()
	now := time.Now().UTC()
	u := &store.User{
		UserID: ulid.New("usr"), Localpart: "alice", DisplayName: "Alice",
		DMPolicy: "open", PasswordHash: "x", CreatedAt: now.Format(timeLayout),
	}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	dev := &store.Device{DeviceID: ulid.New("dev"), UserID: u.UserID, Name: "Test", CreatedAt: now.Format(timeLayout)}
	if err := st.CreateDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	token := "test-access-token"
	sess := &store.Session{
		SessionID: ulid.New("ses"), UserID: u.UserID, DeviceID: dev.DeviceID, CreatedAt: now.Format(timeLayout),
		AccessTokenHash: auth.HashToken(token), AccessExpiresAt: now.Add(time.Hour).Format(timeLayout),
		RefreshTokenHash: auth.HashToken("test-refresh"), RefreshExpiresAt: now.Add(24 * time.Hour).Format(timeLayout),
	}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}

	commView, _, err := svc.CreateCommunity(ctx, u, core.CreateCommunityInput{
		Name: "Gaming", Localpart: "gaming", Visibility: "public", JoinPolicy: "open",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{
		gw: gw, svc: svc, st: st, ts: ts, user: u, token: token, deviceID: dev.DeviceID,
		community: commView, channelID: commView.Channels[0].ChannelID,
	}
}

func readFrame(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, data, err := ws.Read(rctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var f map[string]any
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("bad frame JSON: %v (%s)", err, data)
	}
	return f
}

func writeFrame(t *testing.T, ctx context.Context, ws *websocket.Conn, op string, d any) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"op": op, "d": d})
	if err := ws.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("write %s: %v", op, err)
	}
}

func TestGatewaySubscribeStreamAndStubs(t *testing.T) {
	env := setupGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(env.ts.URL, "http") + "/gateway/v1"
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	if f := readFrame(t, ctx, ws); f["op"] != "hello" {
		t.Fatalf("expected hello, got %v", f)
	}
	writeFrame(t, ctx, ws, "identify", map[string]any{"token": env.token, "device_id": env.deviceID})
	ready := readFrame(t, ctx, ws)
	if ready["op"] != "ready" {
		t.Fatalf("expected ready, got %v", ready)
	}
	rd := ready["d"].(map[string]any)
	if rd["user"].(map[string]any)["handle"] != "alice@server-a.example" {
		t.Fatalf("ready user: %v", rd["user"])
	}
	if len(rd["communities"].([]any)) != 1 {
		t.Fatalf("ready communities: %v", rd["communities"])
	}

	communityID := env.community.CommunityID
	writeFrame(t, ctx, ws, "subscribe", map[string]any{"community_id": communityID, "since_seq": 0})
	sub := readFrame(t, ctx, ws)
	if sub["op"] != "subscribed" {
		t.Fatalf("expected subscribed, got %v", sub)
	}
	// Replay of seq 1..2 (community.created, channel.created), both full.
	for _, wantType := range []string{"community.created", "channel.created"} {
		f := readFrame(t, ctx, ws)
		if f["op"] != "event" {
			t.Fatalf("expected event, got %v", f)
		}
		ev := f["d"].(map[string]any)["event"].(map[string]any)
		if ev["type"] != wantType {
			t.Fatalf("expected %s, got %v", wantType, ev["type"])
		}
	}

	// Subscribe the channel, then send a message and expect it in full.
	writeFrame(t, ctx, ws, "subscribe_channel", map[string]any{"channel_id": env.channelID})
	if f := readFrame(t, ctx, ws); f["op"] != "subscribed_channel" {
		t.Fatalf("expected subscribed_channel, got %v", f)
	}
	ev, err := env.svc.SendMessage(ctx, env.user, env.channelID, core.SendMessageInput{Content: "live message"})
	if err != nil {
		t.Fatal(err)
	}
	f := readFrame(t, ctx, ws)
	if f["op"] != "event" {
		t.Fatalf("expected event, got %v", f)
	}
	got := f["d"].(map[string]any)["event"].(map[string]any)
	if got["event_id"] != ev.EventID || got["type"] != "message.created" {
		t.Fatalf("expected full message event, got %v", got)
	}
	if _, isStub := got["event_id"]; !isStub {
		t.Fatalf("message was stubbed: %v", got)
	}

	// Unsubscribe the channel: the next message arrives as a redacted stub.
	writeFrame(t, ctx, ws, "unsubscribe_channel", map[string]any{"channel_id": env.channelID})
	if f := readFrame(t, ctx, ws); f["op"] != "unsubscribed_channel" {
		t.Fatalf("expected unsubscribed_channel, got %v", f)
	}
	ev2, err := env.svc.SendMessage(ctx, env.user, env.channelID, core.SendMessageInput{Content: "stub message"})
	if err != nil {
		t.Fatal(err)
	}
	f = readFrame(t, ctx, ws)
	got = f["d"].(map[string]any)["event"].(map[string]any)
	if got["type"] != "redacted" {
		t.Fatalf("expected redacted stub, got %v", got)
	}
	if uint64(got["seq"].(float64)) != ev2.Seq {
		t.Fatalf("stub seq = %v, want %d", got["seq"], ev2.Seq)
	}
	if _, hasEventID := got["event_id"]; hasEventID {
		t.Fatalf("stub must not contain event_id: %v", got)
	}

	// Subscribing a channel with since_seq replays its events in full.
	writeFrame(t, ctx, ws, "subscribe_channel", map[string]any{"channel_id": env.channelID, "since_seq": 0})
	if f := readFrame(t, ctx, ws); f["op"] != "subscribed_channel" {
		t.Fatalf("expected subscribed_channel, got %v", f)
	}
	replayed := 0
	for i := 0; i < 3; i++ { // channel.created + two message.created
		f := readFrame(t, ctx, ws)
		ev := f["d"].(map[string]any)["event"].(map[string]any)
		if ev["type"] == "message.created" {
			replayed++
		}
	}
	if replayed != 2 {
		t.Fatalf("expected 2 replayed messages, got %d", replayed)
	}

	// Heartbeat.
	writeFrame(t, ctx, ws, "heartbeat", map[string]any{})
	if f := readFrame(t, ctx, ws); f["op"] != "heartbeat_ack" {
		t.Fatalf("expected heartbeat_ack, got %v", f)
	}
}

func TestGatewayOAuthTokenScopes(t *testing.T) {
	env := setupGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()

	app := &store.OAuthApp{
		AppID: ulid.New("app"), OwnerUserID: env.user.UserID, Name: "OAuth Client",
		ClientID: ulid.New("cid"), RedirectURIs: []string{"https://client.example/cb"},
		Scopes: []string{"read", "gateway"}, CreatedAt: now.Format(timeLayout),
	}
	if err := env.st.CreateOAuthApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	mkToken := func(scope string) (string, *store.OAuthToken) {
		access := "oauth-access-" + ulid.New("tok")
		tok := &store.OAuthToken{
			TokenID: ulid.New("otk"), AppID: app.AppID, UserID: env.user.UserID, DeviceID: env.deviceID,
			AccessTokenHash: auth.HashToken(access), RefreshTokenHash: auth.HashToken("refresh-" + access),
			Scope: scope, AccessExpiresAt: now.Add(time.Hour).Format(timeLayout),
			RefreshExpiresAt: now.Add(24 * time.Hour).Format(timeLayout), CreatedAt: now.Format(timeLayout),
		}
		if err := env.st.CreateOAuthToken(ctx, tok); err != nil {
			t.Fatal(err)
		}
		return access, tok
	}
	wsURL := "ws" + strings.TrimPrefix(env.ts.URL, "http") + "/gateway/v1"

	// A token without the gateway scope must be rejected.
	noGatewayToken, _ := mkToken("read")
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f := readFrame(t, ctx, ws); f["op"] != "hello" {
		t.Fatalf("expected hello, got %v", f)
	}
	writeFrame(t, ctx, ws, "identify", map[string]any{"token": noGatewayToken, "device_id": env.deviceID})
	if f := readFrame(t, ctx, ws); f["op"] != "error" {
		t.Fatalf("expected unauthorized error, got %v", f)
	}
	ws.CloseNow()

	// A token with the gateway scope identifies as an OAuth-backed session.
	gatewayToken, tok := mkToken("read gateway")
	ws, _, err = websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if f := readFrame(t, ctx, ws); f["op"] != "hello" {
		t.Fatalf("expected hello, got %v", f)
	}
	writeFrame(t, ctx, ws, "identify", map[string]any{"token": gatewayToken, "device_id": env.deviceID})
	ready := readFrame(t, ctx, ws)
	if ready["op"] != "ready" {
		t.Fatalf("expected ready, got %v", ready)
	}
	rd := ready["d"].(map[string]any)
	if rd["session_id"] != "oauth-"+tok.TokenID {
		t.Fatalf("unexpected oauth session id: %v", rd["session_id"])
	}
	if rd["user"].(map[string]any)["handle"] != "alice@server-a.example" {
		t.Fatalf("unexpected ready user: %v", rd["user"])
	}
}

func TestGatewayPresenceBroadcast(t *testing.T) {
	env := setupGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()

	// Bob joins the same community so he shares presence with Alice.
	bob := &store.User{
		UserID: ulid.New("usr"), Localpart: "bob", DisplayName: "Bob",
		DMPolicy: "open", PasswordHash: "x", CreatedAt: now.Format(timeLayout),
	}
	if err := env.st.CreateUser(ctx, bob); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.JoinCommunity(ctx, bob, env.community.CommunityID, "", ""); err != nil {
		t.Fatal(err)
	}
	bobDev := &store.Device{DeviceID: ulid.New("dev"), UserID: bob.UserID, Name: "Test", CreatedAt: now.Format(timeLayout)}
	if err := env.st.CreateDevice(ctx, bobDev); err != nil {
		t.Fatal(err)
	}
	bobToken := "bob-presence-token"
	bobSess := &store.Session{
		SessionID: ulid.New("ses"), UserID: bob.UserID, DeviceID: bobDev.DeviceID, CreatedAt: now.Format(timeLayout),
		AccessTokenHash: auth.HashToken(bobToken), AccessExpiresAt: now.Add(time.Hour).Format(timeLayout),
		RefreshTokenHash: auth.HashToken("bob-presence-refresh"), RefreshExpiresAt: now.Add(24 * time.Hour).Format(timeLayout),
	}
	if err := env.st.CreateSession(ctx, bobSess); err != nil {
		t.Fatal(err)
	}

	wsURL := "ws" + strings.TrimPrefix(env.ts.URL, "http") + "/gateway/v1"
	dial := func(token, deviceID string) *websocket.Conn {
		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if f := readFrame(t, ctx, ws); f["op"] != "hello" {
			t.Fatalf("expected hello, got %v", f)
		}
		writeFrame(t, ctx, ws, "identify", map[string]any{"token": token, "device_id": deviceID})
		if f := readFrame(t, ctx, ws); f["op"] != "ready" {
			t.Fatalf("expected ready, got %v", f)
		}
		return ws
	}

	bobWS := dial(bobToken, bobDev.DeviceID)
	defer bobWS.CloseNow()
	// Set Alice's status before she connects.
	if _, err := env.svc.SetUserStatus(ctx, env.user, "dnd", "Heads down", "🎧"); err != nil {
		t.Fatal(err)
	}
	aliceWS := dial(env.token, env.deviceID)
	defer aliceWS.CloseNow()

	// Bob should receive Alice's presence frame with dnd + status.
	deadline := time.Now().Add(2 * time.Second)
	saw := false
	for time.Now().Before(deadline) {
		rctx, rcancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, data, err := bobWS.Read(rctx)
		rcancel()
		if err != nil {
			break
		}
		var f map[string]any
		if err := json.Unmarshal(data, &f); err != nil {
			continue
		}
		if f["op"] == "presence" {
			d := f["d"].(map[string]any)
			if d["handle"] == "alice@server-a.example" && d["presence"] == "dnd" && d["status_text"] == "Heads down" {
				saw = true
				break
			}
		}
	}
	if !saw {
		t.Fatalf("bob did not receive alice presence frame")
	}
}
