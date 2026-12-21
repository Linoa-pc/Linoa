package api

import (
	"net/http"
	"strconv"

	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/event"
)

func parseOptionalUint(q map[string][]string, name string) (*uint64, error) {
	vals, ok := q[name]
	if !ok || len(vals) == 0 || vals[0] == "" {
		return nil, nil
	}
	v, err := strconv.ParseUint(vals[0], 10, 64)
	if err != nil {
		return nil, core.ErrInvalid
	}
	return &v, nil
}

func parseLimit(q map[string][]string, def int) int {
	vals, ok := q["limit"]
	if !ok || len(vals) == 0 || vals[0] == "" {
		return def
	}
	v, err := strconv.Atoi(vals[0])
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// ---- Communities ----

func (s *Server) handleCreateCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.CreateCommunityInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	view, ev, err := s.svc.CreateCommunity(r.Context(), ai.user, in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"community": view, "event": ev})
}

func (s *Server) handleListCommunities(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	list, err := s.svc.ListUserCommunities(r.Context(), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"communities": list})
}

func (s *Server) handleGetCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	view, membership, err := s.svc.GetCommunityView(r.Context(), r.PathValue("community_id"), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"community": view, "membership": membership})
}

func (s *Server) handleJoinCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		InviteCode string `json:"invite_code"`
		Message    string `json:"message"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	outcome, err := s.svc.JoinCommunity(r.Context(), ai.user, r.PathValue("community_id"), req.InviteCode, req.Message)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if outcome.Status == "pending" {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending", "request_id": outcome.RequestID})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "joined", "community": outcome.Community})
}

func (s *Server) handleLeaveCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	if err := s.svc.LeaveCommunity(r.Context(), ai.user, r.PathValue("community_id")); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleCommunityEvents(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	since, err := parseOptionalUint(r.URL.Query(), "since")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid since")
		return
	}
	var sinceVal uint64
	if since != nil {
		sinceVal = *since
	}
	limit := parseLimit(r.URL.Query(), 100)
	items, latest, floor, hasMore, err := s.svc.ListCommunityEvents(r.Context(), ai.user, r.PathValue("community_id"), sinceVal, limit)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if items == nil {
		items = []any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": items, "latest_seq": latest, "history_floor_seq": floor, "has_more": hasMore,
	})
}

// ---- Members ----

func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	members, err := s.svc.ListMembersView(r.Context(), r.PathValue("community_id"), ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if members == nil {
		members = []core.MemberView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "next_cursor": nil})
}

func (s *Server) handleUpdateMemberRoles(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Roles []string `json:"roles"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	if req.Roles == nil {
		req.Roles = []string{}
	}
	ev, err := s.svc.UpdateMemberRoles(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("handle"), req.Roles)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "member.roles_updated", r.PathValue("community_id")+":"+r.PathValue("handle"), "")
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleKickMember(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var reason *string
	if v := r.URL.Query().Get("reason"); v != "" {
		reason = &v
	}
	ev, err := s.svc.KickMember(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("handle"), reason)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "member.kicked", r.PathValue("community_id")+":"+r.PathValue("handle"), "")
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleListBans(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	bans, err := s.svc.ListBans(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bans": bans})
}

func (s *Server) handleBanMember(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		User   string  `json:"user"`
		Reason *string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil || req.User == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "user is required")
		return
	}
	ev, err := s.svc.BanMember(r.Context(), ai.user, r.PathValue("community_id"), req.User, req.Reason)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "member.banned", r.PathValue("community_id")+":"+req.User, "")
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleUnbanMember(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.UnbanMember(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("handle"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "member.unbanned", r.PathValue("community_id")+":"+r.PathValue("handle"), "")
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleTimeoutMember(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Until  *string `json:"until"`
		Reason *string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.TimeoutMember(r.Context(), ai.user, r.PathValue("community_id"), r.PathValue("handle"), req.Until, req.Reason)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "member.timed_out", r.PathValue("community_id")+":"+r.PathValue("handle"), "")
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

// ---- Roles ----

func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	roles, err := s.svc.ListRolesView(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if roles == nil {
		roles = []core.RoleView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": roles})
}

func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.RoleInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	role, ev, err := s.svc.CreateRole(r.Context(), ai.user, r.PathValue("community_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "role.created", role.RoleID, role.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"role": role, "event": ev})
}

func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.RoleInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	role, ev, err := s.svc.UpdateRole(r.Context(), ai.user, r.PathValue("role_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "role.updated", role.RoleID, role.Name)
	writeJSON(w, http.StatusOK, map[string]any{"role": role, "event": ev})
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.DeleteRole(r.Context(), ai.user, r.PathValue("role_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

// ---- Channels ----

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.CreateChannelInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ch, ev, err := s.svc.CreateChannel(r.Context(), ai.user, r.PathValue("community_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "channel.created", ch.ChannelID, ch.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"channel": ch, "event": ev})
}

func (s *Server) handleUpdateChannel(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.UpdateChannelInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ch, ev, err := s.svc.UpdateChannel(r.Context(), ai.user, r.PathValue("channel_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "channel.updated", ch.ChannelID, ch.Name)
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch, "event": ev})
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.DeleteChannel(r.Context(), ai.user, r.PathValue("channel_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

// ---- Messages ----

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	q := r.URL.Query()
	before, err := parseOptionalUint(q, "before_seq")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid before_seq")
		return
	}
	after, err := parseOptionalUint(q, "after_seq")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid after_seq")
		return
	}
	limit := parseLimit(q, 50)
	events, hasMore, latestSeq, err := s.svc.ListChannelMessages(r.Context(), ai.user, r.PathValue("channel_id"), before, after, limit)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if events == nil {
		events = []*event.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "has_more": hasMore, "latest_seq": latestSeq})
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.SendMessageInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.SendMessage(r.Context(), ai.user, r.PathValue("channel_id"), in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"event": ev})
}

func (s *Server) handleEditMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		Content        string                `json:"content"`
		ActorSignature *event.ActorSignature `json:"actor_signature"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.EditMessage(r.Context(), ai.user, r.PathValue("event_id"), req.Content, req.ActorSignature)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleDeleteMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		ActorSignature *event.ActorSignature `json:"actor_signature"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.DeleteMessage(r.Context(), ai.user, r.PathValue("event_id"), req.ActorSignature)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleAddReaction(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		ActorSignature *event.ActorSignature `json:"actor_signature"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.AddReaction(r.Context(), ai.user, r.PathValue("event_id"), r.PathValue("emoji"), req.ActorSignature)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	var out any
	if ev != nil {
		out = ev
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": out})
}

func (s *Server) handleRemoveReaction(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		ActorSignature *event.ActorSignature `json:"actor_signature"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	ev, err := s.svc.RemoveReaction(r.Context(), ai.user, r.PathValue("event_id"), r.PathValue("emoji"), req.ActorSignature)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	var out any
	if ev != nil {
		out = ev
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": out})
}

// ---- Read state ----

func (s *Server) handleSetReadState(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		LastReadSeq *uint64 `json:"last_read_seq"`
	}
	if err := decodeJSON(r, &req); err != nil || req.LastReadSeq == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "last_read_seq is required")
		return
	}
	if err := s.svc.SetReadState(r.Context(), ai.user, r.PathValue("channel_id"), *req.LastReadSeq); err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeNoContent(w)
}

func (s *Server) handleListReadStates(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	communityID := r.URL.Query().Get("community_id")
	if communityID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "community_id is required")
		return
	}
	states, err := s.svc.ListReadStates(r.Context(), ai.user, communityID)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(states))
	for _, rs := range states {
		out = append(out, map[string]any{
			"channel_id": rs.ChannelID, "last_read_seq": rs.LastReadSeq, "updated_at": rs.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"read_states": out})
}

// ---- Discovery ----

func (s *Server) handleDiscover(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetServerSettings(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if !settings.DirectoryEnabled {
		writeError(w, http.StatusNotFound, "not_found", "directory is disabled on this server")
		return
	}
	q := r.URL.Query().Get("q")
	limit := parseLimit(r.URL.Query(), 50)
	if limit > 100 {
		limit = 100
	}
	list, err := s.svc.DiscoverCommunities(r.Context(), q, limit)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if list == nil {
		list = []core.CommunitySummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"communities": list, "next_cursor": nil})
}

func (s *Server) handleUpdateCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var in core.UpdateCommunityInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "malformed JSON body")
		return
	}
	communityID := r.PathValue("community_id")
	ev, err := s.svc.UpdateCommunity(r.Context(), ai.user, communityID, in)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	view, membership, err := s.svc.GetCommunityView(r.Context(), communityID, ai.user)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "community.updated", communityID, "")
	writeJSON(w, http.StatusOK, map[string]any{"community": view, "membership": membership, "event": ev})
}

