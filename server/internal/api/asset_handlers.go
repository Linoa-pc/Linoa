package api

import "net/http"

func (s *Server) handleListCommunityAssets(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	assets, err := s.svc.ListCommunityAssets(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assets)
}

func (s *Server) handleCreateCommunityAsset(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Kind         string `json:"kind"`
		Name         string `json:"name"`
		AttachmentID string `json:"attachment_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	asset, ev, err := s.svc.CreateCommunityAsset(r.Context(), ai.user, r.PathValue("community_id"), req.Kind, req.Name, req.AttachmentID)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"asset": asset, "event": ev})
}

func (s *Server) handleDeleteCommunityAsset(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.DeleteCommunityAsset(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("asset_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleGetCommunityAssetImage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	content, err := s.svc.GetCommunityAssetImage(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("asset_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, content.ContentType, "asset", content.Data)
}

func (s *Server) handleFedCommunityAssetImage(w http.ResponseWriter, r *http.Request, caller string) {
	content, err := s.svc.HostCommunityAssetImage(r.Context(), caller, r.PathValue("community_id"), r.PathValue("asset_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, content.ContentType, "asset", content.Data)
}
