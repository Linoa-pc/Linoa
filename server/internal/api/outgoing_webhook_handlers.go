package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
)

func (s *Server) handleListOutgoingWebhooks(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	list, err := s.svc.ListOutgoingWebhooks(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.OutgoingWebhookView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": list})
}

func (s *Server) handleCreateOutgoingWebhook(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.CreateOutgoingWebhookInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	view, err := s.svc.CreateOutgoingWebhook(r.Context(), ai.user, r.PathValue("community_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"webhook": view})
}

func (s *Server) handleDeleteOutgoingWebhook(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.DeleteOutgoingWebhook(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("webhook_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}
