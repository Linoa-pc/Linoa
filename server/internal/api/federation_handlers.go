package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/servername"
	"github.com/studio-nosa/linoa/server/internal/signing"
)

type federationHandler func(http.ResponseWriter, *http.Request, string)

const maxFederationBody = maxAttachmentBody + (1 << 20)

// federationAuth verifies the linoa-s2s-v1 request signature from a peer server.
func (s *Server) federationAuth(next federationHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller := r.Header.Get(signing.HeaderServer)
		if normalized, err := servername.Normalize(caller); err == nil {
			caller = normalized
		}
		if caller != "" {
			if blocked, err := s.store.IsServerBlocked(r.Context(), caller); err != nil || blocked {
				if err == nil && blocked {
					writeError(w, http.StatusForbidden, "server_blocked", "this server is blocked")
					return
				}
			}
		}
		keyID := r.Header.Get(signing.HeaderKeyID)
		timestamp := r.Header.Get(signing.HeaderTimestamp)
		signature := r.Header.Get(signing.HeaderSignature)
		var body []byte
		if r.Body != nil {
			b, err := io.ReadAll(io.LimitReader(r.Body, maxFederationBody+1))
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
				return
			}
			if len(b) > maxFederationBody {
				writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body too large")
				return
			}
			body = b
		}
		if err := s.svc.Federation().VerifyIncoming(r.Context(), caller, keyID, timestamp, signature, r.Method, r.URL.RequestURI(), body); err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next(w, r, caller)
	}
}

