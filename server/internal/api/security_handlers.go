package api

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

func generateRecoveryCodes() (codes []string, hashes []string, err error) {
	codes = make([]string, 10)
	hashes = make([]string, 10)
	for i := range codes {
		c, err := auth.RecoveryCode()
		if err != nil {
			return nil, nil, err
		}
		codes[i] = c
		hashes[i] = auth.HashToken(auth.NormalizeRecoveryCode(c))
	}
	return codes, hashes, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// POST /api/v1/auth/password/change (auth)
func (s *Server) handlePasswordChange(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil || req.CurrentPassword == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "current_password and new_password are required")
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "new password must be 6-256 characters")
		return
	}
	ok, err := auth.VerifyPassword(ai.user.PasswordHash, req.CurrentPassword)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "current password is incorrect")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to change password")
		return
	}
	if err := s.store.UpdateUserPassword(r.Context(), ai.user.UserID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to change password")
		return
	}
	// Revoke all other sessions; keep the current one.
	if err := s.store.RevokeAllSessions(r.Context(), ai.user.UserID, formatTime(time.Now()), ai.session.SessionID); err != nil {
		s.log.Error("revoke sessions failed", "err", err)
	}
	writeNoContent(w)
}

// POST /api/v1/auth/recovery-codes (auth)
func (s *Server) handleRotateRecoveryCodes(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	codes, hashes, err := generateRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to generate recovery codes")
		return
	}
	if err := s.store.ReplaceRecoveryCodes(r.Context(), ai.user.UserID, hashes, formatTime(time.Now())); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to store recovery codes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

// POST /api/v1/auth/recover (none)
func (s *Server) handleRecover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Handle       string `json:"handle"`
		RecoveryCode string `json:"recovery_code"`
		NewPassword  string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "new password must be 6-256 characters")
		return
	}
	localpart := strings.TrimSpace(req.Handle)
	if lp, srv, ok := handle.Split(localpart); ok {
		if srv != s.cfg.ServerName {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid recovery code")
			return
		}
		localpart = lp
	}
	localpart = handle.NormalizeLocalpart(localpart)
	u, err := s.store.GetUserByLocalpart(r.Context(), localpart)
	if err != nil || u.DeletedAt != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid recovery code")
		return
	}
	norm := auth.NormalizeRecoveryCode(req.RecoveryCode)
	if norm == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid recovery code")
		return
	}
	now := formatTime(time.Now())
	consumed, err := s.store.ConsumeRecoveryCode(r.Context(), u.UserID, auth.HashToken(norm), now)
	if err != nil || !consumed {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid recovery code")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to reset password")
		return
	}
	if err := s.store.UpdateUserPassword(r.Context(), u.UserID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to reset password")
		return
	}
	_ = s.store.RevokeAllSessions(r.Context(), u.UserID, now, "")
	writeNoContent(w)
}

