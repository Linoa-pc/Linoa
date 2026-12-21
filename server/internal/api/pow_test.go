package api

import (
	"crypto/sha256"
	"net/http"
	"strconv"
	"testing"
)

func solvePowTest(t *testing.T, challenge string, difficulty int) string {
	t.Helper()
	for nonce := 0; ; nonce++ {
		sum := sha256.Sum256([]byte(challenge + ":" + strconv.Itoa(nonce)))
		if hasLeadingZeroBits(sum[:], difficulty) {
			return strconv.Itoa(nonce)
		}
		if nonce > 1<<24 {
			t.Fatal("could not solve proof-of-work challenge")
		}
	}
}

func TestRegistrationProofOfWork(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")

	resp, out := doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{"pow_enabled": true})
	if resp.StatusCode != http.StatusOK || out["pow_enabled"] != true {
		t.Fatalf("enable pow: %d %v", resp.StatusCode, out)
	}
	resp, desc := doReq(t, "GET", base+"/.well-known/linoa", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("descriptor: %d", resp.StatusCode)
	}
	reg, _ := desc["registration"].(map[string]any)
	if reg == nil || reg["proof_of_work_required"] != true || reg["proof_of_work_difficulty"].(float64) != 18 {
		t.Fatalf("descriptor registration missing pow: %v", desc["registration"])
	}

	// Missing proof-of-work is rejected.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "bob", "password": testPassword, "display_name": "Bob",
	})
	if resp.StatusCode != http.StatusBadRequest || errCode(out) != "pow_required" {
		t.Fatalf("register without pow: %d %v", resp.StatusCode, out)
	}

	// Challenge solve + register succeeds, and the challenge is single-use.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/pow/challenge", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pow challenge: %d %v", resp.StatusCode, out)
	}
	challengeID := out["challenge_id"].(string)
	challenge := out["challenge"].(string)
	difficulty := int(out["difficulty"].(float64))
	nonce := solvePowTest(t, challenge, difficulty)
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "bob", "password": testPassword, "display_name": "Bob",
		"pow": map[string]any{"challenge_id": challengeID, "nonce": nonce},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register with pow: %d %v", resp.StatusCode, out)
	}
	// Reusing the same solved challenge fails.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "carol", "password": testPassword, "display_name": "Carol",
		"pow": map[string]any{"challenge_id": challengeID, "nonce": nonce},
	})
	if resp.StatusCode != http.StatusBadRequest || errCode(out) != "pow_invalid" {
		t.Fatalf("reused pow: %d %v", resp.StatusCode, out)
	}

	// Wrong nonce fails and burns the challenge.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/pow/challenge", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pow challenge 2: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "carol", "password": testPassword, "display_name": "Carol",
		"pow": map[string]any{"challenge_id": out["challenge_id"], "nonce": "definitely-wrong"},
	})
	if resp.StatusCode != http.StatusBadRequest || errCode(out) != "pow_invalid" {
		t.Fatalf("wrong pow nonce: %d %v", resp.StatusCode, out)
	}

	// Disabling pow allows registration without a challenge again.
	resp, out = doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{"pow_enabled": false})
	if resp.StatusCode != http.StatusOK || out["pow_enabled"] != false {
		t.Fatalf("disable pow: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "carol", "password": testPassword, "display_name": "Carol",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register after disabling pow: %d %v", resp.StatusCode, out)
	}
}
