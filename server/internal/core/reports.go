package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const (
	reportStatusOpen      = "open"
	reportStatusResolved  = "resolved"
	reportStatusDismissed = "dismissed"
	maxReportReasonChars  = 500
	maxReportNoteChars    = 500
)

type ReportMessageView struct {
	EventID          string `json:"event_id"`
	ChannelID        string `json:"channel_id"`
	ChannelName      string `json:"channel_name"`
	Actor            string `json:"actor"`
	ActorDisplayName string `json:"actor_display_name"`
	Content          string `json:"content"`
	Redacted         bool   `json:"redacted"`
	AttachmentCount  int    `json:"attachment_count"`
	CreatedAt        string `json:"created_at"`
}

type ReportView struct {
	ReportID            string             `json:"report_id"`
	CommunityID         string             `json:"community_id"`
	ChannelID           string             `json:"channel_id"`
	MessageEventID      string             `json:"message_event_id"`
	Reporter            string             `json:"reporter"`
	ReporterDisplayName string             `json:"reporter_display_name"`
	Reason              string             `json:"reason"`
	Status              string             `json:"status"`
	CreatedAt           string             `json:"created_at"`
	ResolvedBy          *string            `json:"resolved_by,omitempty"`
	ResolvedAt          *string            `json:"resolved_at,omitempty"`
	ResolutionNote      *string            `json:"resolution_note,omitempty"`
	Message             *ReportMessageView `json:"message,omitempty"`
}

func reportViewFromFederation(in *federation.ReportView) ReportView {
	if in == nil {
		return ReportView{}
	}
	out := ReportView{
		ReportID: in.ReportID, CommunityID: in.CommunityID, ChannelID: in.ChannelID,
		MessageEventID: in.MessageEventID, Reporter: in.Reporter,
		ReporterDisplayName: in.ReporterDisplayName, Reason: in.Reason, Status: in.Status,
		CreatedAt: in.CreatedAt, ResolvedBy: in.ResolvedBy, ResolvedAt: in.ResolvedAt,
		ResolutionNote: in.ResolutionNote,
	}
	if in.Message != nil {
		out.Message = &ReportMessageView{
			EventID: in.Message.EventID, ChannelID: in.Message.ChannelID, ChannelName: in.Message.ChannelName,
			Actor: in.Message.Actor, ActorDisplayName: in.Message.ActorDisplayName, Content: in.Message.Content,
			Redacted: in.Message.Redacted, AttachmentCount: in.Message.AttachmentCount,
			CreatedAt: in.Message.CreatedAt,
		}
	}
	return out
}

func validateReportReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	n := utf8.RuneCountInString(reason)
	if n < 1 || n > maxReportReasonChars {
		return "", fmt.Errorf("%w: reason must be 1-%d characters", ErrInvalid, maxReportReasonChars)
	}
	return reason, nil
}

func validateReportNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > maxReportNoteChars {
		return "", fmt.Errorf("%w: note must be at most %d characters", ErrInvalid, maxReportNoteChars)
	}
	return note, nil
}

func normalizeReportUpdateStatus(status string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case reportStatusOpen:
		return reportStatusOpen, nil
	case reportStatusResolved:
		return reportStatusResolved, nil
	case reportStatusDismissed:
		return reportStatusDismissed, nil
	default:
		return "", fmt.Errorf("%w: status must be open, resolved, or dismissed", ErrInvalid)
	}
}

func normalizeReportListStatus(status string) (string, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		return reportStatusOpen, nil
	}
	switch status {
	case reportStatusOpen, reportStatusResolved, reportStatusDismissed, "all":
		return status, nil
	default:
		return "", fmt.Errorf("%w: status must be open, resolved, dismissed, or all", ErrInvalid)
	}
}

