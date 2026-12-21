package api

import "net/http"

func (s *Server) handleListBookmarks(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	bookmarks, err := s.svc.ListBookmarks(r.Context(), ai.user, parseLimit(r.URL.Query(), 100))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookmarks": bookmarks})
}

func (s *Server) handleAddBookmark(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.BookmarkMessage(r.Context(), ai.user, r.PathValue("event_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookmarked": true})
}

func (s *Server) handleRemoveBookmark(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.RemoveBookmark(r.Context(), ai.user, r.PathValue("event_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookmarked": false})
}
