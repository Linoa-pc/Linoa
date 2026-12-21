package api

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type gwTestClient struct {
	t    *testing.T
	conn *websocket.Conn
}

func dialGateway(t *testing.T, baseURL, token, deviceID string) *gwTestClient {
	t.Helper()
	wsURL := strings.Replace(baseURL, "http://", "ws://", 1) + "/gateway/v1"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	c := &gwTestClient{t: t, conn: conn}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })
	frame := c.read()
	if frame["op"] != "hello" {
		t.Fatalf("expected hello, got %v", frame)
	}
	c.write(map[string]any{"op": "identify", "d": map[string]any{"token": token, "device_id": deviceID}})
	if f := c.read(); f["op"] != "ready" {
		t.Fatalf("expected ready, got %v", f)
	}
	return c
}

func (c *gwTestClient) write(frame map[string]any) {
	c.t.Helper()
	b, _ := json.Marshal(frame)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		c.t.Fatalf("ws write: %v", err)
	}
}

func (c *gwTestClient) read() map[string]any {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, raw, err := c.conn.Read(ctx)
	if err != nil {
		c.t.Fatalf("ws read: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		c.t.Fatalf("ws decode: %v", err)
	}
	return out
}

// readUntil reads frames until one with the wanted op arrives, ignoring others (e.g., welcome events).
func (c *gwTestClient) readUntil(op string) map[string]any {
	c.t.Helper()
	for i := 0; i < 20; i++ {
		f := c.read()
		if f["op"] == op {
			return f
		}
	}
	c.t.Fatalf("did not receive frame %q", op)
	return nil
}

func TestFederationVoiceSignaling(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, aliceDev := registerUser(t, A.url, "alice")
	bob, _, bobDev := registerUser(t, B.url, "bob")
	aliceHandle := "alice@" + A.name
	bobHandle := "bob@" + B.name

	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Gaming", "localpart": "gaming", "join_policy": "open", "visibility": "public",
	})
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("gaming@"+A.name), bob, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != 200 || out["status"] != "joined" {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}

	gwA := dialGateway(t, A.url, alice, aliceDev)
	gwB := dialGateway(t, B.url, bob, bobDev)

	// Alice joins the voice room from the host; no peers yet (host id may be used by community events).
	gwA.write(map[string]any{"op": "voice.join", "d": map[string]any{"channel_id": channelID, "video": false}})
	joinedA := gwA.readUntil("voice.joined")
	dA := joinedA["d"].(map[string]any)
	if dA["channel_id"] != channelID || len(dA["peers"].([]any)) != 0 {
		t.Fatalf("alice joined: %v", joinedA)
	}

	// Bob joins from B; B forwards to host A.
	gwB.write(map[string]any{"op": "voice.join", "d": map[string]any{"channel_id": channelID, "video": true}})
	joinedB := gwB.readUntil("voice.joined")
	dB := joinedB["d"].(map[string]any)
	peers := dB["peers"].([]any)
	if len(peers) != 1 || peers[0].(map[string]any)["handle"] != aliceHandle {
		t.Fatalf("bob joined peers: %v", joinedB)
	}
	// Alice is told about Bob.
	peerJoined := gwA.readUntil("voice.peer_joined")
	pd := peerJoined["d"].(map[string]any)
	peer := pd["peer"].(map[string]any)
	if pd["channel_id"] != channelID || peer["handle"] != bobHandle || peer["video"] != true {
		t.Fatalf("alice peer_joined: %v", peerJoined)
	}

	// Bob sends an offer through B to Alice on A.
	gwB.write(map[string]any{"op": "voice.signal", "d": map[string]any{
		"channel_id": channelID, "to": aliceHandle,
		"data": map[string]any{"type": "offer", "sdp": "fake-offer"},
	}})
	sigA := gwA.readUntil("voice.signal")
	sdA := sigA["d"].(map[string]any)
	if sdA["from"] != bobHandle || sdA["data"].(map[string]any)["type"] != "offer" || sdA["data"].(map[string]any)["sdp"] != "fake-offer" {
		t.Fatalf("alice signal: %v", sigA)
	}

	// Alice sends an answer through A to Bob on B.
	gwA.write(map[string]any{"op": "voice.signal", "d": map[string]any{
		"channel_id": channelID, "to": bobHandle,
		"data": map[string]any{"type": "answer", "sdp": "fake-answer"},
	}})
	sigB := gwB.readUntil("voice.signal")
	sdB := sigB["d"].(map[string]any)
	if sdB["from"] != aliceHandle || sdB["data"].(map[string]any)["type"] != "answer" {
		t.Fatalf("bob signal: %v", sigB)
	}

	// Bob leaves; Alice receives peer_left and Bob receives voice.left.
	gwB.write(map[string]any{"op": "voice.leave", "d": map[string]any{"channel_id": channelID}})
	leftB := gwB.readUntil("voice.left")
	if leftB["d"].(map[string]any)["channel_id"] != channelID {
		t.Fatalf("bob voice.left: %v", leftB)
	}
	leftA := gwA.readUntil("voice.peer_left")
	if leftA["d"].(map[string]any)["handle"] != bobHandle {
		t.Fatalf("alice peer_left: %v", leftA)
	}

	// Bob rejoins and then disconnects without leaving; the gateway cleans up and Alice sees peer_left.
	gwB.write(map[string]any{"op": "voice.join", "d": map[string]any{"channel_id": channelID}})
	gwB.readUntil("voice.joined")
	gwA.readUntil("voice.peer_joined")
	_ = gwB.conn.Close(websocket.StatusNormalClosure, "bye")
	leftAfterClose := gwA.readUntil("voice.peer_left")
	if leftAfterClose["d"].(map[string]any)["handle"] != bobHandle {
		t.Fatalf("alice peer_left after disconnect: %v", leftAfterClose)
	}
}
