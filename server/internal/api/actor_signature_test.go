package api

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func registerIdentityKey(t *testing.T, base, access, handle string) (string, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	keyID := ulid.New("ikey")
	createdAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	publicKey := signing.PublicKeyToBase64(pub)
	ik := map[string]any{
		"key_id": keyID, "alg": "ed25519", "public_key": publicKey, "created_at": createdAt,
	}
	canon, err := jcs.Canonicalize(map[string]any{
		"kind": "linoa.identity_key.v1", "handle": handle, "key_id": keyID,
		"public_key": publicKey, "created_at": createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	proof := signing.SignRaw(priv, canon)
	resp, out := doReq(t, "PUT", base+"/api/v1/users/@me/identity-key", access, map[string]any{
		"identity_key": ik,
		"proof":        map[string]any{"alg": "ed25519", "value": proof},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register identity key: %d %v", resp.StatusCode, out)
	}
	return keyID, pub, priv
}

type actorTestMessagePayload struct {
	Content         string   `json:"content"`
	ReplyTo         *string  `json:"reply_to"`
	Attachments     []any    `json:"attachments"`
	Mentions        []string `json:"mentions"`
	MentionRoles    []string `json:"mention_roles"`
	MentionEveryone bool     `json:"mention_everyone"`
}

func signActorPayload(t *testing.T, priv ed25519.PrivateKey, keyID, typ, actorHandle, channelID string, payload any) *event.ActorSignature {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := event.PayloadHash(raw)
	if err != nil {
		t.Fatal(err)
	}
	ev := &event.Event{Type: typ, Actor: actorHandle, ChannelID: &channelID, PayloadSHA256: hash}
	if err := event.SignActor(ev, keyID, priv); err != nil {
		t.Fatal(err)
	}
	return ev.ActorSignature
}

func TestActorSignatureLocalCommunity(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	aliceHandle := "alice@" + testServerName
	keyID, pub, priv := registerIdentityKey(t, base, alice, aliceHandle)
	_, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Signed", "localpart": "signed", "join_policy": "open", "visibility": "public",
	})

	payload := actorTestMessagePayload{Content: "signed hello", Attachments: []any{}, Mentions: []string{}, MentionRoles: []string{}}
	sig := signActorPayload(t, priv, keyID, "message.created", aliceHandle, channelID, payload)
	resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{
		"content": payload.Content, "reply_to": nil, "attachments": []any{}, "mentions": []string{},
		"mention_roles": []string{}, "mention_everyone": false, "actor_signature": sig,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send signed message: %d %v", resp.StatusCode, out)
	}
	ev := eventFrom(t, out)
	if ev.ActorSignature == nil || ev.ActorSignature.KeyID != keyID {
		t.Fatalf("canonical event missing actor_signature: %+v", ev.ActorSignature)
	}
	if err := event.VerifyActor(ev, pub); err != nil {
		t.Fatalf("stored actor_signature does not verify: %v", err)
	}

	// Listed events must preserve the actor signature too.
	resp, out = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages?limit=10", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list messages: %d", resp.StatusCode)
	}
	found := false
	for _, raw := range out["events"].([]any) {
		b, _ := json.Marshal(raw)
		var listed event.Event
		if err := json.Unmarshal(b, &listed); err != nil {
			t.Fatal(err)
		}
		if listed.EventID == ev.EventID {
			found = listed.ActorSignature != nil && listed.ActorSignature.KeyID == keyID
		}
	}
	if !found {
		t.Fatalf("listed event lost actor_signature")
	}

	// Tampered content must fail actor signature verification.
	badSig := signActorPayload(t, priv, keyID, "message.created", aliceHandle, channelID, payload)
	resp, out = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{
		"content": "tampered", "reply_to": nil, "attachments": []any{}, "mentions": []string{},
		"mention_roles": []string{}, "mention_everyone": false, "actor_signature": badSig,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("tampered actor signature status=%d body=%v", resp.StatusCode, out)
	}

	// Edit with actor signature.
	editPayload := map[string]any{"target_event_id": ev.EventID, "content": "edited signed"}
	editSig := signActorPayload(t, priv, keyID, "message.edited", aliceHandle, channelID, editPayload)
	resp, out = doReq(t, "PATCH", base+"/api/v1/messages/"+ev.EventID, alice, map[string]any{
		"content": "edited signed", "actor_signature": editSig,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit signed message: %d %v", resp.StatusCode, out)
	}
	editEv := eventFrom(t, out)
	if editEv.ActorSignature == nil || event.VerifyActor(editEv, pub) != nil {
		t.Fatalf("edit event actor signature missing/invalid")
	}

	// Reaction with actor signature.
	reactPayload := map[string]any{"target_event_id": ev.EventID, "emoji": "👍"}
	reactSig := signActorPayload(t, priv, keyID, "reaction.added", aliceHandle, channelID, reactPayload)
	resp, out = doReq(t, "PUT", base+"/api/v1/messages/"+ev.EventID+"/reactions/"+url.PathEscape("👍"), alice, map[string]any{
		"actor_signature": reactSig,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed reaction: %d %v", resp.StatusCode, out)
	}
	reactEvJSON, _ := json.Marshal(out["event"])
	var reactEv event.Event
	if err := json.Unmarshal(reactEvJSON, &reactEv); err != nil {
		t.Fatal(err)
	}
	if reactEv.ActorSignature == nil || event.VerifyActor(&reactEv, pub) != nil {
		t.Fatalf("reaction event actor signature missing/invalid")
	}

	// Delete with actor signature.
	delPayload := map[string]any{"target_event_id": ev.EventID}
	delSig := signActorPayload(t, priv, keyID, "message.deleted", aliceHandle, channelID, delPayload)
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+ev.EventID, alice, map[string]any{
		"actor_signature": delSig,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signed delete: %d %v", resp.StatusCode, out)
	}
	delEv := eventFrom(t, out)
	if delEv.ActorSignature == nil || event.VerifyActor(delEv, pub) != nil {
		t.Fatalf("delete event actor signature missing/invalid")
	}
}

func TestActorSignatureFederated(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	bobHandle := "bob@" + B.name
	keyID, pub, priv := registerIdentityKey(t, B.url, bob, bobHandle)

	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Signed Federation", "localpart": "signedfed", "join_policy": "open", "visibility": "public",
	})
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!"+"signedfed@"+A.name), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob join: %d %v", resp.StatusCode, out)
	}

	payload := actorTestMessagePayload{Content: "federated signed", Attachments: []any{}, Mentions: []string{}, MentionRoles: []string{}}
	sig := signActorPayload(t, priv, keyID, "message.created", bobHandle, channelID, payload)
	resp, out = doReq(t, "POST", B.url+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{
		"content": payload.Content, "reply_to": nil, "attachments": []any{}, "mentions": []string{},
		"mention_roles": []string{}, "mention_everyone": false, "actor_signature": sig,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob signed remote message: %d %v", resp.StatusCode, out)
	}
	bobEv := eventFrom(t, out)
	if bobEv.ActorSignature == nil || bobEv.ActorSignature.KeyID != keyID {
		t.Fatalf("replica event missing actor signature: %+v", bobEv.ActorSignature)
	}
	if err := event.VerifyActor(bobEv, pub); err != nil {
		t.Fatalf("replica actor signature invalid: %v", err)
	}

	// Host A must store and serve the same actor signature.
	var hostEv *event.Event
	waitFor(t, 5*time.Second, "host stores signed event", func() bool {
		r, o := doReq(t, "GET", A.url+"/api/v1/channels/"+channelID+"/messages?limit=50", alice, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			b, _ := json.Marshal(raw)
			var ev event.Event
			if json.Unmarshal(b, &ev) == nil && ev.EventID == bobEv.EventID {
				hostEv = &ev
				return true
			}
		}
		return false
	})
	if hostEv.ActorSignature == nil || hostEv.ActorSignature.KeyID != keyID {
		t.Fatalf("host event missing actor signature: %+v", hostEv.ActorSignature)
	}
	if err := event.VerifyActor(hostEv, pub); err != nil {
		t.Fatalf("host actor signature invalid: %v", err)
	}
	if err := event.Verify(hostEv, A.name, A.pub, B.pub); err != nil {
		t.Fatalf("host canonical event signatures invalid: %v", err)
	}
}

