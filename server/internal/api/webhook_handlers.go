package api

import (
	"io"
	"net/http"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/core"
)

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	list, err := s.svc.ListWebhooks(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.WebhookView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": list})
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.CreateWebhookInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	view, err := s.svc.CreateWebhook(r.Context(), ai.user, r.PathValue("community_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"webhook": view})
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.DeleteWebhook(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("webhook_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

// handleExecuteWebhook is the public incoming-webhook endpoint. The secret
// token in the path authenticates the request.
func (s *Server) handleExecuteWebhook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "text/plain") {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
			return
		}
		req.Content = string(raw)
	} else if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.ExecuteWebhook(r.Context(), r.PathValue("webhook_id"), r.PathValue("token"), req.Content)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"event": ev})
}
