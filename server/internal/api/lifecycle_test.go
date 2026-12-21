package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

func TestCommunityOwnershipTransferAndDeletion(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	_, _, _ = registerUser(t, base, "carol")

	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Squad", "join_policy": "open", "visibility": "public",
	})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join status %d", resp.StatusCode)
	}

	// Non-owner cannot transfer.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/transfer-ownership", bob, map[string]any{"new_owner": "bob@server-a.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-owner transfer status %d", resp.StatusCode)
	}
	// Target must be an active member.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/transfer-ownership", alice, map[string]any{"new_owner": "carol@server-a.example"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("transfer to non-member status %d", resp.StatusCode)
	}
	// Cannot transfer to self.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/transfer-ownership", alice, map[string]any{"new_owner": "alice@server-a.example"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("transfer to self status %d", resp.StatusCode)
	}

	// Successful transfer to Bob.
	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/transfer-ownership", alice, map[string]any{"new_owner": "bob@server-a.example"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("transfer: %d %v", resp.StatusCode, out)
	}
	ev := eventFrom(t, out)
	if ev.Type != "community.updated" {
		t.Fatalf("transfer event type %q", ev.Type)
	}
	var payload struct {
		Changes struct {
			Owner string `json:"owner"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(ev.Payload, &payload); err != nil || payload.Changes.Owner != "bob@server-a.example" {
		t.Fatalf("transfer payload: %s", ev.Payload)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+communityID, alice, nil)
	if resp.StatusCode != http.StatusOK || out["community"].(map[string]any)["owner"] != "bob@server-a.example" {
		t.Fatalf("community owner after transfer: %d %v", resp.StatusCode, out)
	}

	// Previous owner lost management rights; new owner gained them.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, alice, map[string]any{"name": "Alice again"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("old owner patch status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "PATCH", base+"/api/v1/communities/"+communityID, bob, map[string]any{"name": "Bob's Squad"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new owner patch: %d %v", resp.StatusCode, out)
	}

	// Only the owner can delete.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID, alice, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("old owner delete status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "DELETE", base+"/api/v1/communities/"+communityID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner delete: %d %v", resp.StatusCode, out)
	}
	if del := eventFrom(t, out); del.Type != "community.deleted" {
		t.Fatalf("delete event type %q", del.Type)
	}

	// Community and its resources are gone.
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+communityID, bob, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted community get status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages", bob, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted channel messages status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 0 {
		t.Fatalf("communities after delete: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/discover/communities", "", nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 0 {
		t.Fatalf("discover after delete: %d %v", resp.StatusCode, out)
	}

	// Alice no longer owns a community, so she can delete her account now.
	resp, out = doReq(t, "DELETE", base+"/api/v1/users/@me", alice, map[string]any{"password": testPassword})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("alice account deletion after transfer: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/users/"+url.PathEscape("alice@server-a.example"), bob, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted alice profile status %d", resp.StatusCode)
	}
}
