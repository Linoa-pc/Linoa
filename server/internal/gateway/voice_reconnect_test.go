package gateway

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func TestGatewayVoiceReconnectKeepsRoom(t *testing.T) {
	env := setupGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()

	// A second user (Bob) stays in the voice room and observes peer events.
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
	bobToken := "bob-access-token"
	bobSess := &store.Session{
		SessionID: ulid.New("ses"), UserID: bob.UserID, DeviceID: bobDev.DeviceID, CreatedAt: now.Format(timeLayout),
		AccessTokenHash: auth.HashToken(bobToken), AccessExpiresAt: now.Add(time.Hour).Format(timeLayout),
		RefreshTokenHash: auth.HashToken("bob-refresh"), RefreshExpiresAt: now.Add(24 * time.Hour).Format(timeLayout),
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

	alice1 := dial(env.token, env.deviceID)
	defer alice1.CloseNow()
	writeFrame(t, ctx, alice1, "voice.join", map[string]any{"channel_id": env.channelID, "video": false})
	if f := readFrame(t, ctx, alice1); f["op"] != "voice.joined" {
		t.Fatalf("alice1 join: %v", f)
	}

	bobWS := dial(bobToken, bobDev.DeviceID)
	defer bobWS.CloseNow()
	writeFrame(t, ctx, bobWS, "voice.join", map[string]any{"channel_id": env.channelID, "video": false})
	if f := readFrame(t, ctx, bobWS); f["op"] != "voice.joined" {
		t.Fatalf("bob join: %v", f)
	}

	// Alice reconnects and rejoins the same room on a new gateway connection.
	alice2 := dial(env.token, env.deviceID)
	defer alice2.CloseNow()
	writeFrame(t, ctx, alice2, "voice.join", map[string]any{"channel_id": env.channelID, "video": false})
	if f := readFrame(t, ctx, alice2); f["op"] != "voice.joined" {
		t.Fatalf("alice2 join: %v", f)
	}
	if f := readFrame(t, ctx, bobWS); f["op"] != "voice.peer_joined" {
		t.Fatalf("bob expected alice rejoin peer_joined, got %v", f)
	}

	// The stale connection closing must not remove Alice from the room while
	// her new connection is still joined.
	alice1.CloseNow()
	time.Sleep(150 * time.Millisecond)
	rctx, rcancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer rcancel()
	if _, data, err := bobWS.Read(rctx); err == nil {
		t.Fatalf("bob unexpectedly received frame after stale alice connection closed: %s", data)
	}
}
