package api

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const botTokenTTL = 365 * 24 * time.Hour

func (s *Server) handleListServerBots(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	bots, err := s.store.ListBotUsers(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(bots))
	for _, b := range bots {
		out = append(out, s.selfUserJSON(b))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": out})
}

func (s *Server) handleCreateServerBot(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	var req struct {
		Handle      string `json:"handle"`
		DisplayName string `json:"display_name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	localpart := handle.NormalizeLocalpart(req.Handle)
	if err := handle.ValidateUserLocalpart(localpart); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid or reserved handle")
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
	now := time.Now().UTC()
	nowStr := formatTime(now)
	u := &store.User{
		UserID:       ulid.New("usr"),
		Localpart:    localpart,
		DisplayName:  displayName,
		DMPolicy:     "open",
		PasswordHash: "!",
		CreatedAt:    nowStr,
		IsBot:        true,
	}
	if err := s.store.CreateUser(r.Context(), u); err != nil {
		if err == store.ErrConflict {
			writeError(w, http.StatusConflict, "conflict", "handle is already taken")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	dev := &store.Device{DeviceID: ulid.New("dev"), UserID: u.UserID, Name: "Bot API", CreatedAt: nowStr}
	if err := s.store.CreateDevice(r.Context(), dev); err != nil {
		s.log.Error("create bot device failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create bot device")
		return
	}
	access, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to issue bot token")
		return
	}
	refresh, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to issue bot token")
		return
	}
	expiresAt := formatTime(now.Add(botTokenTTL))
	sess := &store.Session{
		SessionID:        ulid.New("ses"),
		UserID:           u.UserID,
		DeviceID:         dev.DeviceID,
		CreatedAt:        nowStr,
		AccessTokenHash:  auth.HashToken(access),
		AccessExpiresAt:  expiresAt,
		RefreshTokenHash: auth.HashToken(refresh),
		RefreshExpiresAt: expiresAt,
	}
	if err := s.store.CreateSession(r.Context(), sess); err != nil {
		s.log.Error("create bot session failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create bot session")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"bot":           s.selfUserJSON(u),
		"access_token":  access,
		"refresh_token": refresh,
		"device_id":     dev.DeviceID,
		"expires_at":    expiresAt,
	})
}

func (s *Server) handleDeleteServerBot(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	bot, err := s.store.GetUserByID(r.Context(), r.PathValue("user_id"))
	if err != nil || !bot.IsBot || bot.DeletedAt != nil {
		writeError(w, http.StatusNotFound, "not_found", "bot not found")
		return
	}
	botHandle := s.fullHandle(bot.Localpart)
	owned, err := s.store.CountOwnedCommunities(r.Context(), botHandle)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if owned > 0 {
		writeError(w, http.StatusConflict, "owner_has_communities", "transfer or delete owned communities before deleting this bot")
		return
	}
	communities, err := s.store.ListCommunitiesByMember(r.Context(), botHandle)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	for _, c := range communities {
		if err := s.svc.LeaveCommunity(r.Context(), bot, c.CommunityID); err != nil {
			writeError(w, http.StatusConflict, "leave_failed", err.Error())
			return
		}
	}
	now := formatTime(time.Now())
	_ = s.store.RevokeAllSessions(r.Context(), bot.UserID, now, "")
	_ = s.store.DeleteDevicesForUser(r.Context(), bot.UserID)
	if err := s.store.SoftDeleteUser(r.Context(), bot.UserID, now); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}
