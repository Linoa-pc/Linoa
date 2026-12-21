package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func rawReq(t *testing.T, method, rawURL, token, contentType string, body []byte) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, rawURL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		req.Header.Set("Linoa-Idempotency-Key", fmt.Sprintf("raw-key-%020d", testKeySeq.Add(1)))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func uploadAttachment(t *testing.T, base, token, filename, contentType string, data []byte) map[string]any {
	t.Helper()
	sha := sha256Hex(data)
	resp, out := doReq(t, "POST", base+"/api/v1/attachments", token, map[string]any{
		"filename": filename, "content_type": contentType, "size_bytes": len(data), "sha256": sha,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create attachment: %d %v", resp.StatusCode, out)
	}
	id := out["attachment_id"].(string)
	if !strings.HasPrefix(id, "att_") || out["upload_url"] != "/api/v1/attachments/"+id+"/content" {
		t.Fatalf("unexpected attachment upload response: %v", out)
	}
	upResp, raw := rawReq(t, "PUT", base+"/api/v1/attachments/"+id+"/content", token, contentType, data)
	if upResp.StatusCode != http.StatusNoContent {
		t.Fatalf("upload content: %d %s", upResp.StatusCode, raw)
	}
	return map[string]any{
		"attachment_id": id, "filename": filename, "content_type": contentType,
		"size_bytes": len(data), "sha256": sha,
	}
}

func TestIdempotencyKeys(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Idem", "join_policy": "open",
	})

	const key = "idem-key-000000000001"
	body := map[string]any{"content": "hello once"}
	resp, out1 := doReqKey(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, body, key)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first send: %d %v", resp.StatusCode, out1)
	}
	ev1 := eventFrom(t, out1)

	// Same key + same body replays the original response without a second event.
	resp, out2 := doReqKey(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, body, key)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("replay status: %d %v", resp.StatusCode, out2)
	}
	if eventFrom(t, out2).EventID != ev1.EventID {
		t.Fatalf("replay returned different event: %s vs %s", eventFrom(t, out2).EventID, ev1.EventID)
	}
	_, listed := doReq(t, "GET", base+"/api/v1/channels/"+channelID+"/messages?limit=100", alice, nil)
	count := 0
	for _, raw := range listed["events"].([]any) {
		if raw.(map[string]any)["type"] == "message.created" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 message, got %d", count)
	}

	// Same key + different body is a conflict.
	resp, out := doReqKey(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "different"}, key)
	if resp.StatusCode != http.StatusConflict || errCode(out) != "conflict" {
		t.Fatalf("conflicting body: %d %v", resp.StatusCode, out)
	}

	// Missing header is rejected on event-producing routes.
	req, _ := http.NewRequest("POST", base+"/api/v1/channels/"+channelID+"/messages", strings.NewReader(`{"content":"no key"}`))
	req.Header.Set("Authorization", "Bearer "+alice)
	req.Header.Set("Content-Type", "application/json")
	noKeyResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(noKeyResp.Body)
	noKeyResp.Body.Close()
	if noKeyResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "Linoa-Idempotency-Key") {
		t.Fatalf("missing key response: %d %s", noKeyResp.StatusCode, raw)
	}
	_ = communityID
}

