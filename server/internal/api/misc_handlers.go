package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/handle"
)

func (s *Server) handleDescriptor(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetServerSettings(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	desc, err := s.svc.BuildDescriptor(settings)
	if err != nil {
		s.log.Error("build descriptor failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to build server descriptor")
		return
	}
	w.Header().Set("Cache-Control", "max-age=300")
	writeJSON(w, http.StatusOK, desc)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "route not found")
}

func (s *Server) handleWebFinger(w http.ResponseWriter, r *http.Request) {
	resource := r.URL.Query().Get("resource")
	if !strings.HasPrefix(resource, "acct:") {
		writeError(w, http.StatusBadRequest, "invalid_request", "unsupported WebFinger resource")
		return
	}
	acct := strings.TrimPrefix(resource, "acct:")
	localpart, srv, ok := handle.Split(acct)
	if !ok || srv != s.cfg.ServerName {
		writeError(w, http.StatusNotFound, "not_found", "unknown user")
		return
	}
	localpart = handle.NormalizeLocalpart(localpart)
	u, err := s.store.GetUserByLocalpart(r.Context(), localpart)
	if err != nil || u.DeletedAt != nil {
		writeError(w, http.StatusNotFound, "not_found", "unknown user")
		return
	}
	w.Header().Set("Content-Type", "application/jrd+json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"subject": "acct:" + handle.Format(localpart, s.cfg.ServerName),
		"links": []map[string]any{{
			"rel":  "urn:linoa:rel:actor",
			"type": "application/json",
			"href": "https://" + s.cfg.ServerName + "/federation/v1/users/" + localpart,
		}},
	})
}
