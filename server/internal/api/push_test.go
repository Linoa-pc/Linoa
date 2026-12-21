package api

import (
	"net/http"
	"testing"
)

func TestPushSubscriptions(t *testing.T) {
	ts, _ := newTestAPIWithPub(t, "open")
	base := ts.URL
	alice, _, aliceDevice := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")

	resp, out := doReq(t, "GET", base+"/api/v1/push/key", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("push key status: %d %v", resp.StatusCode, out)
	}
	if _, ok := out["public_key"]; !ok {
		t.Fatalf("push key: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "POST", base+"/api/v1/push/subscriptions", alice, map[string]any{
		"device_id": aliceDevice,
		"provider":  "webpush",
		"endpoint":  "https://push.example.invalid/sub",
		"keys":      map[string]any{"p256dh": "p256dh-key", "auth": "auth-secret"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create push sub: %d %v", resp.StatusCode, out)
	}
	sub := out["subscription"].(map[string]any)
	subID, _ := sub["subscription_id"].(string)
	if subID == "" || sub["provider"] != "webpush" {
		t.Fatalf("unexpected subscription: %v", sub)
	}

	resp, out = doReq(t, "GET", base+"/api/v1/push/subscriptions", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["subscriptions"].([]any)) != 1 {
		t.Fatalf("list push subs: %d %v", resp.StatusCode, out)
	}

	// Another user cannot revoke Alice's subscription.
	resp, _ = doReq(t, "DELETE", base+"/api/v1/push/subscriptions/"+subID, bob, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("other user delete status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/push/subscriptions/"+subID, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete push sub status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/push/subscriptions", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["subscriptions"].([]any)) != 0 {
		t.Fatalf("list after delete: %d %v", resp.StatusCode, out)
	}

	// A device that does not belong to the caller is rejected.
	resp, _ = doReq(t, "POST", base+"/api/v1/push/subscriptions", bob, map[string]any{
		"device_id": aliceDevice,
		"provider":  "webpush",
		"endpoint":  "https://push.example.invalid/sub",
		"keys":      map[string]any{"p256dh": "k", "auth": "a"},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign device push sub status %d", resp.StatusCode)
	}
}

func TestUnifiedPushSubscription(t *testing.T) {
	ts, _ := newTestAPIWithPub(t, "open")
	base := ts.URL
	alice, _, aliceDevice := registerUser(t, base, "alice")

	resp, out := doReq(t, "POST", base+"/api/v1/push/subscriptions", alice, map[string]any{
		"device_id": aliceDevice,
		"provider":  "unifiedpush",
		"endpoint":  "https://ntfy.example.invalid/up/abc",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create unifiedpush sub: %d %v", resp.StatusCode, out)
	}
	if out["subscription"].(map[string]any)["provider"] != "unifiedpush" {
		t.Fatalf("unexpected provider: %v", out)
	}

	resp, out = doReq(t, "POST", base+"/api/v1/push/subscriptions", alice, map[string]any{
		"device_id": aliceDevice,
		"provider":  "unifiedpush",
		"endpoint":  "http://remote.example.invalid/up/abc",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected plain http remote endpoint rejected, got %d %v", resp.StatusCode, out)
	}
}
