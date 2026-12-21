package event

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/studio-nosa/linoa/server/internal/signing"
)

func testEvent(t *testing.T) (*Event, ed25519.PublicKey, ed25519.PublicKey) {
	t.Helper()
	hostPub, hostPriv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	originPub, originPriv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ev := &Event{
		CommunityID:  "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
		Seq:          42,
		Type:         "message.created",
		Actor:        "bob@server-b.example",
		OriginServer: "server-b.example",
		OriginEpoch:  "ep_01JCKZ8Q4M2X9R7T3V5W6Y8BEV",
		OriginSeq:    57,
		CreatedAt:    "2026-12-17T12:00:00.000Z",
		Payload: json.RawMessage(`{
			"content":"Hello from Server B!",
			"reply_to":null,
			"attachments":[],
			"mentions":[],
			"mention_roles":[],
			"mention_everyone":false
		}`),
	}
	ch := "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F"
	ev.ChannelID = &ch
	if err := SetPayloadHash(ev); err != nil {
		t.Fatal(err)
	}
	if err := SignOrigin(ev, "key_origin", originPriv); err != nil {
		t.Fatal(err)
	}
	ev.EventID = "evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H"
	if err := SignAuthority(ev, "server-a.example", "key_host", hostPriv); err != nil {
		t.Fatal(err)
	}
	return ev, hostPub, originPub
}

func TestPayloadHashMatchesSpecExample(t *testing.T) {
	ev, _, _ := testEvent(t)
	const want = "efc64cfb2c808b0497714116b1e7bd676f3d6b8739cf41c4364d41451e6c2648"
	if ev.PayloadSHA256 != want {
		t.Fatalf("payload hash = %s, want %s", ev.PayloadSHA256, want)
	}
}

func TestVerifyAndRedaction(t *testing.T) {
	ev, hostPub, originPub := testEvent(t)
	if err := Verify(ev, "server-a.example", hostPub, originPub); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	// Redaction must keep all signatures verifiable.
	ev.Redact()
	if !IsRedacted(ev.Payload) {
		t.Fatal("payload is not redaction marker")
	}
	if err := Verify(ev, "server-a.example", hostPub, originPub); err != nil {
		t.Fatalf("redacted event failed verification: %v", err)
	}
}

func TestTamperingRejected(t *testing.T) {
	ev, hostPub, originPub := testEvent(t)
	ev.Payload = json.RawMessage(`{"content":"Tampered","reply_to":null,"attachments":[],"mentions":[],"mention_roles":[],"mention_everyone":false}`)
	if err := Verify(ev, "server-a.example", hostPub, originPub); err == nil {
		t.Fatal("tampered payload accepted")
	}

	ev2, hostPub2, originPub2 := testEvent(t)
	ev2.Seq++
	if err := Verify(ev2, "server-a.example", hostPub2, originPub2); err == nil {
		t.Fatal("tampered seq accepted")
	}

	ev3, hostPub3, originPub3 := testEvent(t)
	ev3.OriginServer = "server-c.example"
	if err := Verify(ev3, "server-a.example", hostPub3, originPub3); err == nil {
		t.Fatal("tampered origin_server accepted")
	}

	ev4, hostPub4, originPub4 := testEvent(t)
	if err := Verify(ev4, "server-x.example", hostPub4, originPub4); err == nil {
		t.Fatal("wrong authority host accepted")
	}
}

func TestActorSignature(t *testing.T) {
	ev, hostPub, _ := testEvent(t)
	actorPub, actorPriv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := SignActor(ev, "ikey_user", actorPriv); err != nil {
		t.Fatal(err)
	}
	// actor_signature is part of the authority core, so attaching it after
	// authority signing invalidates the authority signature.
	if err := VerifyAuthority(ev, "server-a.example", hostPub); err == nil {
		t.Fatal("authority signature should be invalid after actor_signature was added")
	}
	// Actor signature itself verifies against the actor core.
	if err := VerifyActor(ev, actorPub); err != nil {
		t.Fatalf("actor signature failed: %v", err)
	}

	// Proper order: actor signature before authority signature.
	ev2, hostPub2, originPub2 := testEventWithActor(t, actorPriv)
	if err := Verify(ev2, "server-a.example", hostPub2, originPub2); err != nil {
		t.Fatalf("verify with actor signature failed: %v", err)
	}
	if err := VerifyActor(ev2, actorPub); err != nil {
		t.Fatalf("verify actor failed: %v", err)
	}
}

func testEventWithActor(t *testing.T, actorPriv ed25519.PrivateKey) (*Event, ed25519.PublicKey, ed25519.PublicKey) {
	t.Helper()
	hostPub, hostPriv, _ := signing.GenerateKey()
	originPub, originPriv, _ := signing.GenerateKey()
	ev := &Event{
		EventID:      "evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H",
		CommunityID:  "com_01JCKZ8Q4M2X9R7T3V5W6Y8B3E",
		Seq:          43,
		Type:         "message.edited",
		Actor:        "bob@server-b.example",
		OriginServer: "server-b.example",
		OriginEpoch:  "ep_01JCKZ8Q4M2X9R7T3V5W6Y8BEV",
		OriginSeq:    58,
		CreatedAt:    "2026-12-17T12:00:01.000Z",
		Payload:      json.RawMessage(`{"target_event_id":"evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H","content":"edited"}`),
	}
	ch := "chn_01JCKZ8Q4M2X9R7T3V5W6Y8B4F"
	ev.ChannelID = &ch
	if err := SetPayloadHash(ev); err != nil {
		t.Fatal(err)
	}
	if err := SignOrigin(ev, "key_origin", originPriv); err != nil {
		t.Fatal(err)
	}
	if err := SignActor(ev, "ikey_user", actorPriv); err != nil {
		t.Fatal(err)
	}
	if err := SignAuthority(ev, "server-a.example", "key_host", hostPriv); err != nil {
		t.Fatal(err)
	}
	return ev, hostPub, originPub
}

func TestIsRedactedStrictness(t *testing.T) {
	if !IsRedacted(json.RawMessage(`{ "redacted" : true }`)) {
		t.Fatal("spacing variant should canonicalize to redaction marker")
	}
	if IsRedacted(json.RawMessage(`{"redacted":true,"extra":1}`)) {
		t.Fatal("extra fields must not count as redaction marker")
	}
	if IsRedacted(json.RawMessage(`{"redacted":false}`)) {
		t.Fatal("redacted:false must not count as redaction marker")
	}
}

func TestEmptyPayloadRejected(t *testing.T) {
	if _, err := PayloadHash(nil); err == nil {
		t.Fatal("empty payload accepted")
	}
}

// Ensure Event JSON round-trips keys used in signed cores.
func TestEventJSONRoundTrip(t *testing.T) {
	ev, _, _ := testEvent(t)
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var back Event
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.EventID != ev.EventID || back.PayloadSHA256 != ev.PayloadSHA256 || len(back.Signatures) != 1 {
		t.Fatalf("round trip mismatch: %+v", back)
	}
	// sanity: hash string is 64 hex chars
	if _, err := hex.DecodeString(back.PayloadSHA256); err != nil || len(back.PayloadSHA256) != 64 {
		t.Fatalf("bad hash encoding: %q", back.PayloadSHA256)
	}
}