func (s *Service) buildReportView(ctx context.Context, rep *store.Report) ReportView {
	out := ReportView{
		ReportID: rep.ReportID, CommunityID: rep.CommunityID, ChannelID: rep.ChannelID,
		MessageEventID: rep.MessageEventID, Reporter: rep.ReporterHandle, Reason: rep.Reason,
		Status: rep.Status, CreatedAt: rep.CreatedAt, ResolvedBy: rep.ResolvedBy,
		ResolvedAt: rep.ResolvedAt, ResolutionNote: rep.ResolutionNote,
	}
	if m, err := s.st.GetMember(ctx, rep.CommunityID, rep.ReporterHandle); err == nil {
		out.ReporterDisplayName = m.DisplayName
	}
	channelName := ""
	if ch, err := s.st.GetChannel(ctx, rep.ChannelID); err == nil {
		channelName = ch.Name
	}
	if ev, err := s.st.GetEvent(ctx, rep.MessageEventID); err == nil {
		mv := &ReportMessageView{
			EventID: ev.EventID, ChannelID: rep.ChannelID, ChannelName: channelName,
			Actor: ev.Actor, CreatedAt: ev.CreatedAt,
		}
		if m, err := s.st.GetMember(ctx, ev.CommunityID, ev.Actor); err == nil {
			mv.ActorDisplayName = m.DisplayName
		}
		if ev.Type == "message.created" && !event.IsRedacted(ev.Payload) {
			var payload struct {
				Content     string `json:"content"`
				Attachments []struct {
					Filename string `json:"filename"`
				} `json:"attachments"`
			}
			if err := json.Unmarshal(ev.Payload, &payload); err == nil {
				mv.Content = payload.Content
				mv.AttachmentCount = len(payload.Attachments)
			}
			if edited, ok, err := s.st.LatestMessageEdit(ctx, ev.CommunityID, ev.EventID); err == nil && ok {
				mv.Content = edited
			}
		} else {
			mv.Redacted = true
		}
		out.Message = mv
	}
	return out
}

// ReportMessage files a moderation report against a visible message.
func (s *Service) ReportMessage(ctx context.Context, actor *store.User, eventID, reason string) (ReportView, bool, error) {
	if actor == nil {
		return ReportView{}, false, ErrForbidden
	}
	reason, err := validateReportReason(reason)
	if err != nil {
		return ReportView{}, false, err
	}
	ev, err := s.st.GetEvent(ctx, strings.TrimSpace(eventID))
	if err != nil {
		return ReportView{}, false, mapStoreErr(err)
	}
	if ev.Type != "message.created" || ev.ChannelID == nil {
		return ReportView{}, false, ErrNotFound
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *ev.ChannelID)
	if err != nil {
		return ReportView{}, false, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return ReportView{}, false, ErrForbidden
	}
	if event.IsRedacted(ev.Payload) {
		return ReportView{}, false, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		resp, ferr := s.fed.CreateReport(ctx, s.communityHost(c), c.CommunityID, federation.ReportCreateRequest{
			Actor: actorHandle, MessageEventID: ev.EventID, ChannelID: ch.ChannelID, Reason: reason,
		})
		if ferr != nil {
			return ReportView{}, false, mapFederationError(ferr)
		}
		return reportViewFromFederation(&resp.Report), resp.Created, nil
	}
	return s.createReportHosted(ctx, c, m, roles, actorHandle, ev.EventID, ch.ChannelID, reason)
}

func (s *Service) createReportHosted(ctx context.Context, c *store.Community, m *store.Member, roles []*store.Role, actorHandle, eventID, expectedChannelID, reason string) (ReportView, bool, error) {
	if err := s.requireHostCommunity(c); err != nil {
		return ReportView{}, false, err
	}
	reason, err := validateReportReason(reason)
	if err != nil {
		return ReportView{}, false, err
	}
	ev, err := s.st.GetEvent(ctx, strings.TrimSpace(eventID))
	if err != nil {
		return ReportView{}, false, mapStoreErr(err)
	}
	if ev.Type != "message.created" || ev.ChannelID == nil || ev.CommunityID != c.CommunityID {
		return ReportView{}, false, ErrNotFound
	}
	if expectedChannelID != "" && expectedChannelID != *ev.ChannelID {
		return ReportView{}, false, fmt.Errorf("%w: channel mismatch", ErrInvalid)
	}
	ch, err := s.st.GetChannel(ctx, *ev.ChannelID)
	if err != nil {
		return ReportView{}, false, mapStoreErr(err)
	}
	if ch.CommunityID != c.CommunityID {
		return ReportView{}, false, ErrNotFound
	}
	if !canViewChannel(c, m, ch, roles) {
		return ReportView{}, false, ErrForbidden
	}
	if event.IsRedacted(ev.Payload) {
		return ReportView{}, false, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	rep := &store.Report{
		ReportID: ulid.New("rpt"), CommunityID: c.CommunityID, ChannelID: ch.ChannelID,
		MessageEventID: ev.EventID, ReporterHandle: actorHandle, Reason: reason,
		Status: reportStatusOpen, CreatedAt: nowStamp(),
	}
	stored, created, err := s.st.CreateReport(ctx, rep)
	if err != nil {
		return ReportView{}, false, mapStoreErr(err)
	}
	return s.buildReportView(ctx, stored), created, nil
}

// ListReports lists moderation reports for a community.
func (s *Service) ListReports(ctx context.Context, actor *store.User, communityID, status string) ([]ReportView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	normStatus, err := normalizeReportListStatus(status)
	if err != nil {
		return nil, err
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		resp, ferr := s.fed.ListReports(ctx, s.communityHost(c), communityID, actorHandle, normStatus)
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		out := make([]ReportView, 0, len(resp.Reports))
		for i := range resp.Reports {
			out = append(out, reportViewFromFederation(&resp.Reports[i]))
		}
		return out, nil
	}
	return s.listHostReportsForHandle(ctx, actorHandle, communityID, normStatus)
}

func (s *Service) listHostReportsForHandle(ctx context.Context, actorHandle, communityID, normStatus string) ([]ReportView, error) {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return nil, err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_messages") {
		return nil, fmt.Errorf("%w: missing permission manage_messages", ErrForbidden)
	}
	reps, err := s.st.ListReports(ctx, communityID, normStatus, 100)
	if err != nil {
		return nil, err
	}
	out := make([]ReportView, 0, len(reps))
	for _, rep := range reps {
		ch, err := s.st.GetChannel(ctx, rep.ChannelID)
		if err != nil || ch.CommunityID != communityID || !canViewChannel(c, m, ch, roles) {
			continue
		}
		out = append(out, s.buildReportView(ctx, rep))
	}
	return out, nil
}

