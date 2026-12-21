package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
)

func (s *Server) handleListOwnBotCommands(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsBot {
		writeError(w, http.StatusForbidden, "forbidden", "bot account required")
		return
	}
	cmds, err := s.svc.ListOwnBotCommands(r.Context(), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
}

func (s *Server) handleRegisterBotCommand(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsBot {
		writeError(w, http.StatusForbidden, "forbidden", "bot account required")
		return
	}
	var in core.RegisterBotCommandInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	view, created, err := s.svc.RegisterBotCommand(r.Context(), ai.user, r.PathValue("name"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"command": view})
}

func (s *Server) handleDeleteOwnBotCommand(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsBot {
		writeError(w, http.StatusForbidden, "forbidden", "bot account required")
		return
	}
	if err := s.svc.DeleteBotCommand(r.Context(), ai.user, r.PathValue("name")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleListCommunityBotCommands(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	cmds, err := s.svc.ListCommunityBotCommands(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
}
