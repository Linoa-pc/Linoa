package api

import (
	"net/http"
	"strings"
)

func (s *Server) handleSearchMessages(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "q is required")
		return
	}
	results, err := s.svc.SearchMessages(
		r.Context(), ai.user, query, strings.TrimSpace(q.Get("community_id")), strings.TrimSpace(q.Get("channel_id")), parseLimit(q, 50),
	)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
