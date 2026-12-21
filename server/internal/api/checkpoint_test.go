package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestCommunityCheckpointsAndEquivocation(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	carol, _, _ := registerUser(t, B.url, "carol")

	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Checkpoints", "localpart": "checkpoints", "join_policy": "open", "visibility": "public",
	})
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!checkpoints@"+A.name), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob remote join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "before checkpoint"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("message: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 3*time.Second, "replica event on B", func() bool {
		var n int
		_ = B.st.DB().QueryRow(`SELECT COUNT(*) FROM events WHERE community_id = ? AND type = 'message.created'`, communityID).Scan(&n)
		return n > 0
	})

	// Host signs a checkpoint and the member can read it.
	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+communityID+"/checkpoint", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host checkpoint: %d %v", resp.StatusCode, out)
	}
	cp := out["checkpoint"].(map[string]any)
	if cp["signer"] != A.name || cp["seq"].(float64) < 1 || len(cp["event_hash"].(string)) != 64 || cp["signature"] == "" {
		t.Fatalf("unexpected host checkpoint: %v", cp)
	}
	seq := uint64(cp["seq"].(float64))
	origEventID := cp["event_id"].(string)
	origHash := cp["event_hash"].(string)

	// Participant sync fetches and records the host checkpoint.
	resp, out = doReq(t, "POST", B.url+"/api/v1/server/checkpoints/sync", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync: %d %v", resp.StatusCode, out)
	}
	if len(out["proofs"].([]any)) != 0 {
		t.Fatalf("unexpected proofs before equivocation: %v", out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/checkpoint", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member checkpoint on B: %d %v", resp.StatusCode, out)
	}
	cpB := out["checkpoint"].(map[string]any)
	if cpB["signer"] != A.name || cpB["event_id"] != origEventID || cpB["event_hash"] != origHash {
		t.Fatalf("participant checkpoint mismatch: %v", cpB)
	}
	// Non-admins cannot list server-wide proofs or trigger sync.
	resp, _ = doReq(t, "GET", B.url+"/api/v1/server/equivocation", carol, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin equivocation list status=%d", resp.StatusCode)
	}
	resp, _ = doReq(t, "POST", B.url+"/api/v1/server/checkpoints/sync", carol, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin sync status=%d", resp.StatusCode)
	}

	// Simulate a host presenting a different event at the same seq to a participant.
	if _, err := A.st.DB().Exec(`UPDATE events SET created_at = ? WHERE community_id = ? AND seq = ?`,
		"2099-01-01T00:00:00.000Z", communityID, seq); err != nil {
		t.Fatal(err)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/server/checkpoints/sync", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync after fork: %d %v", resp.StatusCode, out)
	}
	proofs := out["proofs"].([]any)
	if len(proofs) == 0 {
		t.Fatalf("expected equivocation proof, got %v", out)
	}
	proof := proofs[0].(map[string]any)
	if proof["community_id"] != communityID || proof["host"] != A.name || uint64(proof["seq"].(float64)) != seq ||
		proof["event_hash_a"] == proof["event_hash_b"] {
		t.Fatalf("unexpected proof: %v", proof)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/server/equivocation", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["proofs"].([]any)) == 0 {
		t.Fatalf("admin equivocation list: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/equivocation", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["proofs"].([]any)) == 0 {
		t.Fatalf("community equivocation list: %d %v", resp.StatusCode, out)
	}
	// A non-member cannot read the community proof list.
	outsider, _, _ := registerUser(t, B.url, "outsider")
	resp, _ = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/equivocation", outsider, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member equivocation list status=%d", resp.StatusCode)
	}
}
