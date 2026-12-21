package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestUserCRUD(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	u := &User{
		UserID: "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D", Localpart: "alice", DisplayName: "Alice",
		DMPolicy: "open", PasswordHash: "hash", CreatedAt: "2026-12-17T00:00:00.000Z",
	}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	dup := *u
	dup.UserID = "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2E"
	if err := st.CreateUser(ctx, &dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate localpart: err=%v", err)
	}
	got, err := st.GetUserByLocalpart(ctx, "alice")
	if err != nil || got.UserID != u.UserID || got.DisplayName != "Alice" {
		t.Fatalf("get by localpart: %+v err=%v", got, err)
	}
	if _, err := st.GetUserByID(ctx, "usr_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := st.UpdateUserProfile(ctx, u.UserID, "Alice2", "bio", "requests"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetUserByID(ctx, u.UserID)
	if got.DisplayName != "Alice2" || got.Bio != "bio" || got.DMPolicy != "requests" {
		t.Fatalf("update not applied: %+v", got)
	}
	if n, _ := st.CountUsers(ctx); n != 1 {
		t.Fatalf("CountUsers = %d", n)
	}
}

func TestDeviceAndSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	uid := "usr_01JCKZ8Q4M2X9R7T3V5W6Y8B2D"
	u := &User{UserID: uid, Localpart: "alice", DisplayName: "Alice", DMPolicy: "open", PasswordHash: "h", CreatedAt: "2026-12-17T00:00:00.000Z"}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	d := &Device{DeviceID: "dev_01JCKZ8Q4M2X9R7T3V5W6Y8B9M", UserID: uid, Name: "Web", CreatedAt: "2026-12-17T00:00:00.000Z"}
	if err := st.CreateDevice(ctx, d); err != nil {
		t.Fatal(err)
	}
	sess := &Session{
		SessionID: "ses_1", UserID: uid, DeviceID: d.DeviceID, CreatedAt: "2026-12-17T00:00:00.000Z",
		AccessTokenHash: "a1", AccessExpiresAt: "2026-12-17T00:15:00.000Z",
		RefreshTokenHash: "r1", RefreshExpiresAt: "2027-01-16T00:00:00.000Z",
	}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSessionByAccessHash(ctx, "a1")
	if err != nil || got.SessionID != "ses_1" {
		t.Fatalf("lookup: %+v err=%v", got, err)
	}
	// Rotate
	if err := st.RotateSession(ctx, "ses_1", "r1", "a2", "2026-12-17T00:30:00.000Z", "r2", "2027-01-16T01:00:00.000Z", "2026-12-17T00:15:00.000Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSessionByAccessHash(ctx, "a1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("old access token still valid")
	}
	got, err = st.GetSessionByAccessHash(ctx, "a2")
	if err != nil || got.RefreshTokenHash != "r2" {
		t.Fatalf("rotated session mismatch: %+v err=%v", got, err)
	}
	sid, used, err := st.RefreshTokenWasUsed(ctx, "r1")
	if err != nil || !used || sid != "ses_1" {
		t.Fatalf("used detection: sid=%q used=%v err=%v", sid, used, err)
	}
	if _, used, _ := st.RefreshTokenWasUsed(ctx, "r-unknown"); used {
		t.Fatal("unknown refresh token reported as used")
	}
	sessions, err := st.ListSessionsByDevice(ctx, d.DeviceID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("list sessions: %+v err=%v", sessions, err)
	}
	// Revoking device revokes its sessions.
	if err := st.RevokeDevice(ctx, uid, d.DeviceID, "2026-12-17T00:16:00.000Z"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetSessionByAccessHash(ctx, "a2")
	if got.RevokedAt == nil {
		t.Fatal("session not revoked with device")
	}
	dev, _ := st.GetDevice(ctx, d.DeviceID)
	if dev.RevokedAt == nil {
		t.Fatal("device not revoked")
	}
	if err := st.RevokeDevice(ctx, "usr_other", d.DeviceID, "2026-12-17T00:16:00.000Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoking other user's device: err=%v", err)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	_ = st.Close()
}
