package api

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/store"
)

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	m := s.selfUserJSON(ai.user)
	m["mfa_enabled"] = false
	if mfa, err := s.store.GetMFA(r.Context(), ai.user.UserID); err == nil && mfa.Enabled {
		m["mfa_enabled"] = true
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handlePatchMe(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		DisplayName        *string `json:"display_name"`
		Bio                *string `json:"bio"`
		DMPolicy           *string `json:"dm_policy"`
		AvatarAttachmentID *string `json:"avatar_attachment_id"`
		PresenceStatus     *string `json:"presence_status"`
		StatusText         *string `json:"status_text"`
		StatusEmoji        *string `json:"status_emoji"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	before := *ai.user
	displayName := ai.user.DisplayName
	if req.DisplayName != nil {
		displayName = strings.TrimSpace(*req.DisplayName)
		if n := utf8.RuneCountInString(displayName); n < 1 || n > 64 {
			writeError(w, http.StatusBadRequest, "invalid_request", "display_name must be 1-64 characters")
			return
		}
	}
	bio := ai.user.Bio
	if req.Bio != nil {
		bio = *req.Bio
		if utf8.RuneCountInString(bio) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "bio must be at most 500 characters")
			return
		}
	}
	dmPolicy := ai.user.DMPolicy
	if req.DMPolicy != nil {
		dmPolicy = *req.DMPolicy
		switch dmPolicy {
		case "open", "requests", "closed":
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "dm_policy must be open, requests, or closed")
			return
		}
	}
	if req.AvatarAttachmentID != nil {
		if _, err := s.svc.UpdateUserAvatar(r.Context(), ai.user, *req.AvatarAttachmentID); err != nil {
			s.writeCoreError(w, err)
			return
		}
	}
	if req.PresenceStatus != nil || req.StatusText != nil || req.StatusEmoji != nil {
		presence := ai.user.PresenceStatus
		if req.PresenceStatus != nil {
			presence = *req.PresenceStatus
		}
		statusText := ai.user.StatusText
		if req.StatusText != nil {
			statusText = *req.StatusText
		}
		statusEmoji := ai.user.StatusEmoji
		if req.StatusEmoji != nil {
			statusEmoji = *req.StatusEmoji
		}
		if _, err := s.svc.SetUserStatus(r.Context(), ai.user, presence, statusText, statusEmoji); err != nil {
			s.writeCoreError(w, err)
			return
		}
		// Reload the user so the response reflects the new status.
		if fresh, err := s.store.GetUserByID(r.Context(), ai.user.UserID); err == nil {
			ai.user = fresh
		}
	}
	if err := s.store.UpdateUserProfile(r.Context(), ai.user.UserID, displayName, bio, dmPolicy); err != nil {
		s.log.Error("update profile failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to update profile")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), ai.user.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to load profile")
		return
	}
	displayChanged := before.DisplayName != u.DisplayName
	avatarChanged := (before.AvatarJSON == nil) != (u.AvatarJSON == nil) ||
		(before.AvatarJSON != nil && u.AvatarJSON != nil && *before.AvatarJSON != *u.AvatarJSON)
	statusChanged := before.StatusText != u.StatusText || before.StatusEmoji != u.StatusEmoji
	if displayChanged || avatarChanged || statusChanged {
		if err := s.svc.PropagateProfileUpdate(r.Context(), u, displayChanged, avatarChanged, statusChanged); err != nil {
			s.log.Warn("profile update propagation failed", "err", err)
		}
	}
	writeJSON(w, http.StatusOK, s.selfUserJSON(u))
}

func (s *Server) handleGetUser(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	profile, err := s.svc.GetUserProfile(r.Context(), r.PathValue("handle"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	devices, err := s.store.ListDevicesByUser(r.Context(), ai.user.UserID)
	if err != nil {
		s.log.Error("list devices failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to list devices")
		return
	}
	out := make([]map[string]any, 0, len(devices))
	for _, d := range devices {
		sessions, err := s.store.ListSessionsByDevice(r.Context(), d.DeviceID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to list sessions")
			return
		}
		active := make([]map[string]any, 0, len(sessions))
		currentSessionID := ""
		if ai.session != nil {
			currentSessionID = ai.session.SessionID
		}
		for _, sess := range sessions {
			if sess.RevokedAt != nil || isExpired(sess.RefreshExpiresAt) {
				continue
			}
			active = append(active, map[string]any{
				"session_id": sess.SessionID,
				"created_at": sess.CreatedAt,
				"current":    currentSessionID != "" && sess.SessionID == currentSessionID,
			})
		}
		dev := deviceJSON(d)
		dev["revoked"] = d.RevokedAt != nil
		out = append(out, map[string]any{
			"device":       dev,
			"current":      d.DeviceID == ai.device.DeviceID,
			"last_seen_at": nil,
			"sessions":     active,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	deviceID := r.PathValue("device_id")
	if deviceID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_id is required")
		return
	}
	if err := s.store.RevokeDevice(r.Context(), ai.user.UserID, deviceID, formatTime(time.Now())); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "device not found")
			return
		}
		s.log.Error("revoke device failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to revoke device")
		return
	}
	writeNoContent(w)
}
