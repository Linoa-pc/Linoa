package api

import (
	"context"
	"encoding/json"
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

type tokenResponse struct {
	User         map[string]any `json:"user"`
	Device       map[string]any `json:"device"`
	TokenType    string         `json:"token_type"`
	AccessToken  string         `json:"access_token"`
	RefreshToken string         `json:"refresh_token"`
	ExpiresIn    int            `json:"expires_in"`
}

func decodeJSONOrNil(raw *string) any {
	if raw == nil || *raw == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(*raw), &v); err != nil {
		return nil
	}
	return v
}

func (s *Server) fullHandle(localpart string) string {
	return handle.Format(localpart, s.cfg.ServerName)
}

func (s *Server) tokenUserJSON(u *store.User) map[string]any {
	return map[string]any{
		"user_id":      u.UserID,
		"handle":       s.fullHandle(u.Localpart),
		"display_name": u.DisplayName,
		"avatar":       decodeJSONOrNil(u.AvatarJSON),
		"bio":          u.Bio,
		"created_at":   u.CreatedAt,
		"is_bot":       u.IsBot,
		"status_text":  u.StatusText,
		"status_emoji": u.StatusEmoji,
	}
}

func (s *Server) publicUserJSON(u *store.User) map[string]any {
	m := s.tokenUserJSON(u)
	m["home_server"] = s.cfg.ServerName
	m["identity_key"] = decodeJSONOrNil(u.IdentityKeyJSON)
	return m
}

func (s *Server) selfUserJSON(u *store.User) map[string]any {
	m := s.publicUserJSON(u)
	m["dm_policy"] = u.DMPolicy
	if u.Email != nil {
		m["email"] = *u.Email
	} else {
		m["email"] = nil
	}
	m["email_verified"] = u.EmailVerified
	m["is_server_admin"] = u.IsAdmin
	m["presence_status"] = u.PresenceStatus
	return m
}

func deviceJSON(d *store.Device) map[string]any {
	return map[string]any{
		"device_id":  d.DeviceID,
		"name":       d.Name,
		"created_at": d.CreatedAt,
	}
}