func (s *Server) handleGetCommunityIcon(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	content, err := s.svc.GetCommunityIcon(r.Context(), r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.writeMediaBytes(w, content.ContentType, "icon", content.Data)
}

func (s *Server) handleTransferOwnership(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	var req struct {
		NewOwner string `json:"new_owner"`
	}
	if err := decodeJSON(r, &req); err != nil || req.NewOwner == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "new_owner is required")
		return
	}
	ev, err := s.svc.TransferOwnership(r.Context(), ai.user, r.PathValue("community_id"), req.NewOwner)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	s.audit(r.Context(), ai, "community.ownership_transferred", r.PathValue("community_id"), req.NewOwner)
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleDeleteCommunity(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.DeleteCommunity(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handlePinMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.PinMessage(r.Context(), ai.user, r.PathValue("event_id"), true)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleUnpinMessage(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	ev, err := s.svc.PinMessage(r.Context(), ai.user, r.PathValue("event_id"), false)
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (s *Server) handleListPins(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	pins, err := s.svc.ListPinnedMessages(r.Context(), ai.user, r.PathValue("community_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if pins == nil {
		pins = []core.PinnedMessageView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pins": pins})
}

func (s *Server) handleGetThread(w http.ResponseWriter, r *http.Request, ai *authInfo) {
	thread, err := s.svc.GetThread(r.Context(), ai.user, r.PathValue("event_id"))
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	if thread.Events == nil {
		thread.Events = []*event.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"root_event_id": thread.RootEventID,
		"reply_count":   thread.ReplyCount,
		"events":        thread.Events,
	})
}
