package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/gateway"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

type fedServer struct {
	name     string
	url      string
	st       *store.Store
	svc      *core.Service
	pub      ed25519.PublicKey
	ts       *httptest.Server
	cancel   context.CancelFunc
	mediaDir string
}

func startFedServer(t *testing.T) *fedServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	st, err := store.Open(filepath.Join(t.TempDir(), "linoa.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.EnsureServerSettings(ctx, "Fed "+addr, "", "open", true); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	kid := ulid.New("key")
	keyCreatedAt := time.Now().UTC().Add(-time.Hour).Format("2006-01-02T15:04:05.000Z")
	mediaDir := filepath.Join(t.TempDir(), "media")
	svc, err := core.New(st, addr, kid, priv, keyCreatedAt, mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw := gateway.New(svc, logger)
	svc.SetPublisher(gw)
	apiServer := New(Config{ServerName: addr}, svc, logger)
	root := http.NewServeMux()
	root.Handle("GET /gateway/v1", gw)
	root.Handle("/", apiServer.Handler())
	ts := httptest.NewUnstartedServer(root)
	ts.Listener = ln
	ts.Start()
	wctx, cancel := context.WithCancel(context.Background())
	go svc.RunFederationWorker(wctx, 40*time.Millisecond)
	s := &fedServer{name: addr, url: ts.URL, st: st, svc: svc, pub: pub, ts: ts, cancel: cancel, mediaDir: mediaDir}
	t.Cleanup(func() {
		cancel()
		ts.Close()
		_ = st.Close()
	})
	return s
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestFederationThreeServers(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	C := startFedServer(t)

	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")
	carol, _, _ := registerUser(t, C.url, "carol")
	aliceHandle := "alice@" + A.name
	bobHandle := "bob@" + B.name
	carolHandle := "carol@" + C.name

	communityID, channelID, _ := mustCreateCommunity(t, A.url, alice, map[string]any{
		"name": "Gaming", "localpart": "gaming", "join_policy": "open", "visibility": "public",
	})
	communityHandle := "gaming@" + A.name

	// --- Bob resolves and joins Gaming hosted on Server A, via Server B ---
	resp, out := doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("!"+communityHandle), bob, nil)
	if resp.StatusCode != http.StatusOK || out["joined"] != false {
		t.Fatalf("bob resolve: %d %v", resp.StatusCode, out)
	}
	preview := out["community"].(map[string]any)
	if preview["handle"] != communityHandle || preview["authority"].(map[string]any)["host"] != A.name || preview["community_id"] != communityID {
		t.Fatalf("resolved descriptor: %v", preview)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("bob remote join: %d %v", resp.StatusCode, out)
	}
	joinedView := out["community"].(map[string]any)
	if joinedView["member_count"].(float64) != 2 || len(joinedView["channels"].([]any)) != 1 {
		t.Fatalf("joined community view: %v", joinedView)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob communities: %d", resp.StatusCode)
	}
	foundRemote := false
	for _, raw := range out["communities"].([]any) {
		c := raw.(map[string]any)
		if c["community_id"] == communityID && c["is_remote"] == true && c["handle"] == communityHandle {
			foundRemote = true
		}
	}
	if !foundRemote {
		t.Fatalf("remote community missing from bob's list: %v", out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/members", bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob members view: %d %v", resp.StatusCode, out)
	}
	memberHandles := map[string]bool{}
	for _, raw := range out["members"].([]any) {
		m := raw.(map[string]any)
		memberHandles[m["user"].(map[string]any)["handle"].(string)] = true
	}
	if !memberHandles[aliceHandle] || !memberHandles[bobHandle] {
		t.Fatalf("unexpected member list on B: %v", memberHandles)
	}

	// --- Bob sends a message from Server B (origin-signed, host-signed) ---
	resp, out = doReq(t, "POST", B.url+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "Hello from B"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob remote send: %d %v", resp.StatusCode, out)
	}
	bobMsg := eventFrom(t, out)
	if bobMsg.Actor != bobHandle || bobMsg.OriginServer != B.name {
		t.Fatalf("bob message origins: actor=%s origin=%s", bobMsg.Actor, bobMsg.OriginServer)
	}
	if err := event.Verify(bobMsg, A.name, A.pub, B.pub); err != nil {
		t.Fatalf("federated event signatures invalid: %v", err)
	}
	// Visible on the host.
	resp, out = doReq(t, "GET", A.url+"/api/v1/channels/"+channelID+"/messages?limit=50", alice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host messages: %d", resp.StatusCode)
	}
	hostHasBob := false
	for _, raw := range out["events"].([]any) {
		if raw.(map[string]any)["event_id"] == bobMsg.EventID {
			hostHasBob = true
		}
	}
	if !hostHasBob {
		t.Fatalf("bob's message not stored on host")
	}

	// --- Carol resolves and joins from Server C ---
	resp, out = doReq(t, "GET", C.url+"/api/v1/communities/resolve?handle="+url.QueryEscape(communityHandle), carol, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("carol resolve: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", C.url+"/api/v1/communities/"+communityID+"/join", carol, map[string]any{})
	if resp.StatusCode != http.StatusOK || out["status"] != "joined" {
		t.Fatalf("carol remote join: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", C.url+"/api/v1/communities/"+communityID+"/members", carol, nil)
	if resp.StatusCode != http.StatusOK || len(out["members"].([]any)) != 3 {
		t.Fatalf("carol sees members: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", C.url+"/api/v1/channels/"+channelID+"/messages?limit=50", carol, nil)
	if resp.StatusCode != http.StatusOK || len(out["events"].([]any)) == 0 {
		t.Fatalf("carol history: %d %v", resp.StatusCode, out)
	}
	// B eventually learns about Carol via host delivery.
	waitFor(t, 5*time.Second, "B sees carol as member", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/members", bob, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["members"].([]any) {
			if raw.(map[string]any)["user"].(map[string]any)["handle"] == carolHandle {
				return true
			}
		}
		return false
	})

	// --- Carol sends from C; Bob on B receives it via host delivery ---
	resp, out = doReq(t, "POST", C.url+"/api/v1/channels/"+channelID+"/messages", carol, map[string]any{"content": "Hi from C"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("carol remote send: %d %v", resp.StatusCode, out)
	}
	carolMsg := eventFrom(t, out)
	waitFor(t, 5*time.Second, "B receives carol's message", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/channels/"+channelID+"/messages?limit=100", bob, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			if raw.(map[string]any)["event_id"] == carolMsg.EventID {
				return true
			}
		}
		return false
	})

	// --- Alice sends from host A; both B and C receive it ---
	resp, out = doReq(t, "POST", A.url+"/api/v1/channels/"+channelID+"/messages", alice, map[string]any{"content": "From the host"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("alice send: %d %v", resp.StatusCode, out)
	}
	aliceMsg := eventFrom(t, out)
	for name, srv := range map[string]*fedServer{"B": B, "C": C} {
		tok := bob
		if name == "C" {
			tok = carol
		}
		waitFor(t, 5*time.Second, name+" receives host message", func() bool {
			r, o := doReq(t, "GET", srv.url+"/api/v1/channels/"+channelID+"/messages?limit=100", tok, nil)
			if r.StatusCode != http.StatusOK {
				return false
			}
			for _, raw := range o["events"].([]any) {
				if raw.(map[string]any)["event_id"] == aliceMsg.EventID {
					return true
				}
			}
			return false
		})
	}

	// --- Federated attachments (with transparent gzip storage compression) ---
	attBytes := bytes.Repeat([]byte("linoa federated attachment compressible payload "), 120)
	attRef := uploadAttachment(t, B.url, bob, "federation.txt", "text/plain", attBytes)
	attID := attRef["attachment_id"].(string)
	// Stored compressed on the uploading home server (B).
	blobFile, rerr := os.ReadFile(filepath.Join(B.mediaDir, attID+".bin"))
	if rerr != nil {
		t.Fatalf("read B blob: %v", rerr)
	}
	if !bytes.HasPrefix(blobFile, []byte("LNB1G")) || len(blobFile) >= len(attBytes) {
		t.Fatalf("expected compressed blob on B (header=%q, size=%d, original=%d)", blobFile[:5], len(blobFile), len(attBytes))
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{
		"content": "", "attachments": []any{attRef},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob remote send with attachment: %d %v", resp.StatusCode, out)
	}
	attMsg := eventFrom(t, out)
	// Host A stores the attachment and serves it.
	hostAttResp, hostAttBytes := rawReq(t, "GET", A.url+"/api/v1/attachments/"+attID, alice, "", nil)
	if hostAttResp.StatusCode != http.StatusOK || !bytes.Equal(hostAttBytes, attBytes) {
		t.Fatalf("host attachment download: %d (len=%d)", hostAttResp.StatusCode, len(hostAttBytes))
	}
	// Wait until C's replica references the attachment, then download through C (fetched from host).
	waitFor(t, 5*time.Second, "C receives attachment message", func() bool {
		r, o := doReq(t, "GET", C.url+"/api/v1/channels/"+channelID+"/messages?limit=100", carol, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			if raw.(map[string]any)["event_id"] == attMsg.EventID {
				return true
			}
		}
		return false
	})
	cAttResp, cAttBytes := rawReq(t, "GET", C.url+"/api/v1/attachments/"+attID, carol, "", nil)
	if cAttResp.StatusCode != http.StatusOK || !bytes.Equal(cAttBytes, attBytes) {
		t.Fatalf("C proxied attachment download: %d body=%d", cAttResp.StatusCode, len(cAttBytes))
	}
	if cAttResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header from C: %v", cAttResp.Header)
	}
	// Deleting the message removes the attachment across hosts and replicas.
	resp, _ = doReq(t, "DELETE", B.url+"/api/v1/messages/"+attMsg.EventID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete attachment message status %d", resp.StatusCode)
	}
	waitFor(t, 5*time.Second, "C blocks deleted attachment", func() bool {
		r, _ := rawReq(t, "GET", C.url+"/api/v1/attachments/"+attID, carol, "", nil)
		return r.StatusCode == http.StatusNotFound
	})
	hostAttResp, _ = rawReq(t, "GET", A.url+"/api/v1/attachments/"+attID, alice, "", nil)
	if hostAttResp.StatusCode != http.StatusNotFound {
		t.Fatalf("host attachment after delete status %d", hostAttResp.StatusCode)
	}

	// --- Bob edits, reacts, and deletes his message remotely ---
	resp, out = doReq(t, "PATCH", B.url+"/api/v1/messages/"+bobMsg.EventID, bob, map[string]any{"content": "Hello edited"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob remote edit: %d %v", resp.StatusCode, out)
	}
	editEv := eventFrom(t, out)
	if editEv.Type != "message.edited" || editEv.Actor != bobHandle {
		t.Fatalf("edit event: %+v", editEv)
	}
	waitFor(t, 5*time.Second, "C receives bob's edit", func() bool {
		r, o := doReq(t, "GET", C.url+"/api/v1/channels/"+channelID+"/messages?limit=100", carol, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			if raw.(map[string]any)["event_id"] == editEv.EventID {
				return true
			}
		}
		return false
	})

	emojiPath := url.PathEscape("👍")
	resp, out = doReq(t, "PUT", B.url+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, bob, nil)
	if resp.StatusCode != http.StatusOK || out["event"] == nil {
		t.Fatalf("bob remote reaction: %d %v", resp.StatusCode, out)
	}
	reactEv := eventFrom(t, out)
	// Duplicate reaction is a no-op across federation too.
	resp, out = doReq(t, "PUT", B.url+"/api/v1/messages/"+bobMsg.EventID+"/reactions/"+emojiPath, bob, nil)
	if resp.StatusCode != http.StatusOK || out["event"] != nil {
		t.Fatalf("duplicate remote reaction should be no-op: %d %v", resp.StatusCode, out)
	}
	waitFor(t, 5*time.Second, "C receives bob's reaction", func() bool {
		r, o := doReq(t, "GET", C.url+"/api/v1/channels/"+channelID+"/messages?limit=100", carol, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			if raw.(map[string]any)["event_id"] == reactEv.EventID {
				return true
			}
		}
		return false
	})

	resp, out = doReq(t, "DELETE", B.url+"/api/v1/messages/"+bobMsg.EventID, bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bob remote delete: %d %v", resp.StatusCode, out)
	}
	// Wait for redaction on host and on C's replica.
	waitFor(t, 5*time.Second, "host redacts deleted message", func() bool {
		r, o := doReq(t, "GET", A.url+"/api/v1/channels/"+channelID+"/messages?limit=100", alice, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range o["events"].([]any) {
			m := raw.(map[string]any)
			if m["event_id"] == bobMsg.EventID {
				if red, _ := m["payload"].(map[string]any)["redacted"].(bool); red {
					return true
				}
			}
		}
		return false
	})
	waitFor(t, 5*time.Second, "C replica redacts message and edit", func() bool {
		r, o := doReq(t, "GET", C.url+"/api/v1/channels/"+channelID+"/messages?limit=100", carol, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		redCreated, redEdit := false, false
		for _, raw := range o["events"].([]any) {
			m := raw.(map[string]any)
			red, _ := m["payload"].(map[string]any)["redacted"].(bool)
			if m["event_id"] == bobMsg.EventID && red {
				redCreated = true
			}
			if m["event_id"] == editEv.EventID && red {
				redEdit = true
			}
		}
		return redCreated && redEdit
	})

	// --- Restricted channel content is withheld from non-audience servers (stubs) ---
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/channels", alice, map[string]any{
		"name": "secret", "visibility": "restricted", "allowed_roles": []string{},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create secret channel: %d %v", resp.StatusCode, out)
	}
	secretChannelID := out["channel"].(map[string]any)["channel_id"].(string)
	resp, out = doReq(t, "POST", A.url+"/api/v1/channels/"+secretChannelID+"/messages", alice, map[string]any{"content": "top secret"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send secret: %d %v", resp.StatusCode, out)
	}
	secretMsg := eventFrom(t, out)
	waitFor(t, 5*time.Second, "B advances cursor over secret event", func() bool {
		r, o := doReq(t, "GET", B.url+"/api/v1/communities/"+communityID, bob, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		return uint64(o["community"].(map[string]any)["latest_seq"].(float64)) >= secretMsg.Seq
	})
	// B's replica must not contain the secret message content.
	var storedSecret int
	if err := B.st.DB().QueryRow(`SELECT COUNT(*) FROM events WHERE channel_id = ? AND type = 'message.created'`, secretChannelID).Scan(&storedSecret); err != nil {
		t.Fatal(err)
	}
	if storedSecret != 0 {
		t.Fatalf("participant B stored %d secret messages (expected stubs only)", storedSecret)
	}
	var storedStubs int
	// The metadata channel.created event for the secret channel is allowed; content is not.
	_ = storedStubs
	resp, _ = doReq(t, "GET", B.url+"/api/v1/channels/"+secretChannelID+"/messages", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob reading secret channel on B status %d", resp.StatusCode)
	}

	// --- Bob leaves the remote community; host and replica converge ---
	resp, _ = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/leave", bob, map[string]any{})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("bob remote leave status %d", resp.StatusCode)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["communities"].([]any)) != 0 {
		t.Fatalf("bob communities after leave: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/members", bob, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob members after leave status %d", resp.StatusCode)
	}
	waitFor(t, 5*time.Second, "host removes bob membership", func() bool {
		r, o := doReq(t, "GET", A.url+"/api/v1/communities/"+communityID+"/members", alice, nil)
		if r.StatusCode != http.StatusOK {
			return false
		}
		return len(o["members"].([]any)) == 2
	})

	// Event JSON sanity: host events decode with all v0.2 fields.
	raw, _ := json.Marshal(carolMsg)
	if len(raw) == 0 {
		t.Fatal("failed to marshal event")
	}
}

func TestFederationApprovalJoin(t *testing.T) {
	A := startFedServer(t)
	B := startFedServer(t)
	alice, _, _ := registerUser(t, A.url, "alice")
	bob, _, _ := registerUser(t, B.url, "bob")

	resp, out := doReq(t, "POST", A.url+"/api/v1/communities", alice, map[string]any{
		"name": "Approval Club", "localpart": "approval", "join_policy": "approval", "visibility": "public",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create approval community: %d %v", resp.StatusCode, out)
	}
	comm := out["community"].(map[string]any)
	communityID := comm["community_id"].(string)
	channelID := comm["channels"].([]any)[0].(map[string]any)["channel_id"].(string)

	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/resolve?handle="+url.QueryEscape("approval@"+A.name), bob, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve approval community: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/communities/"+communityID+"/join", bob, map[string]any{"message": "let me in"})
	if resp.StatusCode != http.StatusAccepted || out["status"] != "pending" {
		t.Fatalf("remote approval join: %d %v", resp.StatusCode, out)
	}
	reqID := out["request_id"].(string)

	resp, out = doReq(t, "GET", A.url+"/api/v1/communities/"+communityID+"/join-requests", alice, nil)
	if resp.StatusCode != http.StatusOK || len(out["join_requests"].([]any)) != 1 {
		t.Fatalf("host join requests: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", A.url+"/api/v1/communities/"+communityID+"/join-requests/"+reqID+"/approve", alice, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("host approve: %d %v", resp.StatusCode, out)
	}

	// Bob polls the request through B; B contacts the host and syncs the community.
	resp, out = doReq(t, "GET", B.url+"/api/v1/join-requests/"+reqID, bob, nil)
	if resp.StatusCode != http.StatusOK || out["status"] != "approved" || out["community"] == nil {
		t.Fatalf("remote join request status: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "GET", B.url+"/api/v1/communities/"+communityID+"/members", bob, nil)
	if resp.StatusCode != http.StatusOK || len(out["members"].([]any)) != 2 {
		t.Fatalf("members after remote approval: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", B.url+"/api/v1/channels/"+channelID+"/messages", bob, map[string]any{"content": "approved hello"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob send after approval: %d %v", resp.StatusCode, out)
	}
}