func (s *Server) issueTokens(ctx context.Context, u *store.User, dev *store.Device) (*tokenResponse, error) {
	access, err := auth.NewToken()
	if err != nil {
		return nil, err
	}
	refresh, err := auth.NewToken()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	sess := &store.Session{
		SessionID:        ulid.New("ses"),
		UserID:           u.UserID,
		DeviceID:         dev.DeviceID,
		CreatedAt:        formatTime(now),
		AccessTokenHash:  auth.HashToken(access),
		AccessExpiresAt:  formatTime(now.Add(accessTokenTTL)),
		RefreshTokenHash: auth.HashToken(refresh),
		RefreshExpiresAt: formatTime(now.Add(refreshTokenTTL)),
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return nil, err
	}
	return &tokenResponse{
		User:         s.tokenUserJSON(u),
		Device:       deviceJSON(dev),
		TokenType:    "Bearer",
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresIn:    int(accessTokenTTL.Seconds()),
	}, nil
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Handle      string `json:"handle"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		InviteCode  string `json:"invite_code"`
		DeviceName  string `json:"device_name"`
		Email       string `json:"email"`
		Pow         *struct {
			ChallengeID string `json:"challenge_id"`
			Nonce       string `json:"nonce"`
		} `json:"pow"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	settings, err := s.store.GetServerSettings(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	existingUsers, err := s.store.CountUsers(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	// The very first account on a fresh server is always allowed and becomes the
	// server administrator, regardless of the configured registration policy.
	firstUser := existingUsers == 0
	inviteCodeToConsume := ""
	if !firstUser {
		switch settings.RegistrationMode {
		case "open":
			// Anyone may register; invite codes are not required.
		case "invite":
			code := strings.TrimSpace(req.InviteCode)
			if code == "" {
				writeError(w, http.StatusForbidden, "invite_required", "an invite code is required to register on this server")
				return
			}
			inv, ierr := s.store.GetServerInviteByCode(r.Context(), code)
			if ierr != nil {
				if errors.Is(ierr, store.ErrNotFound) {
					writeError(w, http.StatusForbidden, "invite_invalid", "invite code is invalid, expired, or already used")
					return
				}
				s.log.Error("load server invite failed", "err", ierr)
				writeError(w, http.StatusInternalServerError, "internal_error", "failed to verify invite code")
				return
			}
			if !store.ServerInviteUsable(inv, time.Now()) {
				writeError(w, http.StatusForbidden, "invite_invalid", "invite code is invalid, expired, or already used")
				return
			}
			inviteCodeToConsume = code
		case "closed":
			writeError(w, http.StatusForbidden, "registration_disabled", "registration is closed on this server")
			return
		default:
			writeError(w, http.StatusForbidden, "registration_disabled", "registration is not open on this server")
			return
		}
	}
	localpart := handle.NormalizeLocalpart(req.Handle)
	if err := handle.ValidateUserLocalpart(localpart); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid or reserved handle")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "password must be 6-256 characters")
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = localpart
	}
	if utf8.RuneCountInString(displayName) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_request", "display_name must be at most 64 characters")
		return
	}
	devName := strings.TrimSpace(req.DeviceName)
	if devName == "" {
		devName = "Default"
	}
	if utf8.RuneCountInString(devName) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_name must be at most 64 characters")
		return
	}
	if !firstUser && settings.PowEnabled {
		if req.Pow == nil || strings.TrimSpace(req.Pow.ChallengeID) == "" || strings.TrimSpace(req.Pow.Nonce) == "" {
			writeError(w, http.StatusBadRequest, "pow_required", "proof-of-work challenge is required to register")
			return
		}
		if !s.consumePowChallenge(req.Pow.ChallengeID, req.Pow.Nonce) {
			writeError(w, http.StatusBadRequest, "pow_invalid", "proof-of-work verification failed; request a new challenge")
			return
		}
	}
	emailVerificationRequired := !firstUser && settings.EmailVerificationRequired
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if emailVerificationRequired {
		if s.cfg.Mailer == nil {
			writeError(w, http.StatusServiceUnavailable, "email_unavailable", "email verification is not configured on this server")
			return
		}
		if !validEmailAddress(email) {
			writeError(w, http.StatusBadRequest, "invalid_email", "a valid email address is required")
			return
		}
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.log.Error("password hash failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create account")
		return
	}
	now := formatTime(time.Now())
	u := &store.User{
		UserID:       ulid.New("usr"),
		Localpart:    localpart,
		DisplayName:  displayName,
		DMPolicy:     "open",
		PasswordHash: hash,
		CreatedAt:    now,
		IsAdmin:      firstUser,
	}
	if emailVerificationRequired {
		e := email
		u.Email = &e
	}
	if err := s.store.CreateUserWithServerInvite(r.Context(), u, inviteCodeToConsume, now); err != nil {
		if errors.Is(err, store.ErrInviteInvalid) {
			writeError(w, http.StatusForbidden, "invite_invalid", "invite code is invalid, expired, or already used")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict", "handle is already taken")
			return
		}
		s.log.Error("create user failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create account")
		return
	}
	if emailVerificationRequired {
		if err := s.sendEmailVerification(r.Context(), u); err != nil {
			s.log.Error("send verification email failed", "err", err)
			_, _ = s.store.DB().ExecContext(r.Context(), `DELETE FROM users WHERE user_id = ?`, u.UserID)
			writeError(w, http.StatusBadGateway, "email_send_failed", "failed to send verification email")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"verification_required": true,
			"handle":                s.fullHandle(u.Localpart),
			"email":                 email,
		})
		return
	}
	dev := &store.Device{
		DeviceID:  ulid.New("dev"),
		UserID:    u.UserID,
		Name:      devName,
		CreatedAt: now,
	}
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
	writeJSON(w, http.StatusCreated, resp)
}

