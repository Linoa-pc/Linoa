package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/federation"
)

func (s *Server) handleGetCommunityCheckpoint(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	cp, err := s.svc.CommunityCheckpointForUser(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoint": cp})
}

func (s *Server) handleListCommunityEquivocation(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	proofs, err := s.svc.ListCommunityEquivocation(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proofs": proofs})
}

func (s *Server) handleListServerEquivocation(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	proofs, err := s.svc.ListAllEquivocationProofs(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proofs": proofs})
}

func (s *Server) handleSyncServerCheckpoints(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if !ai.user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "server administrator only")
		return
	}
	synced, err := s.svc.SyncCheckpointsOnce(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	proofs, err := s.svc.ListAllEquivocationProofs(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced, "proofs": proofs})
}

func (s *Server) handleFedCommunityCheckpoint(w http.ResponseWriter, r *http.Request, caller string) {
	cp, err := s.svc.FederationCheckpoint(r.Context(), caller, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoint": cp})
}

func (s *Server) handleFedCommunityCheckpoints(w http.ResponseWriter, r *http.Request, caller string) {
	cps, err := s.svc.FederationCheckpoints(r.Context(), caller, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if cps == nil {
		cps = []federation.CommunityCheckpoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoints": cps})
}
