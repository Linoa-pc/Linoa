package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
)

func (s *Server) handleGetNotificationPrefs(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	prefs, err := s.svc.GetNotificationPrefs(r.Context(), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}

func (s *Server) handleSetNotificationPrefs(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.NotificationPrefsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	prefs, err := s.svc.SetNotificationPrefs(r.Context(), ai.user, in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prefs)
}