// UpdateReport resolves, dismisses, or reopens a report.
func (s *Service) UpdateReport(ctx context.Context, actor *store.User, communityID, reportID, status, note string) (ReportView, error) {
	if actor == nil {
		return ReportView{}, ErrForbidden
	}
	normStatus, err := normalizeReportUpdateStatus(status)
	if err != nil {
		return ReportView{}, err
	}
	note, err = validateReportNote(note)
	if err != nil {
		return ReportView{}, err
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return ReportView{}, mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		var notePtr *string
		if note != "" {
			notePtr = &note
		}
		rep, ferr := s.fed.UpdateReport(ctx, s.communityHost(c), communityID, reportID, federation.ReportUpdateRequest{
			Actor: actorHandle, Status: normStatus, Note: notePtr,
		})
		if ferr != nil {
			return ReportView{}, mapFederationError(ferr)
		}
		return reportViewFromFederation(rep), nil
	}
	return s.updateHostReportForHandle(ctx, actorHandle, communityID, reportID, normStatus, note)
}

func (s *Service) updateHostReportForHandle(ctx context.Context, actorHandle, communityID, reportID, normStatus, note string) (ReportView, error) {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return ReportView{}, err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return ReportView{}, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_messages") {
		return ReportView{}, fmt.Errorf("%w: missing permission manage_messages", ErrForbidden)
	}
	if _, err := s.st.GetReport(ctx, communityID, reportID); err != nil {
		return ReportView{}, mapStoreErr(err)
	}
	var resolvedBy, resolvedAt, notePtr *string
	if normStatus != reportStatusOpen {
		by := actorHandle
		at := nowStamp()
		resolvedBy, resolvedAt = &by, &at
		if note != "" {
			n := note
			notePtr = &n
		}
	}
	rep, err := s.st.UpdateReport(ctx, communityID, reportID, normStatus, resolvedBy, resolvedAt, notePtr)
	if err != nil {
		return ReportView{}, mapStoreErr(err)
	}
	return s.buildReportView(ctx, rep), nil
}

// HostCreateReport handles POST /federation/v1/communities/{id}/reports.
func (s *Service) HostCreateReport(ctx context.Context, caller, communityID string, req federation.ReportCreateRequest) (ReportView, bool, error) {
	if serverDomain(req.Actor) != caller {
		return ReportView{}, false, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, req.Actor)
	if err != nil {
		return ReportView{}, false, err
	}
	return s.createReportHosted(ctx, c, m, roles, req.Actor, req.MessageEventID, req.ChannelID, req.Reason)
}

// HostListReports handles GET /federation/v1/communities/{id}/reports.
func (s *Service) HostListReports(ctx context.Context, caller, communityID, actorHandle, status string) ([]ReportView, error) {
	if serverDomain(actorHandle) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	normStatus, err := normalizeReportListStatus(status)
	if err != nil {
		return nil, err
	}
	return s.listHostReportsForHandle(ctx, actorHandle, communityID, normStatus)
}

// HostUpdateReport handles PATCH /federation/v1/communities/{id}/reports/{report_id}.
func (s *Service) HostUpdateReport(ctx context.Context, caller, communityID, reportID string, req federation.ReportUpdateRequest) (ReportView, error) {
	if serverDomain(req.Actor) != caller {
		return ReportView{}, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	normStatus, err := normalizeReportUpdateStatus(req.Status)
	if err != nil {
		return ReportView{}, err
	}
	note := ""
	if req.Note != nil {
		note = *req.Note
	}
	note, err = validateReportNote(note)
	if err != nil {
		return ReportView{}, err
	}
	return s.updateHostReportForHandle(ctx, req.Actor, communityID, reportID, normStatus, note)
}