func TestInvitesAndApprovalJoins(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	carol, _, _ := registerUser(t, base, "carol")

	// ---------- Invite-only community ----------
	invResp, invOut := doReq(t, "POST", base+"/api/v1/communities", alice, map[string]any{
		"name": "Invite Only", "join_policy": "invite",
	})
	if invResp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite community: %d %v", invResp.StatusCode, invOut)
	}
	invCommunityID := invOut["community"].(map[string]any)["community_id"].(string)

	resp, out := doReq(t, "POST", base+"/api/v1/communities/"+invCommunityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_required" {
		t.Fatalf("join without code: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+invCommunityID+"/invites", alice, map[string]any{"max_uses": 1})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite: %d %v", resp.StatusCode, out)
	}
	inv := out["invite"].(map[string]any)
	code := inv["code"].(string)
	if !strings.HasPrefix(inv["invite_id"].(string), "inv_") || len(code) < 20 || !strings.Contains(inv["url"].(string), "/invite/"+code) {
		t.Fatalf("invite shape: %v", inv)
	}

	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+invCommunityID+"/join", bob, map[string]any{"invite_code": "bogus"})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_invalid" {
		t.Fatalf("join bogus code: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+invCommunityID+"/join", bob, map[string]any{"invite_code": code})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("join with invite: %d %v", resp.StatusCode, out)
	}
	// max_uses=1 exhausted.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+invCommunityID+"/join", carol, map[string]any{"invite_code": code})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "invite_invalid" {
		t.Fatalf("exhausted invite: %d %v", resp.StatusCode, out)
	}

	// Invite resolution and listing / revocation.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+invCommunityID+"/invites", alice, map[string]any{
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create second invite: %d %v", resp.StatusCode, out)
	}
	inv2 := out["invite"].(map[string]any)
	code2 := inv2["code"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/invites/resolve", carol, map[string]any{"host": testServerName, "code": code2})
	if resp.StatusCode != http.StatusOK || out["invite_valid"] != true {
		t.Fatalf("resolve invite: %d %v", resp.StatusCode, out)
	}
	if out["community"].(map[string]any)["community_id"] != invCommunityID {
		t.Fatalf("resolve community mismatch: %v", out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/invites/resolve", carol, map[string]any{"host": "127.0.0.1:1", "code": code2})
	if resp.StatusCode != http.StatusServiceUnavailable || errCode(out) != "host_unavailable" {
		t.Fatalf("resolve unreachable host: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/invites/resolve", carol, map[string]any{"host": testServerName, "code": "nope"})
	if resp.StatusCode != http.StatusNotFound || errCode(out) != "invite_invalid" {
		t.Fatalf("resolve bad code: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+invCommunityID+"/invites", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["invites"].([]any)) != 2 {
		t.Fatalf("list invites: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+invCommunityID+"/invites", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-manager list invites status %d", resp.StatusCode)
	}
	resp, _ = doReq(t, "DELETE", base+"/api/v1/communities/"+invCommunityID+"/invites/"+inv2["invite_id"].(string), alice, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke invite status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/invites/resolve", carol, map[string]any{"host": testServerName, "code": code2})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("resolve revoked invite: %d %v", resp.StatusCode, out)
	}

	// ---------- Approval community ----------
	apResp, apOut := doReq(t, "POST", base+"/api/v1/communities", alice, map[string]any{
		"name": "Approval Only", "join_policy": "approval",
	})
	if apResp.StatusCode != http.StatusCreated {
		t.Fatalf("create approval community: %d %v", apResp.StatusCode, apOut)
	}
	apCommunityID := apOut["community"].(map[string]any)["community_id"].(string)

	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+apCommunityID+"/join", bob, map[string]any{"message": "let me in"})
	if resp.StatusCode != http.StatusAccepted || out["status"] != "pending" {
		t.Fatalf("approval join: %d %v", resp.StatusCode, out)
	}
	reqID := out["request_id"].(string)
	if !strings.HasPrefix(reqID, "req_") {
		t.Fatalf("request id %q", reqID)
	}
	// Repeating the join reuses the pending request.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+apCommunityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusAccepted || out["request_id"] != reqID {
		t.Fatalf("repeat pending join: %d %v", resp.StatusCode, out)
	}
	// Bob is not a member yet.
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+apCommunityID+"/members", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("pending user members status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/join-requests/"+reqID, bob, nil)
	if resp.StatusCode != http.StatusOK || out["status"] != "pending" {
		t.Fatalf("get join request: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/join-requests/"+reqID, carol, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("other user's join request status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+apCommunityID+"/join-requests", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["join_requests"].([]any)) != 1 {
		t.Fatalf("list join requests: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", base+"/api/v1/communities/"+apCommunityID+"/join-requests", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-mod list join requests status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+apCommunityID+"/join-requests/"+reqID+"/approve", alice, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %v", resp.StatusCode, out)
	}
	if ev := eventFrom(t, out); ev.Type != "member.joined" {
		t.Fatalf("approve event type %q", ev.Type)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/join-requests/"+reqID, bob, nil)
	if resp.StatusCode != http.StatusOK || out["status"] != "approved" || out["community"] == nil {
		t.Fatalf("approved join request status: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/communities/"+apCommunityID+"/members", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["members"].([]any)) != 2 {
		t.Fatalf("members after approval: %d %v", resp.StatusCode, out)
	}
	// Approving again conflicts.
	resp, _ = doReq(t, "POST", base+"/api/v1/communities/"+apCommunityID+"/join-requests/"+reqID+"/approve", alice, map[string]any{})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("double approve status %d", resp.StatusCode)
	}

	// Carol requests, alice denies, carol sees denied.
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+apCommunityID+"/join", carol, map[string]any{})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("carol pending join: %d %v", resp.StatusCode, out)
	}
	carolReq := out["request_id"].(string)
	resp, out = doReq(t, "POST", base+"/api/v1/communities/"+apCommunityID+"/join-requests/"+carolReq+"/deny", alice, map[string]any{"reason": "no"})
	if resp.StatusCode != http.StatusOK || out["status"] != "denied" {
		t.Fatalf("deny: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/join-requests/"+carolReq, carol, nil)
	if resp.StatusCode != http.StatusOK || out["status"] != "denied" {
		t.Fatalf("denied status: %d %v", resp.StatusCode, out)
	}
}

func TestAttachmentsAndAvatars(t *testing.T) {
	ts := newTestAPI(t, "open")
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	bob, _, _ := registerUser(t, base, "bob")
	carol, _, _ := registerUser(t, base, "carol")
	communityID, channelID, _ := mustCreateCommunity(t, base, alice, map[string]any{
		"name": "Media", "join_policy": "open",
	})
	resp, _ := doReq(t, "POST", base+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob join status %d", resp.StatusCode)
	}

	data := []byte("hello attachment bytes")
	// Bad checksum at upload time is rejected.
	metaResp, metaOut := doReq(t, "POST", base+"/api/v1/attachments", alice, map[string]any{
		"filename": "bad.txt", "content_type": "text/plain", "size_bytes": len(data), "sha256": sha256Hex([]byte("other")),
	})
	if metaResp.StatusCode != http.StatusCreated {
		t.Fatalf("create bad attachment: %d %v", metaResp.StatusCode, metaOut)
	}
	badID := metaOut["attachment_id"].(string)
	upResp, upBody := rawReq(t, "PUT", base+"/api/v1/attachments/"+badID+"/content", alice, "text/plain", data)
	if upResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mismatched upload status %d body=%s", upResp.StatusCode, upBody)
	}

	ref := uploadAttachment(t, base, alice, "note.txt", "text/plain", data)
	attID := ref["attachment_id"].(string)

	// Bob cannot upload Alice's pending attachment.
	bobUpload, _ := rawReq(t, "PUT", base+"/api/v1/attachments/"+attID+"/content", bob, "text/plain", data)
	if bobUpload.StatusCode != http.StatusForbidden {
		t.Fatalf("other uploader status %d", bobUpload.StatusCode)
	}

	// Sending a message with the attachment metadata works, with empty content.
	resp, out := doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{
		"content": "", "attachments": []any{ref},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send with attachment: %d %v", resp.StatusCode, out)
	}
	msg := eventFrom(t, out)
	var payload struct {
		Attachments []struct {
			AttachmentID string `json:"attachment_id"`
			Filename     string `json:"filename"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil || len(payload.Attachments) != 1 || payload.Attachments[0].Filename != "note.txt" || payload.Attachments[0].AttachmentID != attID {
		t.Fatalf("payload attachments: %s", msg.Payload)
	}
	// Reusing the attachment in another message is rejected.
	resp, _ = doReq(t, "POST", base+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{
		"content": "again", "attachments": []any{ref},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("attachment reuse status %d", resp.StatusCode)
	}

	// Download authorization and media headers.
	getResp, gotBytes := rawReq(t, "GET", base+"/api/v1/attachments/"+attID, alice, "", nil)
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, data) {
		t.Fatalf("alice download: %d %q", getResp.StatusCode, gotBytes)
	}
	if getResp.Header.Get("X-Content-Type-Options") != "nosniff" || getResp.Header.Get("Content-Disposition") == "" || getResp.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("missing media hardening headers: %v", getResp.Header)
	}
	getResp, gotBytes = rawReq(t, "GET", base+"/api/v1/attachments/"+attID, bob, "", nil)
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, data) {
		t.Fatalf("bob download: %d", getResp.StatusCode)
	}
	getResp, _ = rawReq(t, "GET", base+"/api/v1/attachments/"+attID, carol, "", nil)
	if getResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-member download status %d", getResp.StatusCode)
	}

	// Avatars: upload image, set via PATCH /users/@me, fetch via proxy endpoint.
	img := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
	imgRef := uploadAttachment(t, base, alice, "avatar.png", "image/png", img)
	imgID := imgRef["attachment_id"].(string)
	// Non-image attachment cannot be used as avatar.
	resp, out = doReq(t, "PATCH", base+"/api/v1/users/@me", alice, map[string]any{"avatar_attachment_id": attID})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-image avatar status %d: %v", resp.StatusCode, out)
	}
	// Another user's attachment cannot be used.
	resp, _ = doReq(t, "PATCH", base+"/api/v1/users/@me", bob, map[string]any{"avatar_attachment_id": imgID})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other user's avatar attachment status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "PATCH", base+"/api/v1/users/@me", alice, map[string]any{"avatar_attachment_id": imgID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set avatar: %d %v", resp.StatusCode, out)
	}
	av := out["avatar"].(map[string]any)
	if av["attachment_id"] != imgID || av["content_type"] != "image/png" {
		t.Fatalf("avatar ref: %v", av)
	}
	resp, out = doReq(t, "GET", base+"/api/v1/users/@me", alice, nil)
	if resp.StatusCode != http.StatusOK || out["avatar"].(map[string]any)["attachment_id"] != imgID {
		t.Fatalf("me avatar: %d %v", resp.StatusCode, out)
	}
	avResp, avBytes := rawReq(t, "GET", base+"/api/v1/users/"+url.PathEscape("alice@server-a.example")+"/avatar", bob, "", nil)
	if avResp.StatusCode != http.StatusOK || !bytes.Equal(avBytes, img) || avResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("get avatar: %d type=%q", avResp.StatusCode, avResp.Header.Get("Content-Type"))
	}

	// Deleting the message removes the attachment blob and blocks downloads.
	resp, out = doReq(t, "DELETE", base+"/api/v1/messages/"+msg.EventID, alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete message: %d %v", resp.StatusCode, out)
	}
	getResp, _ = rawReq(t, "GET", base+"/api/v1/attachments/"+attID, alice, "", nil)
	if getResp.StatusCode != http.StatusNotFound {
		t.Fatalf("download after delete status %d", getResp.StatusCode)
	}

	// Clearing the avatar.
	resp, out = doReq(t, "PATCH", base+"/api/v1/users/@me", alice, map[string]any{"avatar_attachment_id": ""})
	if resp.StatusCode != http.StatusOK || out["avatar"] != nil {
		t.Fatalf("clear avatar: %d %v", resp.StatusCode, out)
	}
	avResp, _ = rawReq(t, "GET", base+"/api/v1/users/"+url.PathEscape("alice@server-a.example")+"/avatar", bob, "", nil)
	if avResp.StatusCode != http.StatusNotFound {
		t.Fatalf("avatar after clear status %d", avResp.StatusCode)
	}
}
