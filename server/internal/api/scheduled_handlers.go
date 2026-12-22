package api

import (
	"errors"
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/store"
)

func (s *Server) handleScheduleMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.ScheduleMessageInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	view, err := s.svc.ScheduleMessage(r.Context(), ai.user, r.PathValue("channel_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"scheduled_message": view})
}

func (s *Server) handleListScheduledMessages(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	views, err := s.svc.ListScheduledMessages(r.Context(), ai.user, r.URL.Query().Get("channel_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scheduled_messages": views})
}

func (s *Server) handleCancelScheduledMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.CancelScheduledMessage(r.Context(), ai.user, r.PathValue("schedule_id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "scheduled message not found")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleMessageHistory(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	view, err := s.svc.MessageHistory(r.Context(), ai.user, r.PathValue("event_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
