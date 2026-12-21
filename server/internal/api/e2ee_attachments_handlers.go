package api

import (
	"io"
	"net/http"
	"strconv"
)

func (s *Server) handleCreateE2EEAttachment(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		SizeBytes int64  `json:"size_bytes"`
		SHA256    string `json:"sha256"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	upload, err := s.svc.CreateE2EEAttachment(r.Context(), ai.user, req.SizeBytes, req.SHA256)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, upload)
}

func (s *Server) handleUploadE2EEAttachmentContent(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if r.ContentLength > maxAttachmentBody {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "attachment exceeds maximum size")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxAttachmentBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "failed to read attachment body")
		return
	}
	if len(data) > maxAttachmentBody {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "attachment exceeds maximum size")
		return
	}
	if err := s.svc.UploadE2EEAttachmentContent(r.Context(), ai.user, r.PathValue("attachment_id"), data); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleGetE2EEAttachment(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	_, data, err := s.svc.GetE2EEAttachmentContent(r.Context(), ai.user, r.PathValue("attachment_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
