package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func publishE2EEKeys(t *testing.T, srv *fedServer, token, deviceID, localpart string, oneTime int, lastResort bool) (devicePubB64, deviceKeyID string) {
	t.Helper()
	base := srv.url
	userHandle := localpart + "@" + srv.name
	idPub, idPriv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	devPub, _, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ikeyID := ulid.New("ikey")
	createdAt := "2026-12-17T00:00:00.000Z"
	coreObj := map[string]any{
		"kind": "linoa.identity_key.v1", "handle": userHandle, "key_id": ikeyID,
		"public_key": signing.PublicKeyToBase64(idPub), "created_at": createdAt,
	}
	canon, err := jcs.Canonicalize(coreObj)
	if err != nil {
		t.Fatal(err)
	}
	proof := signing.SignRaw(idPriv, canon)
	resp, out := doReq(t, "PUT", base+"/api/v1/users/@me/identity-key", token, map[string]any{
		"identity_key": map[string]any{"key_id": ikeyID, "alg": "ed25519", "public_key": signing.PublicKeyToBase64(idPub), "created_at": createdAt},
		"proof":        map[string]any{"alg": "ed25519", "value": proof},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put identity key: %d %v", resp.StatusCode, out)
	}
	devicePubB64 = signing.PublicKeyToBase64(devPub)
	resp, out = doReq(t, "PUT", base+"/api/v1/devices/"+deviceID+"/key", token, map[string]any{"identity_key": devicePubB64})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put device key: %d %v", resp.StatusCode, out)
	}
	deviceKeyID = out["device_key_id"].(string)
	if len(deviceKeyID) < 5 || deviceKeyID[:5] != "dkey_" {
		t.Fatalf("device_key_id = %q", deviceKeyID)
	}
	stmtCore := map[string]any{
		"kind": "linoa.device_cert.v1", "handle": userHandle, "device_id": deviceID,
		"device_key_id": deviceKeyID, "identity_key": devicePubB64, "created_at": createdAt,
	}
	stmtCanon, err := jcs.Canonicalize(stmtCore)
	if err != nil {
		t.Fatal(err)
	}
	cert := map[string]any{
		"statement": stmtCore,
		"signature": map[string]any{"key_id": ikeyID, "alg": "ed25519", "value": signing.SignRaw(idPriv, stmtCanon)},
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/devices/"+deviceID+"/certificate", token, map[string]any{"identity_cert": cert})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("put device cert: %d %v", resp.StatusCode, out)
	}
	pkgs := make([]string, 0, oneTime)
	for i := 0; i < oneTime; i++ {
		pkgs = append(pkgs, signing.Encode([]byte(fmt.Sprintf("kp-%s-%d", localpart, i))))
	}
	body := map[string]any{"key_packages": pkgs}
	if lastResort {
		body["last_resort_key_package"] = signing.Encode([]byte("lr-" + localpart))
	}
	resp, out = doReq(t, "PUT", base+"/api/v1/devices/"+deviceID+"/key-packages", token, body)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("put key packages: %d %v", resp.StatusCode, out)
	}
	return devicePubB64, deviceKeyID
}

func pullMailbox(t *testing.T, base, token, since string) (envs []map[string]any, next string) {
	t.Helper()
	u := base + "/api/v1/e2ee/envelopes?limit=100"
	if since != "" {
		u += "&since=" + url.QueryEscape(since)
	}
	resp, out := doReq(t, "GET", u, token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pull envelopes: %d %v", resp.StatusCode, out)
	}
	for _, raw := range out["envelopes"].([]any) {
		envs = append(envs, raw.(map[string]any))
	}
	next, _ = out["next_cursor"].(string)
	return envs, next
}

func envByID(envs []map[string]any, id string) map[string]any {
	for _, e := range envs {
		if e["envelope_id"] == id {
			return e
		}
	}
	return nil
}

