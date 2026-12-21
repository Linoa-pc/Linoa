package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/store"
)

func (s *Server) handleListFederationBlocks(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	blocks, err := s.store.ListFederationBlocks(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, map[string]any{"server": b.Server, "reason": b.Reason, "created_at": b.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"blocks": out})
}

func (s *Server) handleCreateFederationBlock(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	var req struct {
		Server string `json:"server"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	normalized, err := servername.Normalize(req.Server)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid server name")
		return
	}
	if normalized == s.cfg.ServerName {
		writeError(w, http.StatusBadRequest, "invalid_request", "cannot block this server itself")
		return
	}
	block, err := s.store.UpsertFederationBlock(r.Context(), normalized, strings.TrimSpace(req.Reason), formatTime(time.Now()))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "federation.block", block.Server, block.Reason)
	writeJSON(w, http.StatusCreated, map[string]any{
		"block": map[string]any{"server": block.Server, "reason": block.Reason, "created_at": block.CreatedAt},
	})
}

func (s *Server) handleDeleteFederationBlock(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	normalized, err := servername.Normalize(r.PathValue("server"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid server name")
		return
	}
	if err := s.store.DeleteFederationBlock(r.Context(), normalized); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "server is not blocked")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "federation.unblock", normalized, "")
	writeNoContent(w)
}
