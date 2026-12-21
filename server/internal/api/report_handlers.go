package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
)

func (s *Server) handleReportMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	report, created, err := s.svc.ReportMessage(r.Context(), ai.user, r.PathValue("event_id"), req.Reason)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"report": report, "created": created})
}

func (s *Server) handleListReports(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	reports, err := s.svc.ListReports(r.Context(), ai.user, r.PathValue("community_id"), r.URL.Query().Get("status"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if reports == nil {
		reports = []core.ReportView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": reports})
}

func (s *Server) handleUpdateReport(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	report, err := s.svc.UpdateReport(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("report_id"), req.Status, req.Note)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": report})
}