func TestE2EEIdentityAndKeyPackages(t *testing.T) {
	A := startFedServer(t)
	alice, _, aliceDev := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, A.url, "bob")
	aliceHandle := "alice@" + A.name

	// Descriptor advertises E2EE/MLS.
	descResp, err := http.Get(A.url + "/.well-known/linoa")
	if err != nil {
		t.Fatal(err)
	}
	var desc map[string]any
	_ = json.NewDecoder(descResp.Body).Decode(&desc)
	descResp.Body.Close()
	e2ee, _ := desc["e2ee"].(map[string]any)
	if e2ee == nil || e2ee["protocol"] != "mls" {
		t.Fatalf("descriptor missing e2ee.mls: %v", desc)
	}
	features, _ := desc["protocol"].(map[string]any)["features"].([]any)
	hasMLS := false
	for _, f := range features {
		if f == "e2ee.mls" {
			hasMLS = true
		}
	}
	if !hasMLS {
		t.Fatalf("descriptor missing e2ee.mls feature: %v", features)
	}

	devPub, devKeyID := publishE2EEKeys(t, A, alice, aliceDev, "alice", 2, true)

	// Device listing is side-effect free and includes certificate/key metadata.
	for i := 0; i < 2; i++ {
		resp, out := doReq(t, "GET", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle), bob, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list e2ee devices: %d %v", resp.StatusCode, out)
		}
		devs := out["devices"].([]any)
		if len(devs) != 1 {
			t.Fatalf("expected 1 device, got %v", devs)
		}
		d := devs[0].(map[string]any)
		if d["device_id"] != aliceDev || d["identity_key"] != devPub || d["device_key_id"] != devKeyID ||
			d["key_package_count"].(float64) != 2 || d["last_resort_available"] != true || d["identity_cert"] == nil {
			t.Fatalf("unexpected e2ee device record: %v", d)
		}
	}

	// Claim one package, retry the same claim_id: identical response, no extra consumption.
	claimID := ulid.New("clm")
	body := map[string]any{"device_id": aliceDev, "count": 1, "claim_id": claimID}
	resp, first := doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("claim 1: %d %v", resp.StatusCode, first)
	}
	if len(first["key_packages"].([]any)) != 1 || first["last_resort"] != false {
		t.Fatalf("claim 1 body: %v", first)
	}
	resp, second := doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, body)
	if resp.StatusCode != http.StatusOK || second["key_packages"].([]any)[0] != first["key_packages"].([]any)[0] {
		t.Fatalf("idempotent claim retry mismatch: %d %v", resp.StatusCode, second)
	}
	// Claim remaining one-time package.
	resp, third := doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, map[string]any{
		"device_id": aliceDev, "count": 5, "claim_id": ulid.New("clm"),
	})
	if resp.StatusCode != http.StatusOK || len(third["key_packages"].([]any)) != 1 || third["last_resort"] != false {
		t.Fatalf("claim remaining: %d %v", resp.StatusCode, third)
	}
	if third["key_packages"].([]any)[0] == first["key_packages"].([]any)[0] {
		t.Fatalf("one-time package returned twice")
	}
	// Fall back to last-resort package (reusable).
	resp, lr1 := doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, map[string]any{
		"device_id": aliceDev, "count": 1, "claim_id": ulid.New("clm"),
	})
	if resp.StatusCode != http.StatusOK || lr1["last_resort"] != true || len(lr1["key_packages"].([]any)) != 1 {
		t.Fatalf("last resort claim: %d %v", resp.StatusCode, lr1)
	}
	resp, lr2 := doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, map[string]any{
		"device_id": aliceDev, "count": 1, "claim_id": ulid.New("clm"),
	})
	if resp.StatusCode != http.StatusOK || lr2["key_packages"].([]any)[0] != lr1["key_packages"].([]any)[0] || lr2["last_resort"] != true {
		t.Fatalf("last resort reuse: %d %v", resp.StatusCode, lr2)
	}

	// Unknown device yields key_packages_unavailable.
	resp, out := doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, map[string]any{
		"device_id": ulid.New("dev"), "count": 1, "claim_id": ulid.New("clm"),
	})
	if resp.StatusCode != http.StatusNotFound || out["error"].(map[string]any)["code"] != "key_packages_unavailable" {
		t.Fatalf("unknown device claim: %d %v", resp.StatusCode, out)
	}

	// Claim rate limiting returns 429 rate_limited once the per-source budget is exhausted.
	gotRateLimited := false
	for i := 0; i < 8; i++ {
		resp, out = doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(aliceHandle)+"/key-packages/claim", bob, map[string]any{
			"device_id": ulid.New("dev"), "count": 1, "claim_id": ulid.New("clm"),
		})
		if resp.StatusCode == http.StatusTooManyRequests && out["error"].(map[string]any)["code"] == "rate_limited" {
			gotRateLimited = true
			break
		}
	}
	if !gotRateLimited {
		t.Fatalf("expected claim rate limiting (429 rate_limited)")
	}

	// Device revocation removes KeyPackages and certificate.
	resp, _ = doReq(t, "DELETE", A.url+"/api/v1/devices/"+aliceDev, alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke device status %d", resp.StatusCode)
	}
	// (alice's session is revoked too; inspect via store)
	dev, err := A.st.GetDevice(t.Context(), aliceDev)
	if err != nil || dev.RevokedAt == nil || dev.IdentityCertJSON != nil {
		t.Fatalf("device not cleaned on revoke: %+v err=%v", dev, err)
	}
}