// parseLoginHandle accepts "localpart" or "localpart@<this server>".
func (s *Server) parseLoginHandle(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if lp, srv, ok := handle.Split(raw); ok {
		if srv != s.cfg.ServerName {
			return "", false
		}
		raw = lp
	}
	lp := handle.NormalizeLocalpart(raw)
	if lp == "" || strings.Contains(lp, "@") {
		return "", false
	}
	return lp, true
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Handle     string `json:"handle"`
		Password   string `json:"password"`
		DeviceName string `json:"device_name"`
		DeviceID   string `json:"device_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	localpart, ok := s.parseLoginHandle(req.Handle)
	if !ok || req.Password == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid credentials")
		return
	}
	u, err := s.store.GetUserByLocalpart(r.Context(), localpart)
	if err != nil || u.IsBot {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid credentials")
		return
	}
	ok, err = auth.VerifyPassword(u.PasswordHash, req.Password)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid credentials")
		return
	}
	if u.DeletedAt != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid credentials")
		return
	}
	if settings, serr := s.store.GetServerSettings(r.Context()); serr == nil &&
		settings.EmailVerificationRequired && u.Email != nil && !u.EmailVerified {
		writeError(w, http.StatusForbidden, "email_not_verified", "email verification is required before logging in")
		return
	}
	mfa, mfaErr := s.store.GetMFA(r.Context(), u.UserID)
	if mfaErr != nil && !errors.Is(mfaErr, store.ErrNotFound) {
		s.log.Error("load MFA failed", "err", mfaErr)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load account security settings")
		return
	}
	if mfaErr == nil && mfa.Enabled {
		var deviceIDPtr, deviceNamePtr *string
		if req.DeviceID != "" {
			dev, derr := s.store.GetDevice(r.Context(), req.DeviceID)
			if derr != nil || dev.UserID != u.UserID || dev.RevokedAt != nil {
				writeError(w, http.StatusForbidden, "forbidden", "invalid device")
				return
			}
			id := dev.DeviceID
			deviceIDPtr = &id
		} else {
			name := strings.TrimSpace(req.DeviceName)
			if name == "" {
				name = "Linoa Client"
			}
			if utf8.RuneCountInString(name) > 64 {
				writeError(w, http.StatusBadRequest, "invalid_request", "device_name must be at most 64 characters")
				return
			}
			deviceNamePtr = &name
		}
		challengeToken, terr := auth.NewToken()
		if terr != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to start MFA challenge")
			return
		}
		now := time.Now().UTC()
		ch := &store.MFAChallenge{
			TokenHash: auth.HashToken(challengeToken), UserID: u.UserID,
			DeviceID: deviceIDPtr, DeviceName: deviceNamePtr,
			CreatedAt: formatTime(now), ExpiresAt: formatTime(now.Add(5 * time.Minute)),
		}
		if cerr := s.store.CreateMFAChallenge(r.Context(), ch); cerr != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to start MFA challenge")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"mfa_required": true, "mfa_token": challengeToken})
		return
	}

	var dev *store.Device
	if req.DeviceID != "" {
		dev, err = s.store.GetDevice(r.Context(), req.DeviceID)
		if err != nil || dev.UserID != u.UserID || dev.RevokedAt != nil {
			writeError(w, http.StatusForbidden, "forbidden", "invalid device")
			return
		}
	} else {
		name := strings.TrimSpace(req.DeviceName)
		if name == "" {
			name = "Linoa Client"
		}
		if utf8.RuneCountInString(name) > 64 {
			writeError(w, http.StatusBadRequest, "invalid_request", "device_name must be at most 64 characters")
			return
		}
		dev = &store.Device{
			DeviceID:  ulid.New("dev"),
			UserID:    u.UserID,
			Name:      name,
			CreatedAt: formatTime(time.Now()),
		}
		if err := s.store.CreateDevice(r.Context(), dev); err != nil {
			s.log.Error("create device failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to create device")
			return
		}
	}
	resp, err := s.issueTokens(r.Context(), u, dev)
	if err != nil {
		s.log.Error("issue tokens failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create session")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.RefreshToken) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}
	now := time.Now().UTC()
	hash := auth.HashToken(req.RefreshToken)
	sess, err := s.store.GetSessionByRefreshHash(r.Context(), hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if sid, used, lookupErr := s.store.RefreshTokenWasUsed(r.Context(), hash); lookupErr == nil && used {
				// Reuse of a rotated refresh token: revoke the session family.
				_ = s.store.RevokeSession(r.Context(), sid, formatTime(now))
			}
		}
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid refresh token")
		return
	}
	if sess.RevokedAt != nil || isExpired(sess.RefreshExpiresAt) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid refresh token")
		return
	}
	dev, err := s.store.GetDevice(r.Context(), sess.DeviceID)
	if err != nil || dev.RevokedAt != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "device revoked")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), sess.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "account not found")
		return
	}
	access, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to issue tokens")
		return
	}
	refresh, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to issue tokens")
		return
	}
	if err := s.store.RotateSession(r.Context(), sess.SessionID, hash,
		auth.HashToken(access), formatTime(now.Add(accessTokenTTL)),
		auth.HashToken(refresh), formatTime(now.Add(refreshTokenTTL)),
		formatTime(now),
	); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid refresh token")
			return
		}
		s.log.Error("rotate session failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to rotate session")
		return
	}
	writeJSON(w, http.StatusOK, &tokenResponse{
		User:         s.tokenUserJSON(u),
		Device:       deviceJSON(dev),
		TokenType:    "Bearer",
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresIn:    int(accessTokenTTL.Seconds()),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	now := formatTime(time.Now())
	_ = s.store.RevokeSession(r.Context(), ai.session.SessionID, now)
	if req.RefreshToken != "" {
		if other, err := s.store.GetSessionByRefreshHash(r.Context(), auth.HashToken(req.RefreshToken)); err == nil && other.UserID == ai.user.UserID {
			_ = s.store.RevokeSession(r.Context(), other.SessionID, now)
		}
	}
	writeNoContent(w)
}
