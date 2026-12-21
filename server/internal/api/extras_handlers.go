package api

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/core"
)

const maxAttachmentBody = 26_214_400 // 25 MiB

// ---- Invites ----

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.CreateInviteInput
	if err := decodeOptionalJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	inv, err := s.svc.CreateInvite(r.Context(), ai.user, r.PathValue("community_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite": inv})
}

func (s *Server) handleListInvites(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	invites, err := s.svc.ListInvites(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if invites == nil {
		invites = []core.InviteView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (s *Server) handleRevokeInvite(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.RevokeInvite(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("invite_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleResolveInvite(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Host string `json:"host"`
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	res, err := s.svc.ResolveInvite(r.Context(), ai.user, req.Host, req.Code)
	if err != nil {
		if errors.Is(err, core.ErrInviteInvalid) {
			writeError(w, http.StatusNotFound, "invite_invalid", "invite code is invalid or expired")
			return
		}
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- Join requests ----

func (s *Server) handleGetJoinRequest(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	view, err := s.svc.GetJoinRequestStatus(r.Context(), ai.user, r.PathValue("request_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleListJoinRequests(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	list, err := s.svc.ListJoinRequests(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.JoinRequestView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"join_requests": list})
}

func (s *Server) handleApproveJoinRequest(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.ApproveJoinRequest(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("request_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleDenyJoinRequest(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Reason *string `json:"reason"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if err := s.svc.DenyJoinRequest(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("request_id"), req.Reason); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "denied"})
}

// ---- Attachments and avatars ----

func (s *Server) handleCreateAttachment(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		SizeBytes   int64  `json:"size_bytes"`
		SHA256      string `json:"sha256"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	upload, err := s.svc.CreateAttachment(r.Context(), ai.user, req.Filename, req.ContentType, req.SizeBytes, req.SHA256)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, upload)
}

func (s *Server) handleUploadAttachmentContent(w http.ResponseWriter, r *http.Request, ai *authInfo) {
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
	if err := s.svc.UploadAttachmentContent(r.Context(), ai.user, r.PathValue("attachment_id"), data); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) writeMediaBytes(w http.ResponseWriter, contentType, filename string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	cd := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if cd == "" {
		cd = "attachment"
	}
	w.Header().Set("Content-Disposition", cd)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleGetAttachment(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	att, data, err := s.svc.GetAttachmentContent(r.Context(), ai.user, r.PathValue("attachment_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, att.ContentType, att.Filename, data)
}

func (s *Server) handleGetUserAvatar(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	content, err := s.svc.GetUserAvatar(r.Context(), r.PathValue("handle"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, content.ContentType, "avatar", content.Data)
}

var _ = strings.TrimSpace
