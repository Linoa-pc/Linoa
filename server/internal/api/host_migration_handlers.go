package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/store"
)

func migrationView(m *store.CommunityMigration) map[string]any {
	if m == nil {
		return nil
	}
	return map[string]any{
		"community_id":         m.CommunityID,
		"from_host":            m.FromHost,
		"new_host":             m.NewHost,
		"old_handle":           m.OldHandle,
		"new_handle":           m.NewHandle,
		"last_seq_before":      m.LastSeqBefore,
		"last_event_id_before": m.LastEventIDBefore,
		"commit_event_id":      m.CommitEventID,
		"status":               m.Status,
		"last_error":           m.LastError,
		"created_at":           m.CreatedAt,
		"completed_at":         m.CompletedAt,
	}
}

func (s *Server) handleMigrateCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		NewHost      string `json:"new_host"`
		NewLocalpart string `json:"new_localpart"`
	}
	if err := decodeJSON(r, &req); err != nil || req.NewHost == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "new_host is required")
		return
	}
	m, ev, err := s.svc.MigrateCommunity(r.Context(), ai.user, r.PathValue("community_id"), req.NewHost, req.NewLocalpart)
	if err != nil {
		if m != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":     map[string]any{"code": "import_failed", "message": err.Error()},
				"migration": migrationView(m),
			})
			return
		}
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "community.migrate", r.PathValue("community_id"), req.NewHost)
	writeJSON(w, http.StatusOK, map[string]any{"migration": migrationView(m), "event": ev})
}

func (s *Server) handleRetryCommunityMigration(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	m, err := s.svc.RetryCommunityMigration(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "community.migrate.retry", r.PathValue("community_id"), "")
	writeJSON(w, http.StatusOK, map[string]any{"migration": migrationView(m)})
}

func (s *Server) handleGetCommunityMigration(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if ai.user == nil || !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator required")
		return
	}
	m, err := s.store.GetCommunityMigration(r.Context(), r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, core.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"migration": migrationView(m)})
}