func (s *Server) handleFedCommunity(w http.ResponseWriter, r *http.Request, caller string) {
	view, err := s.svc.CommunityDescriptorForPeer(r.Context(), r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleFedByHandle(w http.ResponseWriter, r *http.Request, caller string) {
	localpart := handle.NormalizeLocalpart(r.PathValue("localpart"))
	view, err := s.svc.CommunityDescriptorByLocalpart(r.Context(), localpart)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleFedJoin(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.JoinRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed join request")
		return
	}
	resp, err := s.svc.HostJoin(r.Context(), caller, r.PathValue("community_id"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if resp.Status == "pending" {
		writeJSON(w, http.StatusAccepted, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFedJoinRequestStatus(w http.ResponseWriter, r *http.Request, caller string) {
	resp, err := s.svc.HostJoinRequestStatus(r.Context(), caller, r.PathValue("community_id"), r.PathValue("request_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, federation.JoinStatusResponse{
		RequestID: resp.RequestID, CommunityID: r.PathValue("community_id"), Status: resp.Status, Community: resp.Community,
	})
}

func (s *Server) handleFedLeave(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.LeaveRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed leave request")
		return
	}
	if err := s.svc.HostLeave(r.Context(), caller, r.PathValue("community_id"), req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleFedSubmitEvent(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.SubmitEventRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed event submission")
		return
	}
	ev, created, err := s.svc.HostSubmitEvent(r.Context(), caller, r.PathValue("community_id"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if ev == nil {
		writeJSON(w, http.StatusOK, map[string]any{"event": nil})
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"event": ev})
}

func (s *Server) handleFedMembers(w http.ResponseWriter, r *http.Request, caller string) {
	members, err := s.svc.FederationMembers(r.Context(), caller, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if members == nil {
		members = []core.MemberView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (s *Server) handleFedPullEvents(w http.ResponseWriter, r *http.Request, caller string) {
	since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	resp, err := s.svc.BuildFederationStream(r.Context(), caller, r.PathValue("community_id"), since, limit)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFedInbox(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.InboxRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed inbox request")
		return
	}
	if err := s.svc.HandleInbox(r.Context(), caller, req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true})
}

func writeMoved(w http.ResponseWriter, mv *core.MoveInfo) {
	writeJSON(w, http.StatusMovedPermanently, map[string]any{
		"error":    map[string]any{"code": "moved", "message": "community moved to " + mv.Host},
		"moved_to": mv,
	})
}

func (s *Server) serveFederation(w http.ResponseWriter, r *http.Request) {
	s.federationAuth(s.dispatchFederation)(w, r)
}

func (s *Server) dispatchFederation(w http.ResponseWriter, r *http.Request, caller string) {
	path := strings.TrimPrefix(r.URL.Path, "/federation/v1/")
	path = strings.Trim(path, "/")
	seg := strings.Split(path, "/")
	if path == "" {
		writeError(w, http.StatusNotFound, "not_found", "route not found")
		return
	}
	if len(seg) == 1 && seg[0] == "inbox" && r.Method == http.MethodPost {
		s.handleFedInbox(w, r, caller)
		return
	}
	if len(seg) == 2 && seg[0] == "invites" && r.Method == http.MethodGet {
		r.SetPathValue("code", seg[1])
		s.handleFedResolveInvite(w, r, caller)
		return
	}
	if len(seg) == 2 && seg[0] == "voice" && r.Method == http.MethodPost {
		switch seg[1] {
		case "join":
			s.handleFedVoiceJoin(w, r, caller)
			return
		case "leave":
			s.handleFedVoiceLeave(w, r, caller)
			return
		case "signal":
			s.handleFedVoiceSignal(w, r, caller)
			return
		case "events":
			s.handleFedVoiceEvents(w, r, caller)
			return
		}
	}
	if len(seg) == 2 && seg[0] == "e2ee" {
		switch {
		case seg[1] == "envelopes" && r.Method == http.MethodPost:
			s.handleFedSubmitEnvelope(w, r, caller)
			return
		case seg[1] == "deliver" && r.Method == http.MethodPost:
			s.handleFedDeliverEnvelope(w, r, caller)
			return
		}
	}
	if len(seg) == 2 && seg[0] == "users" && r.Method == http.MethodGet {
		r.SetPathValue("localpart", seg[1])
		s.handleFedUserProfile(w, r, caller)
		return
	}
	if len(seg) == 3 && seg[0] == "users" && seg[2] == "avatar" && r.Method == http.MethodGet {
		r.SetPathValue("localpart", seg[1])
		s.handleFedUserAvatar(w, r, caller)
		return
	}
	if len(seg) >= 3 && seg[0] == "users" && seg[2] == "e2ee" {
		r.SetPathValue("localpart", seg[1])
		if len(seg) == 3 && r.Method == http.MethodGet {
			s.handleFedE2EEUser(w, r, caller)
			return
		}
		if len(seg) == 5 && seg[3] == "key-packages" && seg[4] == "claim" && r.Method == http.MethodPost {
			s.handleFedClaimKeyPackages(w, r, caller)
			return
		}
	}
	if len(seg) >= 2 && seg[0] == "communities" {
		if len(seg) == 3 && seg[1] == "by-handle" && r.Method == http.MethodGet {
			localpart := handle.NormalizeLocalpart(seg[2])
			if mv := s.svc.MovedCommunityByLocalpart(r.Context(), localpart); mv != nil {
				writeMoved(w, mv)
				return
			}
			r.SetPathValue("localpart", seg[2])
			s.handleFedByHandle(w, r, caller)
			return
		}
		if seg[1] != "by-handle" {
			r.SetPathValue("community_id", seg[1])
			if mv := s.svc.MovedCommunityByID(r.Context(), seg[1]); mv != nil {
				writeMoved(w, mv)
				return
			}
			if len(seg) == 3 && seg[2] == "checkpoint" && r.Method == http.MethodGet {
				s.handleFedCommunityCheckpoint(w, r, caller)
				return
			}
			if len(seg) == 3 && seg[2] == "checkpoints" && r.Method == http.MethodGet {
				s.handleFedCommunityCheckpoints(w, r, caller)
				return
			}
			if len(seg) == 5 && seg[2] == "assets" && seg[4] == "image" && r.Method == http.MethodGet {
				r.SetPathValue("asset_id", seg[3])
				s.handleFedCommunityAssetImage(w, r, caller)
				return
			}
			if len(seg) == 4 && seg[2] == "migration" {
				switch {
				case seg[3] == "accept" && r.Method == http.MethodPost:
					s.handleFedMigrationAccept(w, r, caller)
					return
				case seg[3] == "import" && r.Method == http.MethodPost:
					s.handleFedMigrationImport(w, r, caller)
					return
				}
			}
			if len(seg) == 2 && r.Method == http.MethodGet {
				s.handleFedCommunity(w, r, caller)
				return
			}
			if len(seg) == 3 {
				switch {
				case seg[2] == "join" && r.Method == http.MethodPost:
					s.handleFedJoin(w, r, caller)
					return
				case seg[2] == "leave" && r.Method == http.MethodPost:
					s.handleFedLeave(w, r, caller)
					return
				case seg[2] == "events" && r.Method == http.MethodPost:
					s.handleFedSubmitEvent(w, r, caller)
					return
				case seg[2] == "events" && r.Method == http.MethodGet:
					s.handleFedPullEvents(w, r, caller)
					return
				case seg[2] == "members" && r.Method == http.MethodGet:
					s.handleFedMembers(w, r, caller)
					return
				case seg[2] == "attachments" && r.Method == http.MethodPost:
					s.handleFedRegisterAttachment(w, r, caller)
					return
				case seg[2] == "invites" && r.Method == http.MethodPost:
					s.handleFedCreateInvite(w, r, caller)
					return
				case seg[2] == "invites" && r.Method == http.MethodGet:
					s.handleFedListInvites(w, r, caller)
					return
				case seg[2] == "reports" && r.Method == http.MethodPost:
					s.handleFedCreateReport(w, r, caller)
					return
				case seg[2] == "reports" && r.Method == http.MethodGet:
					s.handleFedListReports(w, r, caller)
					return
				case seg[2] == "webhooks" && r.Method == http.MethodPost:
					s.handleFedCreateWebhook(w, r, caller)
					return
				case seg[2] == "webhooks" && r.Method == http.MethodGet:
					s.handleFedListWebhooks(w, r, caller)
					return
				case seg[2] == "outgoing-webhooks" && r.Method == http.MethodPost:
					s.handleFedCreateOutgoingWebhook(w, r, caller)
					return
				case seg[2] == "outgoing-webhooks" && r.Method == http.MethodGet:
					s.handleFedListOutgoingWebhooks(w, r, caller)
					return
				}
			}
			if len(seg) == 4 && seg[2] == "outgoing-webhooks" && r.Method == http.MethodDelete {
				r.SetPathValue("webhook_id", seg[3])
				s.handleFedDeleteOutgoingWebhook(w, r, caller)
				return
			}
			if len(seg) == 4 && seg[2] == "webhooks" && r.Method == http.MethodDelete {
				r.SetPathValue("webhook_id", seg[3])
				s.handleFedDeleteWebhook(w, r, caller)
				return
			}
			if len(seg) == 4 && seg[2] == "reports" && r.Method == http.MethodPatch {
				r.SetPathValue("report_id", seg[3])
				s.handleFedUpdateReport(w, r, caller)
				return
			}
			if len(seg) == 4 && seg[2] == "invites" && r.Method == http.MethodDelete {
				r.SetPathValue("invite_id", seg[3])
				s.handleFedRevokeInvite(w, r, caller)
				return
			}
			if len(seg) == 4 && seg[2] == "attachments" && r.Method == http.MethodGet {
				r.SetPathValue("attachment_id", seg[3])
				s.handleFedGetAttachment(w, r, caller)
				return
			}
			if len(seg) == 5 && seg[2] == "attachments" && seg[4] == "content" && r.Method == http.MethodPut {
				r.SetPathValue("attachment_id", seg[3])
				s.handleFedUploadAttachmentContent(w, r, caller)
				return
			}
			if len(seg) == 4 && seg[2] == "join-requests" && r.Method == http.MethodGet {
				r.SetPathValue("request_id", seg[3])
				s.handleFedJoinRequestStatus(w, r, caller)
				return
			}
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "route not found")
}

func (s *Server) handleFedMigrationAccept(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.MigrationAcceptRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed migration acceptance request")
		return
	}
	resp, err := s.svc.AcceptHostMigration(r.Context(), caller, r.PathValue("community_id"), req)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFedMigrationImport(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.MigrationImportRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed migration import request")
		return
	}
	if err := s.svc.ImportHostMigration(r.Context(), caller, r.PathValue("community_id"), req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": true})
}

func (s *Server) handleFedRegisterAttachment(w http.ResponseWriter, r *http.Request, caller string) {
	var req federation.AttachmentRegisterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed attachment registration")
		return
	}
	if err := s.svc.HostRegisterAttachment(r.Context(), caller, r.PathValue("community_id"), req); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"attachment_id": req.AttachmentID})
}

func (s *Server) handleFedUploadAttachmentContent(w http.ResponseWriter, r *http.Request, caller string) {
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
	if err := s.svc.HostUploadAttachmentContent(r.Context(), caller, r.PathValue("community_id"), r.PathValue("attachment_id"), data); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleFedGetAttachment(w http.ResponseWriter, r *http.Request, caller string) {
	att, data, err := s.svc.HostAttachmentContent(r.Context(), caller, r.PathValue("community_id"), r.PathValue("attachment_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, att.ContentType, att.Filename, data)
}

// ---- Client API: community handle resolution ----

func (s *Server) handleResolveCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	raw := r.URL.Query().Get("handle")
	raw = handle.NormalizeLocalpart(raw)
	if len(raw) > 0 && raw[0] == '!' {
		raw = raw[1:]
	}
	localpart, host, ok := handle.Split(raw)
	if !ok || localpart == "" || host == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "handle query parameter must be localpart@server")
		return
	}
	localpart = handle.NormalizeLocalpart(localpart)
	view, joined, err := s.svc.ResolveRemoteCommunity(r.Context(), ai.user, localpart, host)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"community": view, "joined": joined})
}

var _ = json.Marshal
var _ = errors.Is
var _ = core.ErrNotFound

func (s *Server) handleFedUserProfile(w http.ResponseWriter, r *http.Request, caller string) {
	profile, err := s.svc.GetFederationUserProfile(r.Context(), r.PathValue("localpart"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

func (s *Server) handleFedUserAvatar(w http.ResponseWriter, r *http.Request, caller string) {
	lp := handle.NormalizeLocalpart(r.PathValue("localpart"))
	content, err := s.svc.GetLocalUserAvatar(r.Context(), handle.Format(lp, s.cfg.ServerName))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, content.ContentType, "avatar", content.Data)
}
