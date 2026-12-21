package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/federation"
)

func (s *Server) handleFedCreateWebhook(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.WebhookCreateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed webhook request")
		return
	}
	view, err := s.svc.HostCreateWebhook(r.Context(), caller, r.PathValue("community_id"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"webhook": view})
}

func (s *Server) handleFedListWebhooks(w http.ResponseWriter, r *http.Request, caller string) {
	actor := r.URL.Query().Get("actor")
	list, err := s.svc.HostListWebhooks(r.Context(), caller, r.PathValue("community_id"), actor)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.WebhookView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": list})
}

func (s *Server) handleFedDeleteWebhook(w http.ResponseWriter, r *http.Request, caller string) {
	actor := r.URL.Query().Get("actor")
	if err := s.svc.HostDeleteWebhook(r.Context(), caller, r.PathValue("community_id"), r.PathValue("webhook_id"), actor); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}