func TestIdentityKeyCannotBeOverwritten(t *testing.T) {
	base := newTestAPI(t, "open").URL
	alice, _, _ := registerUser(t, base, "alice")
	handle := "alice@" + testServerName

	makeKey := func() map[string]any {
		pub, priv, err := signing.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		keyID := ulid.New("ikey")
		createdAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		publicKey := signing.PublicKeyToBase64(pub)
		canon, err := jcs.Canonicalize(map[string]any{
			"kind": "linoa.identity_key.v1", "handle": handle, "key_id": keyID,
			"public_key": publicKey, "created_at": createdAt,
		})
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{
			"identity_key": map[string]any{"key_id": keyID, "alg": "ed25519", "public_key": publicKey, "created_at": createdAt},
			"proof":        map[string]any{"alg": "ed25519", "value": signing.SignRaw(priv, canon)},
		}
	}

	resp, out := doReq(t, "PUT", base+"/api/v1/users/@me/identity-key", alice, makeKey())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial identity key: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/users/@me/identity-key", alice, makeKey())
	if resp.StatusCode != http.StatusConflict || out["error"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("overwrite should conflict: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/users/@me/identity-key", alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete identity key status=%d", resp.StatusCode)
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/users/@me/identity-key", alice, makeKey())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register after delete: %d %v", resp.StatusCode, out)
	}
}
