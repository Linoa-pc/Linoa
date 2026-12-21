package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/federation"
)

func (s *Server) handlePutIdentityKey(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.IdentityKeyInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if err := s.svc.RegisterIdentityKey(r.Context(), ai.user, in); err != nil {
		s.writeCoreError(w, err)
		return
	}
	u, err := s.store.GetUserByID(r.Context(), ai.user.UserID)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.selfUserJSON(u))
}

func (s *Server) handleDeleteIdentityKey(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.RemoveIdentityKey(r.Context(), ai.user); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handlePutDeviceKey(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		IdentityKey string `json:"identity_key"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.IdentityKey) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "identity_key is required")
		return
	}
	res, err := s.svc.PublishDeviceKey(r.Context(), ai.user, r.PathValue("device_id"), req.IdentityKey)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePutDeviceCertificate(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		IdentityCert json.RawMessage `json:"identity_cert"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.IdentityCert) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "identity_cert is required")
		return
	}
	if err := s.svc.PublishDeviceCertificate(r.Context(), ai.user, ai.device.DeviceID, r.PathValue("device_id"), req.IdentityCert); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handlePutKeyPackages(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.KeyPackagesInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if err := s.svc.PublishKeyPackages(r.Context(), ai.user, ai.device.DeviceID, r.PathValue("device_id"), in); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleGetE2EEUser(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	resp, err := s.svc.ListE2EEUser(r.Context(), ai.user, r.PathValue("handle"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleClaimKeyPackages(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req federation.ClaimKeyPackagesRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	resp, err := s.svc.ClaimKeyPackages(r.Context(), ai.user, r.PathValue("handle"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSendEnvelope(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.SendEnvelopeInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ack, err := s.svc.SendEnvelope(r.Context(), ai.user, in, strings.TrimSpace(r.Header.Get("Linoa-Idempotency-Key")))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, ack)
}

func (s *Server) handlePullEnvelopes(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
		limit = n
	}
	page, err := s.svc.PullEnvelopes(r.Context(), ai.user, r.URL.Query().Get("since"), limit)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleAckEnvelopes(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		EnvelopeIDs []string `json:"envelope_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if err := s.svc.AckEnvelopes(r.Context(), ai.user, ai.device.DeviceID, req.EnvelopeIDs); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleListDMRequests(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	requests, err := s.svc.ListDMRequests(r.Context(), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": requests})
}

func (s *Server) handleAcceptDMRequest(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.AcceptDMRequest(r.Context(), ai.user, r.PathValue("handle")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleRejectDMRequest(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.RejectDMRequest(r.Context(), ai.user, r.PathValue("handle")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleBlockPeer(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.SetPeerBlock(r.Context(), ai.user, r.PathValue("handle"), true); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleUnblockPeer(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.SetPeerBlock(r.Context(), ai.user, r.PathValue("handle"), false); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

// ---- Federation endpoints ----

func (s *Server) handleFedE2EEUser(w http.ResponseWriter, r *http.Request, caller string) {
	resp, err := s.svc.HostE2EEUser(r.Context(), caller, r.PathValue("localpart"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFedClaimKeyPackages(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.ClaimKeyPackagesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed claim request")
		return
	}
	resp, err := s.svc.HostClaimKeyPackages(r.Context(), caller, r.PathValue("localpart"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFedSubmitEnvelope(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.SubmitEnvelopeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed envelope")
		return
	}
	seq, duplicate, err := s.svc.HostSubmitEnvelope(r.Context(), caller, req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	writeJSON(w, status, federation.SubmitEnvelopeResponse{EnvelopeSeq: seq})
}

func (s *Server) handleFedDeliverEnvelope(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.SubmitEnvelopeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed envelope")
		return
	}
	if err := s.svc.HostDeliverEnvelope(r.Context(), caller, req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true})
}