func TestE2EEFederatedDMs(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	C := startFedServer(t)
	alice, _, aliceDev := registerUser(t, A.url, "alice")
	bob, _, bobDev := registerUser(t, B.url, "bob")
	carol, _, carolDev := registerUser(t, C.url, "carol")
	aliceHandle := "alice@" + A.name
	bobHandle := "bob@" + B.name
	carolHandle := "carol@" + C.name

	publishE2EEKeys(t, A, alice, aliceDev, "alice", 3, true)
	publishE2EEKeys(t, B, bob, bobDev, "bob", 3, true)
	publishE2EEKeys(t, C, carol, carolDev, "carol", 3, true)

	// Alice discovers Bob's devices across federation and claims a KeyPackage from B via A.
	resp, out := doReq(t, "GET", A.url+"/api/v1/e2ee/users/"+url.PathEscape(bobHandle), alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote e2ee device list: %d %v", resp.StatusCode, out)
	}
	if out["user"] != bobHandle || len(out["devices"].([]any)) != 1 {
		t.Fatalf("remote device list body: %v", out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/e2ee/users/"+url.PathEscape(bobHandle)+"/key-packages/claim", alice, map[string]any{
		"device_id": bobDev, "count": 1,
	})
	if resp.StatusCode != http.StatusOK || len(out["key_packages"].([]any)) != 1 || out["device_id"] != bobDev {
		t.Fatalf("remote claim: %d %v", resp.StatusCode, out)
	}
	// B's count dropped by one.
	devs, err := B.st.ListE2EEDevices(t.Context(), mustUserID(t, B, "bob"))
	if err != nil || devs[0].KeyPackageCount != 2 {
		t.Fatalf("bob key package count after remote claim: %+v err=%v", devs, err)
	}

	// Alice creates the conversation (sequencer = A) and sends an envelope to Bob and Carol.
	convID := ulid.New("dm")
	cipher1 := signing.Encode([]byte("ciphertext-alice-1"))
	body1 := map[string]any{
		"conversation_id": convID, "sequencer": A.name, "sender_device_id": aliceDev,
		"recipients": []string{bobHandle, carolHandle}, "epoch": 0, "content_type": "application/mls", "ciphertext": cipher1,
	}
	key1 := "e2ee-env-key-alice-0001"
	resp, out = doReqKey(t, "POST", A.url+"/api/v1/e2ee/envelopes", alice, body1, key1)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("alice send envelope: %d %v", resp.StatusCode, out)
	}
	envID1 := out["envelope_id"].(string)
	if out["envelope_seq"].(float64) != 1 || out["sequencer"] != A.name || envID1[:4] != "env_" {
		t.Fatalf("alice send ack: %v", out)
	}
	// Same idempotency key replays the same envelope id and seq.
	resp, out = doReqKey(t, "POST", A.url+"/api/v1/e2ee/envelopes", alice, body1, key1)
	if resp.StatusCode != http.StatusAccepted || out["envelope_id"] != envID1 || out["envelope_seq"].(float64) != 1 {
		t.Fatalf("idempotent resend mismatch: %d %v", resp.StatusCode, out)
	}

	waitFor(t, 5*time.Second, "B receives alice envelope", func() bool {
		envs, _ := pullMailbox(t, B.url, bob, "")
		return envByID(envs, envID1) != nil
	})
	waitFor(t, 5*time.Second, "C receives alice envelope", func() bool {
		envs, _ := pullMailbox(t, C.url, carol, "")
		return envByID(envs, envID1) != nil
	})
	envs, _ := pullMailbox(t, B.url, bob, "")
	got1 := envByID(envs, envID1)
	if got1["ciphertext"] != cipher1 || got1["envelope_seq"].(float64) != 1 || got1["sender"] != aliceHandle {
		t.Fatalf("bob received envelope: %v", got1)
	}
	if recips := got1["recipients"].([]any); len(recips) != 1 || recips[0] != bobHandle {
		t.Fatalf("recipients not filtered for B: %v", got1["recipients"])
	}
	envsC, _ := pullMailbox(t, C.url, carol, "")
	gotC := envByID(envsC, envID1)
	if recips := gotC["recipients"].([]any); len(recips) != 1 || recips[0] != carolHandle {
		t.Fatalf("recipients not filtered for C: %v", gotC["recipients"])
	}

	// Bob replies through B; B forwards to sequencer A, which sequences and delivers to A (Alice) and C (Carol).
	cipher2 := signing.Encode([]byte("ciphertext-bob-2"))
	resp, out = doReqKey(t, "POST", B.url+"/api/v1/e2ee/envelopes", bob, map[string]any{
		"conversation_id": convID, "sequencer": A.name, "sender_device_id": bobDev,
		"recipients": []string{aliceHandle}, "epoch": 0, "content_type": "application/mls", "ciphertext": cipher2,
	}, "e2ee-env-key-bob-000001")
	if resp.StatusCode != http.StatusAccepted || out["sequencer"] != A.name {
		t.Fatalf("bob send via B: %d %v", resp.StatusCode, out)
	}
	envID2 := out["envelope_id"].(string)
	if out["envelope_seq"].(float64) != 2 {
		t.Fatalf("bob envelope_seq = %v", out["envelope_seq"])
	}
	waitFor(t, 5*time.Second, "alice receives bob envelope", func() bool {
		envs, _ := pullMailbox(t, A.url, alice, "")
		return envByID(envs, envID2) != nil
	})
	envsA, _ := pullMailbox(t, A.url, alice, "")
	if e := envByID(envsA, envID2); e == nil || e["sender"] != bobHandle || e["ciphertext"] != cipher2 {
		t.Fatalf("alice received bob envelope: %v", e)
	}

	// Cursor pagination: limit not supported in helper; use raw requests with limit=1.
	rawResp, rawOut := doReq(t, "GET", A.url+"/api/v1/e2ee/envelopes?limit=1", alice, nil)
	if rawResp.StatusCode != http.StatusOK || len(rawOut["envelopes"].([]any)) != 1 {
		t.Fatalf("paged pull: %d %v", rawResp.StatusCode, rawOut)
	}
	cur := rawOut["next_cursor"].(string)
	rawResp, rawOut = doReq(t, "GET", A.url+"/api/v1/e2ee/envelopes?limit=1&since="+url.QueryEscape(cur), alice, nil)
	if rawResp.StatusCode != http.StatusOK || len(rawOut["envelopes"].([]any)) != 0 {
		t.Fatalf("paged pull after cursor: %d %v", rawResp.StatusCode, rawOut)
	}

	// --- DM consent: Bob switches to dm_policy=requests. Carol is unknown to Bob's home. ---
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/users/@me", bob, map[string]any{"dm_policy": "requests"})
	if resp.StatusCode != http.StatusOK || out["dm_policy"] != "requests" {
		t.Fatalf("set dm_policy: %d %v", resp.StatusCode, out)
	}
	conv2 := ulid.New("dm")
	carolSend := func(seqLabel string) (string, int) {
		t.Helper()
		cipher := signing.Encode([]byte("ciphertext-carol-" + seqLabel))
		r, o := doReqKey(t, "POST", C.url+"/api/v1/e2ee/envelopes", carol, map[string]any{
			"conversation_id": conv2, "sequencer": C.name, "sender_device_id": carolDev,
			"recipients": []string{bobHandle}, "epoch": 0, "content_type": "application/mls", "ciphertext": cipher,
		}, "e2ee-env-key-carol-"+seqLabel+"-0001")
		if r.StatusCode != http.StatusAccepted {
			t.Fatalf("carol send %s: %d %v", seqLabel, r.StatusCode, o)
		}
		return o["envelope_id"].(string), int(o["envelope_seq"].(float64))
	}
	reqEnvID1, seq1 := carolSend("req1")
	if seq1 != 1 {
		t.Fatalf("conv2 seq1 = %d", seq1)
	}
	waitFor(t, 5*time.Second, "bob has quarantined request", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/e2ee/requests", bob, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["requests"].([]any) {
			req := raw.(map[string]any)
			if req["handle"] == carolHandle && req["sender_server"] == C.name && req["envelope_count"].(float64) == 1 {
				return true
			}
		}
		return false
	})
	// Quarantined envelope is not in the mailbox.
	envs, _ = pullMailbox(t, B.url, bob, "")
	if envByID(envs, reqEnvID1) != nil {
		t.Fatalf("quarantined envelope leaked into mailbox")
	}
	// Accept the request: moved to mailbox and sender allowlisted.
	resp, _ = doReq(t, "POST", B.url+"/api/v1/e2ee/requests/"+url.PathEscape(carolHandle)+"/accept", bob, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("accept request status %d", resp.StatusCode)
	}
	envs, _ = pullMailbox(t, B.url, bob, "")
	if envByID(envs, reqEnvID1) == nil {
		t.Fatalf("accepted envelope not in mailbox")
	}
	// Next envelope from allowlisted Carol goes straight to the mailbox.
	reqEnvID2, seq2 := carolSend("req2")
	if seq2 != 2 {
		t.Fatalf("conv2 seq2 = %d", seq2)
	}
	waitFor(t, 5*time.Second, "bob receives allowlisted envelope", func() bool {
		envs, _ := pullMailbox(t, B.url, bob, "")
		return envByID(envs, reqEnvID2) != nil
	})
	rq, rqOut := doReq(t, "GET", B.url+"/api/v1/e2ee/requests", bob, nil)
	if rq.StatusCode != http.StatusOK || len(rqOut["requests"].([]any)) != 0 {
		t.Fatalf("requests should be empty after accept: %d %v", rq.StatusCode, rqOut)
	}

	// Block Carol: delivery is rejected (403 dm_blocked → permanently failed at sequencer C).
	resp, _ = doReq(t, "POST", B.url+"/api/v1/e2ee/peers/"+url.PathEscape(carolHandle)+"/block", bob, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("block peer status %d", resp.StatusCode)
	}
	blockedEnvID, seq3 := carolSend("blocked")
	if seq3 != 3 {
		t.Fatalf("conv2 seq3 = %d", seq3)
	}
	waitFor(t, 5*time.Second, "blocked delivery marked failed on C", func() bool {
		var status string
		err := C.st.DB().QueryRow(`SELECT status FROM e2ee_deliveries WHERE envelope_id = ? AND destination = ?`, blockedEnvID, B.name).Scan(&status)
		return err == nil && status == "failed"
	})
	envs, _ = pullMailbox(t, B.url, bob, "")
	if envByID(envs, blockedEnvID) != nil {
		t.Fatalf("blocked envelope reached mailbox")
	}

	// Unblock: subsequent envelopes are delivered again.
	resp, _ = doReq(t, "DELETE", B.url+"/api/v1/e2ee/peers/"+url.PathEscape(carolHandle)+"/block", bob, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unblock peer status %d", resp.StatusCode)
	}
	unblockedEnvID, seq4 := carolSend("unblocked")
	if seq4 != 4 {
		t.Fatalf("conv2 seq4 = %d", seq4)
	}
	waitFor(t, 5*time.Second, "bob receives unblocked envelope", func() bool {
		envs, _ := pullMailbox(t, B.url, bob, "")
		return envByID(envs, unblockedEnvID) != nil
	})

	// Acknowledgement by Bob's only active device removes the envelope from the mailbox.
	resp, out = doReq(t, "POST", B.url+"/api/v1/e2ee/envelopes/ack", bob, map[string]any{"envelope_ids": []string{envID1}})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("ack envelope: %d %v", resp.StatusCode, out)
	}
	envs, _ = pullMailbox(t, B.url, bob, "")
	if envByID(envs, envID1) != nil {
		t.Fatalf("acked envelope still present in mailbox")
	}
	if envByID(envs, reqEnvID1) == nil || envByID(envs, unblockedEnvID) == nil {
		t.Fatalf("ack removed unrelated envelopes")
	}
}

func mustUserID(t *testing.T, srv *fedServer, localpart string) string {
	t.Helper()
	u, err := srv.st.GetUserByLocalpart(t.Context(), localpart)
	if err != nil {
		t.Fatal(err)
	}
	return u.UserID
}
