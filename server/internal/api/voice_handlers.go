package api

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/federation"
)

func (s *Server) handleFedVoiceJoin(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.VoiceJoinRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed voice join request")
		return
	}
	resp, err := s.svc.HostVoiceJoin(r.Context(), caller, req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFedVoiceLeave(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.VoiceLeaveRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed voice leave request")
		return
	}
	if err := s.svc.HostVoiceLeave(r.Context(), caller, req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleFedVoiceSignal(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.VoiceSignalRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed voice signal request")
		return
	}
	if err := s.svc.HostVoiceSignal(r.Context(), caller, req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleFedVoiceEvents(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.VoiceEventsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed voice events request")
		return
	}
	if err := s.svc.HandleVoiceEvents(r.Context(), caller, req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true})
}

func (s *Server) handleVoiceIceServers(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ttl := s.cfg.TurnTTL
	if ttl <= 0 {
		ttl = 3600
	}
	var stunURLs, turnURLs []string
	for _, raw := range s.cfg.TurnURLs {
		u := strings.TrimSpace(raw)
		if u == "" {
			continue
		}
		lower := strings.ToLower(u)
		if strings.HasPrefix(lower, "stun:") || strings.HasPrefix(lower, "stuns:") {
			stunURLs = append(stunURLs, u)
		} else {
			turnURLs = append(turnURLs, u)
		}
	}
	servers := []map[string]any{}
	if len(stunURLs) > 0 {
		servers = append(servers, map[string]any{"urls": stunURLs})
	}
	turnConfigured := false
	var expiresAt time.Time
	if len(turnURLs) > 0 {
		entry := map[string]any{"urls": turnURLs}
		if strings.TrimSpace(s.cfg.TurnSecret) != "" {
			expiresAt = time.Now().UTC().Add(time.Duration(ttl) * time.Second)
			username := fmt.Sprintf("%d:%s", expiresAt.Unix(), ai.user.UserID)
			mac := hmac.New(sha1.New, []byte(s.cfg.TurnSecret))
			_, _ = mac.Write([]byte(username))
			entry["username"] = username
			entry["credential"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
			turnConfigured = true
		}
		servers = append(servers, entry)
	}
	resp := map[string]any{
		"ice_servers":     servers,
		"ttl":             ttl,
		"turn_configured": turnConfigured,
	}
	if !expiresAt.IsZero() {
		resp["expires_at"] = expiresAt.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}
