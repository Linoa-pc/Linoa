package api

import (
	"errors"
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/federation"
)

func (s *Server) handleFedResolveInvite(w http.ResponseWriter, r *http.Request, caller string) {
	view, err := s.svc.HostResolveInvite(r.Context(), caller, r.PathValue("code"))
	if err != nil {
		if errors.Is(err, core.ErrInviteInvalid) {
			writeError(w, http.StatusNotFound, "invite_invalid", "invite code is invalid or expired")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"community": view, "invite_valid": true})
}

func (s *Server) handleFedCreateInvite(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.InviteCreateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed invite request")
		return
	}
	inv, err := s.svc.HostCreateInvite(r.Context(), caller, r.PathValue("community_id"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite": inv})
}

func (s *Server) handleFedListInvites(w http.ResponseWriter, r *http.Request, caller string) {
	actor := r.URL.Query().Get("actor")
	list, err := s.svc.HostListInvites(r.Context(), caller, r.PathValue("community_id"), actor)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.InviteView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": list})
}

func (s *Server) handleFedRevokeInvite(w http.ResponseWriter, r *http.Request, caller string) {
	actor := r.URL.Query().Get("actor")
	if err := s.svc.HostRevokeInvite(r.Context(), caller, r.PathValue("community_id"), r.PathValue("invite_id"), actor); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}
