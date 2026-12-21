package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	emailCodeTTL        = 15 * time.Minute
	emailResendCooldown = 30 * time.Second
	emailMaxAttempts    = 5
)

var emailAddressRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func validEmailAddress(email string) bool {
	return len(email) >= 3 && len(email) <= 254 && emailAddressRe.MatchString(email)
}

func generateEmailCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (s *Server) sendEmailVerification(ctx context.Context, u *store.User) error {
	if u == nil || u.Email == nil || s.cfg.Mailer == nil {
		return fmt.Errorf("email verification is not configured")
	}
	code, err := generateEmailCode()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	v := &store.EmailVerification{
		UserID:    u.UserID,
		Email:     *u.Email,
		CodeHash:  auth.HashToken(code + ":" + u.UserID),
		Attempts:  0,
		ExpiresAt: formatTime(now.Add(emailCodeTTL)),
		CreatedAt: formatTime(now),
	}
	if err := s.store.UpsertEmailVerification(ctx, v); err != nil {
		return err
	}
	body := fmt.Sprintf(
		"Welcome to Linoa on %s!\n\nYour verification code is: %s\n\nIt expires in 15 minutes. If you did not create this account, you can ignore this email.\n",
		s.cfg.ServerName, code,
	)
	return s.cfg.Mailer(*u.Email, "Your Linoa verification code", body)
}

func (s *Server) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Handle     string `json:"handle"`
		Code       string `json:"code"`
		DeviceName string `json:"device_name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	localpart, ok := s.parseLoginHandle(req.Handle)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_code", "invalid verification code")
		return
	}
	u, err := s.store.GetUserByLocalpart(r.Context(), localpart)
	if err != nil || u.DeletedAt != nil || u.Email == nil {
		writeError(w, http.StatusBadRequest, "invalid_code", "invalid verification code")
		return
	}
	if u.EmailVerified {
		writeError(w, http.StatusConflict, "already_verified", "email is already verified")
		return
	}
	v, err := s.store.GetEmailVerification(r.Context(), u.UserID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_code", "invalid verification code")
		return
	}
	if isExpired(v.ExpiresAt) || v.Attempts >= emailMaxAttempts {
		_ = s.store.DeleteEmailVerification(r.Context(), u.UserID)
		writeError(w, http.StatusBadRequest, "invalid_code", "verification code is invalid or expired")
		return
	}
	code := strings.TrimSpace(req.Code)
	expected := auth.HashToken(code + ":" + u.UserID)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(v.CodeHash)) != 1 {
		_ = s.store.IncrementEmailVerificationAttempts(r.Context(), u.UserID)
		if v.Attempts+1 >= emailMaxAttempts {
			_ = s.store.DeleteEmailVerification(r.Context(), u.UserID)
		}
		writeError(w, http.StatusBadRequest, "invalid_code", "invalid verification code")
		return
	}
	if err := s.store.MarkEmailVerified(r.Context(), u.UserID, v.Email); err != nil {
		s.writeCoreError(w, err)
		return
	}
	_ = s.store.DeleteEmailVerification(r.Context(), u.UserID)
	u.EmailVerified = true
	devName := strings.TrimSpace(req.DeviceName)
	if devName == "" {
		devName = "Linoa Client"
	}
	if utf8.RuneCountInString(devName) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_name must be at most 64 characters")
		return
	}
	now := formatTime(time.Now())
	dev := &store.Device{DeviceID: ulid.New("dev"), UserID: u.UserID, Name: devName, CreatedAt: now}
	if err := s.store.CreateDevice(r.Context(), dev); err != nil {
		s.log.Error("create device failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create device")
		return
	}
	resp, err := s.issueTokens(r.Context(), u, dev)
	if err != nil {
		s.log.Error("issue tokens failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleResendVerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Handle string `json:"handle"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	localpart, ok := s.parseLoginHandle(req.Handle)
	if !ok {
		writeNoContent(w)
		return
	}
	u, err := s.store.GetUserByLocalpart(r.Context(), localpart)
	if err != nil || u.DeletedAt != nil || u.Email == nil || u.EmailVerified {
		writeNoContent(w)
		return
	}
	if s.cfg.Mailer == nil {
		writeError(w, http.StatusServiceUnavailable, "email_unavailable", "email verification is not configured on this server")
		return
	}
	if existing, gerr := s.store.GetEmailVerification(r.Context(), u.UserID); gerr == nil {
		if created, perr := time.Parse(time.RFC3339Nano, existing.CreatedAt); perr == nil && time.Since(created) < emailResendCooldown {
			writeNoContent(w)
			return
		}
	}
	if err := s.sendEmailVerification(r.Context(), u); err != nil {
		s.log.Error("resend verification email failed", "err", err)
		writeError(w, http.StatusBadGateway, "email_send_failed", "failed to send verification email")
		return
	}
	writeNoContent(w)
}
