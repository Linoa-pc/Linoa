package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type receivedOutgoing struct {
	headers http.Header
	body    []byte
}

func TestOutgoingWebhooksLocalAndFederated(t *testing.T) {
	t.Setenv("LINOA_WEBHOOKS_ALLOW_PRIVATE", "1")
	received := make(chan receivedOutgoing, 16)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cp := make(http.Header, len(r.Header))
		for k, v := range r.Header {
			cp[k] = append([]string(nil), v...)
		}
		received <- receivedOutgoing{headers: cp, body: body}
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	A := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, A.url, "bob")
	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Outgoing", "join_policy": "open", "visibility": "unlisted",
	})
	resp, _ := doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join: %d", resp.StatusCode)
	}

	// Non-manager cannot create; non-loopback http URL is rejected.
	resp, _ = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/outgoing-webhooks", bob, map[string]any{
		"name": "Bob Hook", "channel_id": channelID, "url": receiver.URL,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-manager create outgoing webhook status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/outgoing-webhooks", alice, map[string]any{
		"name": "Bad URL", "channel_id": channelID, "url": "http://example.com/hook",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("insecure outgoing webhook URL status=%d", resp.StatusCode)
	}

	resp, out := doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/outgoing-webhooks", alice, map[string]any{
		"name": "Bot Hook", "channel_id": channelID, "url": receiver.URL,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create outgoing webhook: %d %v", resp.StatusCode, out)
	}
	hook := out["webhook"].(map[string]any)
	hookID := hook["webhook_id"].(string)
	secret := hook["secret"].(string)
	if !strings.HasPrefix(hookID, "owh_") || !strings.HasPrefix(secret, "whsec_out_") || hook["url"] != receiver.URL {
		t.Fatalf("unexpected outgoing webhook: %v", hook)
	}

	// Listing hides the signing secret.
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+communityID+"/outgoing-webhooks", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["webhooks"].([]any)) != 1 {
		t.Fatalf("list outgoing webhooks: %d %v", resp.StatusCode, out)
	}
	if listed := out["webhooks"].([]any)[0].(map[string]any); listed["secret"] != nil || listed["name"] != "Bot Hook" {
		t.Fatalf("unexpected listed outgoing webhook: %v", listed)
	}

	msgID := sendTestMessage(t, A.url, alice, channelID, "trigger the bot")
	var got receivedOutgoing
	select {
	case got = <-received:
	case <-time.After(4 * time.Second):
		t.Fatal("outgoing webhook delivery did not arrive")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(got.body)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if got.headers.Get("X-Linoa-Signature") != wantSig {
		t.Fatalf("signature mismatch: got %q want %q", got.headers.Get("X-Linoa-Signature"), wantSig)
	}
	if got.headers.Get("X-Linoa-Webhook") != hookID {
		t.Fatalf("webhook header mismatch: %q", got.headers.Get("X-Linoa-Webhook"))
	}
	var payload struct {
		DeliveryID  string `json:"delivery_id"`
		Type        string `json:"type"`
		ChannelID   string `json:"channel_id"`
		ChannelName string `json:"channel_name"`
		Message     *struct {
			EventID string `json:"event_id"`
			Actor   string `json:"actor"`
			Content string `json:"content"`
		} `json:"message"`
		Event struct {
			EventID string `json:"event_id"`
		} `json:"event"`
	}
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatalf("decode delivery: %v", err)
	}
	if payload.Type != "message.created" || payload.ChannelID != channelID || payload.ChannelName != "general" ||
		payload.Message == nil || payload.Event.EventID != msgID || payload.Message.EventID != msgID || payload.Message.Content != "trigger the bot" {
		t.Fatalf("unexpected delivery payload: %+v", payload)
	}

	// Webhook-authored messages (incoming webhooks) do not trigger outgoing webhooks.
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/webhooks", alice, map[string]any{
		"name": "Incoming", "channel_id": channelID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create incoming webhook: %d %v", resp.StatusCode, out)
	}
	inHook := out["webhook"].(map[string]any)
	resp, _ = doReq(t, "POST", A.url+"/api/v1/webhooks/"+inHook["webhook_id"].(string)+"/"+inHook["token"].(string), "", map[string]any{"content": "from a webhook"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("execute incoming webhook: %d", resp.StatusCode)
	}
	select {
	case extra := <-received:
		t.Fatalf("unexpected delivery for webhook-authored message: %s", extra.body)
	case <-time.After(300 * time.Millisecond):
	}

	// Revoking stops future deliveries.
	resp, _ = doReq(t, "DELETE", A.url+"/api/v1/communities/"+communityID+"/outgoing-webhooks/"+hookID, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete outgoing webhook status=%d", resp.StatusCode)
	}
	sendTestMessage(t, A.url, alice, channelID, "after revoke")
	select {
	case extra := <-received:
		t.Fatalf("unexpected delivery after revoke: %s", extra.body)
	case <-time.After(400 * time.Millisecond):
	}

	// Federated: a manager on a participant server creates an outgoing webhook
	// on the host, and the host delivers events to the external endpoint.
	B := startFedServer(t)
	aliceA, _, _ := registerUser(t, A.url, "alice2")
	bobB, _, _ := registerUser(t, B.url, "bob2")
	fedCommunityID, fedChannelID, _ := mustCreateCommunity(t, A.url, aliceA, map[string]any{
		"name": "Fed Outgoing", "localpart": "fedout", "join_policy": "open", "visibility": "public",
	})
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!fedout@"+A.name), bobB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/join", bobB, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join fed: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+fedCommunityID+"/roles", aliceA, map[string]any{
		"name": "Managers", "permissions": []string{"manage_community", "send_messages"}, "position": 10, "color": "#8bf3e6", "mentionable": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create manager role: %d %v", resp.StatusCode, out)
	}
	roleID := out["role"].(map[string]any)["role_id"].(string)
	bobHandle := "bob2@" + B.name
	resp, out = doReq(t, "PATCH", A.url+"/api/v1/communities/"+fedCommunityID+"/members/"+url.PathEscape(bobHandle), aliceA, map[string]any{"roles": []string{roleID}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assign manager role: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+fedCommunityID+"/outgoing-webhooks", bobB, map[string]any{
		"name": "Remote Out", "channel_id": fedChannelID, "url": receiver.URL,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("remote create outgoing webhook: %d %v", resp.StatusCode, out)
	}
	fedHook := out["webhook"].(map[string]any)
	sendTestMessage(t, A.url, aliceA, fedChannelID, "from host to remote-configured hook")
	select {
	case got = <-received:
	case <-time.After(4 * time.Second):
		t.Fatal("federated outgoing webhook delivery did not arrive")
	}
	var fedPayload struct {
		Message *struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(got.body, &fedPayload); err != nil || fedPayload.Message == nil || fedPayload.Message.Content != "from host to remote-configured hook" {
		t.Fatalf("unexpected federated payload: %s", got.body)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+fedCommunityID+"/outgoing-webhooks", bobB, nil)
	if resp.StatusCode != http.StatusOK || len(out["webhooks"].([]any)) != 1 {
		t.Fatalf("remote list outgoing webhooks: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "DELETE", B.url+"/api/v1/communities/"+fedCommunityID+"/outgoing-webhooks/"+fedHook["webhook_id"].(string), bobB, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remote delete outgoing webhook status=%d", resp.StatusCode)
	}
}