// POST /api/v1/auth/mfa/verify (none)
func (s *Server) handleMFAVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MFAToken string `json:"mfa_token"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.MFAToken) == "" || strings.TrimSpace(req.Code) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "mfa_token and code are required")
		return
	}
	now := time.Now().UTC()
	hash := auth.HashToken(strings.TrimSpace(req.MFAToken))
	ch, err := s.store.GetMFAChallenge(r.Context(), hash)
	if err != nil || ch.UsedAt != nil || store.ChallengeExpired(ch.ExpiresAt, now) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired MFA challenge")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), ch.UserID)
	if err != nil || u.DeletedAt != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired MFA challenge")
		return
	}
	mfa, err := s.store.GetMFA(r.Context(), u.UserID)
	if err != nil || !mfa.Enabled {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired MFA challenge")
		return
	}
	code := strings.TrimSpace(req.Code)
	verified := false
	if len(code) == 6 && isDigits(code) {
		verified = auth.VerifyTOTP(mfa.Secret, code, now)
	} else {
		norm := auth.NormalizeRecoveryCode(code)
		if norm != "" {
			if consumed, cerr := s.store.ConsumeRecoveryCode(r.Context(), u.UserID, auth.HashToken(norm), formatTime(now)); cerr == nil && consumed {
				verified = true
			}
		}
	}
	if !verified {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid MFA code")
		return
	}
	consumed, err := s.store.ConsumeMFAChallenge(r.Context(), hash, formatTime(now))
	if err != nil || !consumed {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired MFA challenge")
		return
	}
	var dev *store.Device
	if ch.DeviceID != nil && *ch.DeviceID != "" {
		d, derr := s.store.GetDevice(r.Context(), *ch.DeviceID)
		if derr != nil || d.UserID != u.UserID || d.RevokedAt != nil {
			writeError(w, http.StatusForbidden, "forbidden", "invalid device")
			return
		}
		dev = d
	} else {
		name := "Linoa Client"
		if ch.DeviceName != nil && strings.TrimSpace(*ch.DeviceName) != "" {
			name = strings.TrimSpace(*ch.DeviceName)
		}
		dev = &store.Device{
			DeviceID: ulid.New("dev"), UserID: u.UserID, Name: name, CreatedAt: formatTime(now),
		}
		if err := s.store.CreateDevice(r.Context(), dev); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to create device")
			return
		}
	}
	resp, err := s.issueTokens(r.Context(), u, dev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/v1/auth/mfa/totp/setup (auth)
func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if mfa, err := s.store.GetMFA(r.Context(), ai.user.UserID); err == nil && mfa.Enabled {
		writeError(w, http.StatusConflict, "conflict", "MFA is already enabled; disable it first")
		return
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load MFA state")
		return
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to generate TOTP secret")
		return
	}
	if err := s.store.UpsertPendingTOTP(r.Context(), ai.user.UserID, secret, formatTime(time.Now())); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to store TOTP secret")
		return
	}
	account := ai.user.Localpart + "@" + s.cfg.ServerName
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":      secret,
		"otpauth_uri": auth.TOTPURI("Linoa", account, secret),
	})
}

// POST /api/v1/auth/mfa/totp/enable (auth)
func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	mfa, err := s.store.GetMFA(r.Context(), ai.user.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "invalid_request", "start TOTP setup first")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load MFA state")
		return
	}
	if mfa.Enabled {
		writeError(w, http.StatusConflict, "conflict", "MFA is already enabled")
		return
	}
	if !auth.VerifyTOTP(mfa.Secret, strings.TrimSpace(req.Code), time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid TOTP code")
		return
	}
	now := formatTime(time.Now())
	if err := s.store.EnableTOTP(r.Context(), ai.user.UserID, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to enable MFA")
		return
	}
	codes, hashes, err := generateRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to generate recovery codes")
		return
	}
	if err := s.store.ReplaceRecoveryCodes(r.Context(), ai.user.UserID, hashes, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to store recovery codes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

// POST /api/v1/auth/mfa/totp/disable (auth)
func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "password is required")
		return
	}
	ok, err := auth.VerifyPassword(ai.user.PasswordHash, req.Password)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "password is incorrect")
		return
	}
	if err := s.store.DeleteMFA(r.Context(), ai.user.UserID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to disable MFA")
		return
	}
	_ = s.store.DeleteRecoveryCodes(r.Context(), ai.user.UserID)
	writeNoContent(w)
}

// DELETE /api/v1/users/@me (auth)
func (s *Server) handleDeleteMe(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Password == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "password is required")
		return
	}
	ok, err := auth.VerifyPassword(ai.user.PasswordHash, req.Password)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "password is incorrect")
		return
	}
	userHandle := ai.user.Localpart + "@" + s.cfg.ServerName
	owned, err := s.store.CountOwnedCommunities(r.Context(), userHandle)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to check community ownership")
		return
	}
	if owned > 0 {
		writeError(w, http.StatusConflict, "owner_has_communities", "transfer or delete owned communities before deleting your account")
		return
	}
	communities, err := s.store.ListCommunitiesByMember(r.Context(), userHandle)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load memberships")
		return
	}
	for _, c := range communities {
		if err := s.svc.LeaveCommunity(r.Context(), ai.user, c.CommunityID); err != nil {
			s.writeCoreError(w, err)
			return
		}
	}
	now := formatTime(time.Now())
	if err := s.store.RevokeAllSessions(r.Context(), ai.user.UserID, now, ""); err != nil {
		s.log.Error("revoke sessions on delete failed", "err", err)
	}
	if err := s.store.DeleteDevicesForUser(r.Context(), ai.user.UserID); err != nil {
		s.log.Error("delete devices on account deletion failed", "err", err)
	}
	if err := s.store.SoftDeleteUser(r.Context(), ai.user.UserID, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to delete account")
		return
	}
	writeNoContent(w)
}

var _ = utf8.RuneCountInString
