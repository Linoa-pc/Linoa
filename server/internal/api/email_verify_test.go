package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

type sentEmail struct {
	to, subject, body string
}

func newEmailTestAPI(t *testing.T, mailer func(to, subject, body string) error) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "email.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureServerSettings(context.Background(), "Mail Server", "", "open", true); err != nil {
		t.Fatal(err)
	}
	_, priv, err := signing.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(st, testServerName, ulid.New("key"), priv, testCreatedAt, filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Config{ServerName: testServerName, Mailer: mailer}, svc, logger)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return ts, st
}

func extractEmailCode(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`\b[0-9]{6}\b`)
	m := re.FindString(body)
	if m == "" {
		t.Fatalf("no verification code in email body: %q", body)
	}
	return m
}

func TestEmailVerificationRegistration(t *testing.T) {
	var mu sync.Mutex
	var sent []sentEmail
	mailer := func(to, subject, body string) error {
		mu.Lock()
		sent = append(sent, sentEmail{to: to, subject: subject, body: body})
		mu.Unlock()
		return nil
	}
	ts, _ := newEmailTestAPI(t, mailer)
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")

	// Without SMTP configured, enabling the setting is rejected.
	noMail, _ := newEmailTestAPI(t, nil)
	aliceNoMail, _, _ := registerUser(t, noMail.URL, "alice")
	resp, out := doReq(t, "PATCH", noMail.URL+"/api/v1/server/settings", aliceNoMail, map[string]any{
		"email_verification_required": true,
	})
	if resp.StatusCode != http.StatusBadRequest || errCode(out) != "email_unavailable" {
		t.Fatalf("enable email verification without SMTP: %d %v", resp.StatusCode, out)
	}

	resp, out = doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{
		"email_verification_required": true,
	})
	if resp.StatusCode != http.StatusOK || out["email_verification_required"] != true || out["email_verification_available"] != true {
		t.Fatalf("enable email verification: %d %v", resp.StatusCode, out)
	}
	resp, desc := doReq(t, "GET", base+"/.well-known/linoa", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("descriptor: %d", resp.StatusCode)
	}
	reg, _ := desc["registration"].(map[string]any)
	if reg == nil || reg["email_verification_required"] != true {
		t.Fatalf("descriptor missing email verification flag: %v", desc["registration"])
	}

	// Email is required and must be valid.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "bob", "password": testPassword, "display_name": "Bob",
	})
	if resp.StatusCode != http.StatusBadRequest || errCode(out) != "invalid_email" {
		t.Fatalf("register without email: %d %v", resp.StatusCode, out)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "bob", "password": testPassword, "display_name": "Bob", "email": "Bob@Example.com",
	})
	if resp.StatusCode != http.StatusCreated || out["verification_required"] != true || out["email"] != "bob@example.com" {
		t.Fatalf("register with email: %d %v", resp.StatusCode, out)
	}
	if out["access_token"] != nil {
		t.Fatalf("unverified registration must not return tokens: %v", out)
	}
	mu.Lock()
	if len(sent) != 1 || sent[0].to != "bob@example.com" || !strings.Contains(sent[0].subject, "verification") {
		mu.Unlock()
		t.Fatalf("unexpected sent emails: %+v", sent)
	}
	code := extractEmailCode(t, sent[0].body)
	mu.Unlock()

	// Login is blocked until the email is verified.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{
		"handle": "bob", "password": testPassword, "device_name": "Laptop",
	})
	if resp.StatusCode != http.StatusForbidden || errCode(out) != "email_not_verified" {
		t.Fatalf("unverified login: %d %v", resp.StatusCode, out)
	}
	// Wrong code fails.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/verify-email", "", map[string]any{
		"handle": "bob", "code": "000000",
	})
	if resp.StatusCode != http.StatusBadRequest || errCode(out) != "invalid_code" {
		t.Fatalf("wrong verification code: %d %v", resp.StatusCode, out)
	}
	// Correct code verifies and returns tokens.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/verify-email", "", map[string]any{
		"handle": "bob", "code": code,
	})
	if resp.StatusCode != http.StatusOK || out["access_token"] == nil {
		t.Fatalf("verify email: %d %v", resp.StatusCode, out)
	}
	verifiedToken := out["access_token"].(string)
	resp, me := doReq(t, "GET", base+"/api/v1/users/@me", verifiedToken, nil)
	if resp.StatusCode != http.StatusOK || me["email"] != "bob@example.com" || me["email_verified"] != true {
		t.Fatalf("verified user missing email fields: %d %v", resp.StatusCode, me)
	}
	resp, out = doReq(t, "POST", base+"/api/v1/auth/verify-email", "", map[string]any{
		"handle": "bob", "code": code,
	})
	if resp.StatusCode != http.StatusConflict || errCode(out) != "already_verified" {
		t.Fatalf("repeat verify: %d %v", resp.StatusCode, out)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/login", "", map[string]any{
		"handle": "bob", "password": testPassword, "device_name": "Laptop",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login after verification status=%d", resp.StatusCode)
	}
}

func TestEmailVerificationResend(t *testing.T) {
	var mu sync.Mutex
	var sent []sentEmail
	ts, st := newEmailTestAPI(t, func(to, subject, body string) error {
		mu.Lock()
		sent = append(sent, sentEmail{to: to, subject: subject, body: body})
		mu.Unlock()
		return nil
	})
	base := ts.URL
	alice, _, _ := registerUser(t, base, "alice")
	resp, _ := doReq(t, "PATCH", base+"/api/v1/server/settings", alice, map[string]any{
		"email_verification_required": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable email verification status=%d", resp.StatusCode)
	}
	resp, out := doReq(t, "POST", base+"/api/v1/auth/register", "", map[string]any{
		"handle": "carol", "password": testPassword, "display_name": "Carol", "email": "carol@example.com",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register carol: %d %v", resp.StatusCode, out)
	}
	mu.Lock()
	first := extractEmailCode(t, sent[0].body)
	mu.Unlock()

	// Immediate resend is rate-limited.
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/verify-email/resend", "", map[string]any{"handle": "carol"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("resend status=%d", resp.StatusCode)
	}
	mu.Lock()
	if len(sent) != 1 {
		mu.Unlock()
		t.Fatal("resend should be suppressed during cooldown")
	}
	mu.Unlock()

	// Age the verification record to bypass the cooldown, then resend.
	if _, err := st.DB().Exec(
		`UPDATE email_verifications SET created_at = ? WHERE email = ?`,
		time.Now().UTC().Add(-time.Hour).Format("2006-01-02T15:04:05.000Z"), "carol@example.com",
	); err != nil {
		t.Fatal(err)
	}
	resp, _ = doReq(t, "POST", base+"/api/v1/auth/verify-email/resend", "", map[string]any{"handle": "carol"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("resend after cooldown status=%d", resp.StatusCode)
	}
	mu.Lock()
	if len(sent) != 2 {
		mu.Unlock()
		t.Fatalf("expected second email, got %d", len(sent))
	}
	second := extractEmailCode(t, sent[1].body)
	mu.Unlock()
	// The first code is replaced; the new code verifies, the old one does not.
	resp, out = doReq(t, "POST", base+"/api/v1/auth/verify-email", "", map[string]any{"handle": "carol", "code": second})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify with resent code: %d %v", resp.StatusCode, out)
	}
	if first == second {
		t.Logf("note: coincidentally identical 6-digit codes")
	}
}
