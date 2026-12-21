package api

import (
	"net/http"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/federation"
)

func (s *Server) handleFedCreateReport(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.ReportCreateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed report request")
		return
	}
	report, created, err := s.svc.HostCreateReport(r.Context(), caller, r.PathValue("community_id"), req)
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

func (s *Server) handleFedListReports(w http.ResponseWriter, r *http.Request, caller string) {
	actor := r.URL.Query().Get("actor")
	status := r.URL.Query().Get("status")
	list, err := s.svc.HostListReports(r.Context(), caller, r.PathValue("community_id"), actor, status)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.ReportView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": list})
}

func (s *Server) handleFedUpdateReport(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.ReportUpdateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed report update request")
		return
	}
	report, err := s.svc.HostUpdateReport(r.Context(), caller, r.PathValue("community_id"), r.PathValue("report_id"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": report})
}
