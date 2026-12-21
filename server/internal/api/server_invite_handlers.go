package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
)

func (s *Server) handleListServerInvites(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	invites, err := s.svc.ListServerInvites(r.Context(), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if invites == nil {
		invites = []core.ServerInviteView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (s *Server) handleCreateServerInvite(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.CreateServerInviteInput
	if err := decodeOptionalJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	inv, err := s.svc.CreateServerInvite(r.Context(), ai.user, in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "server.invite.created", inv.InviteID, inv.Code)
	writeJSON(w, http.StatusCreated, map[string]any{"invite": inv})
}

func (s *Server) handleRevokeServerInvite(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.RevokeServerInvite(r.Context(), ai.user, r.PathValue("invite_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "server.invite.revoked", r.PathValue("invite_id"), "")
	writeNoContent(w)
}
