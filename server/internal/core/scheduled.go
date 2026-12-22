package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
	"strings"
	"time"
)

const (
	maxScheduledPerUser  = 100
	maxScheduledAhead    = 365 * 24 * time.Hour
	maxScheduledAttempts = 10
)

// ScheduledMessageRequest is the stored payload for a pending scheduled message.
type ScheduledMessageRequest struct {
	Content         string               `json:"content"`
	ReplyTo         *string              `json:"reply_to,omitempty"`
	Attachments     []AttachmentRefInput `json:"attachments,omitempty"`
	Mentions        []string             `json:"mentions,omitempty"`
	MentionRoles    []string             `json:"mention_roles,omitempty"`
	MentionEveryone bool                 `json:"mention_everyone,omitempty"`
	ForwardedFrom   *ForwardedFrom       `json:"forwarded_from,omitempty"`
}

type ScheduleMessageInput struct {
	Content         string               `json:"content"`
	ReplyTo         *string              `json:"reply_to"`
	Attachments     []AttachmentRefInput `json:"attachments"`
	Mentions        []string             `json:"mentions"`
	MentionRoles    []string             `json:"mention_roles"`
	MentionEveryone bool                 `json:"mention_everyone"`
	ForwardedFrom   *ForwardedFrom       `json:"forwarded_from,omitempty"`
	ScheduledFor    string               `json:"scheduled_for"`
}

type ScheduledMessageView struct {
	ScheduleID      string               `json:"schedule_id"`
	ChannelID       string               `json:"channel_id"`
	ChannelName     string               `json:"channel_name,omitempty"`
	CommunityID     string               `json:"community_id"`
	ScheduledFor    string               `json:"scheduled_for"`
	CreatedAt       string               `json:"created_at"`
	Content         string               `json:"content"`
	ReplyTo         *string              `json:"reply_to,omitempty"`
	Attachments     []AttachmentRefInput `json:"attachments,omitempty"`
	MentionCount    int                  `json:"mention_count"`
	MentionRoles    []string             `json:"mention_roles,omitempty"`
	MentionEveryone bool                 `json:"mention_everyone,omitempty"`
}

func scheduledStamp(t time.Time) string { return t.UTC().Format(timeLayout) }

func scheduledView(m *store.ScheduledMessage, channelName string) ScheduledMessageView {
	var req ScheduledMessageRequest
	_ = json.Unmarshal([]byte(m.RequestJSON), &req)
	mentionCount := len(req.Mentions)
	if req.MentionEveryone {
		mentionCount++
	}
	return ScheduledMessageView{
		ScheduleID: m.ScheduleID, ChannelID: m.ChannelID, ChannelName: channelName,
		CommunityID: m.CommunityID, ScheduledFor: m.ScheduledFor, CreatedAt: m.CreatedAt,
		Content: req.Content, ReplyTo: req.ReplyTo, Attachments: req.Attachments,
		MentionCount: mentionCount, MentionRoles: req.MentionRoles, MentionEveryone: req.MentionEveryone,
	}
}

func (s *Service) validateScheduledRequest(ctx context.Context, actorHandle string, channelID string, in ScheduleMessageInput) (*ScheduledMessageRequest, error) {
	if len(in.Attachments) > maxAttachmentsPerMessage {
		return nil, fmt.Errorf("%w: too many attachments", ErrInvalid)
	}
	if err := validateMessageContent(in.Content, len(in.Attachments) > 0); err != nil {
		return nil, err
	}
	forwardedFrom, err := normalizeForwardedFrom(in.ForwardedFrom)
	if err != nil {
		return nil, err
	}
	attachments := make([]AttachmentRefInput, 0, len(in.Attachments))
	seenAtt := map[string]bool{}
	for _, ref := range in.Attachments {
		if err := validateAttachmentMetadata(ref.Filename, ref.ContentType, ref.SizeBytes, ref.SHA256); err != nil {
			return nil, err
		}
		if !attachmentIDRe.MatchString(ref.AttachmentID) || seenAtt[ref.AttachmentID] {
			return nil, fmt.Errorf("%w: invalid attachment_id", ErrInvalid)
		}
		seenAtt[ref.AttachmentID] = true
		a, err := s.st.GetAttachment(ctx, ref.AttachmentID)
		if err != nil {
			return nil, fmt.Errorf("%w: attachment not found", ErrInvalid)
		}
		if a.Status != "uploaded" || a.UploaderHandle != actorHandle || a.Filename != strings.TrimSpace(ref.Filename) ||
			a.ContentType != ref.ContentType || a.SizeBytes != ref.SizeBytes || a.SHA256 != ref.SHA256 {
			return nil, fmt.Errorf("%w: attachment metadata mismatch or not uploaded", ErrInvalid)
		}
		if a.MessageEventID != nil {
			return nil, fmt.Errorf("%w: attachment already used", ErrInvalid)
		}
		attachments = append(attachments, AttachmentRefInput{
			AttachmentID: a.AttachmentID, Filename: a.Filename, ContentType: a.ContentType,
			SizeBytes: a.SizeBytes, SHA256: a.SHA256,
		})
	}
	if in.ReplyTo != nil {
		if *in.ReplyTo == "" {
			return nil, fmt.Errorf("%w: invalid reply_to", ErrInvalid)
		}
		target, err := s.st.GetEvent(ctx, *in.ReplyTo)
		if err != nil {
			return nil, fmt.Errorf("%w: reply target not found", ErrInvalid)
		}
		if target.Type != "message.created" || target.ChannelID == nil || *target.ChannelID != channelID {
			return nil, fmt.Errorf("%w: reply target must be a message in the same channel", ErrInvalid)
		}
	}
	if len(in.Mentions) > 25 || len(in.MentionRoles) > 25 {
		return nil, fmt.Errorf("%w: too many mentions", ErrInvalid)
	}
	mentions := make([]string, 0, len(in.Mentions))
	for _, h := range in.Mentions {
		lp, srv, ok := handle.Split(strings.TrimSpace(h))
		if !ok || lp == "" || srv == "" {
			return nil, fmt.Errorf("%w: invalid mention handle", ErrInvalid)
		}
		mentions = append(mentions, handle.NormalizeLocalpart(lp)+"@"+srv)
	}
	return &ScheduledMessageRequest{
		Content: in.Content, ReplyTo: in.ReplyTo, Attachments: attachments,
		Mentions: mentions, MentionRoles: nonNilStrings(in.MentionRoles),
		MentionEveryone: in.MentionEveryone, ForwardedFrom: forwardedFrom,
	}, nil
}

// ScheduleMessage stores a message to be sent by the background worker at the
// requested time. Permissions, slow mode, mentions, and attachments are
// validated again when the message is actually sent.
func (s *Service) ScheduleMessage(ctx context.Context, actor *store.User, channelID string, in ScheduleMessageInput) (*ScheduledMessageView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, channelID)
	if err != nil {
		return nil, err
	}
	if !s.isRemoteCommunity(c) {
		if !canViewChannel(c, m, ch, roles) {
			return nil, ErrForbidden
		}
		if !hasPerm(channelPermissions(c, m, ch, roles), "send_messages") {
			return nil, fmt.Errorf("%w: missing permission send_messages", ErrForbidden)
		}
		if isTimedOut(m) {
			return nil, ErrTimedOut
		}
	}
	when, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(in.ScheduledFor))
	if err != nil {
		return nil, fmt.Errorf("%w: scheduled_for must be an RFC 3339 timestamp", ErrInvalid)
	}
	now := time.Now().UTC()
	if !when.After(now.Add(1 * time.Second)) {
		return nil, fmt.Errorf("%w: scheduled_for must be in the future", ErrInvalid)
	}
	if when.After(now.Add(maxScheduledAhead)) {
		return nil, fmt.Errorf("%w: scheduled_for is too far in the future", ErrInvalid)
	}
	count, err := s.st.CountScheduledMessagesForUser(ctx, actor.UserID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if count >= maxScheduledPerUser {
		return nil, fmt.Errorf("%w: too many scheduled messages", ErrConflict)
	}
	actorHandle := s.userHandle(actor)
	req, err := s.validateScheduledRequest(ctx, actorHandle, channelID, in)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	rec := &store.ScheduledMessage{
		ScheduleID: ulid.New("sch"), UserID: actor.UserID, ActorHandle: actorHandle,
		ChannelID: ch.ChannelID, CommunityID: c.CommunityID, RequestJSON: string(raw),
		ScheduledFor: scheduledStamp(when.UTC()), CreatedAt: nowStamp(),
	}
	if err := s.st.CreateScheduledMessage(ctx, rec); err != nil {
		return nil, mapStoreErr(err)
	}
	view := scheduledView(rec, ch.Name)
	return &view, nil
}

// ListScheduledMessages returns the caller's pending scheduled messages.
func (s *Service) ListScheduledMessages(ctx context.Context, actor *store.User, channelID string) ([]ScheduledMessageView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	items, err := s.st.ListScheduledMessagesForUser(ctx, actor.UserID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	out := make([]ScheduledMessageView, 0, len(items))
	for _, item := range items {
		if channelID != "" && item.ChannelID != channelID {
			continue
		}
		channelName := ""
		if ch, err := s.st.GetChannel(ctx, item.ChannelID); err == nil {
			channelName = ch.Name
		}
		out = append(out, scheduledView(item, channelName))
	}
	return out, nil
}

// CancelScheduledMessage removes a pending scheduled message owned by the caller.
func (s *Service) CancelScheduledMessage(ctx context.Context, actor *store.User, scheduleID string) error {
	if actor == nil {
		return ErrForbidden
	}
	return mapStoreErr(s.st.DeleteScheduledMessageForUser(ctx, scheduleID, actor.UserID))
}

// ProcessScheduledMessagesOnce sends all due scheduled messages. It is called
// by the background worker and is also safe to invoke from tests.
func (s *Service) ProcessScheduledMessagesOnce(ctx context.Context) error {
	now := time.Now().UTC()
	due, err := s.st.ListDueScheduledMessages(ctx, scheduledStamp(now), 25)
	if err != nil {
		return err
	}
	for _, item := range due {
		var req ScheduledMessageRequest
		if err := json.Unmarshal([]byte(item.RequestJSON), &req); err != nil {
			_ = s.st.DeleteScheduledMessage(ctx, item.ScheduleID)
			continue
		}
		actor, err := s.st.GetUserByID(ctx, item.UserID)
		if err != nil || actor.DeletedAt != nil {
			_ = s.st.DeleteScheduledMessage(ctx, item.ScheduleID)
			continue
		}
		in := SendMessageInput{
			Content: req.Content, ReplyTo: req.ReplyTo, Attachments: req.Attachments,
			Mentions: req.Mentions, MentionRoles: req.MentionRoles,
			MentionEveryone: req.MentionEveryone, ForwardedFrom: req.ForwardedFrom,
		}
		_, sendErr := s.SendMessage(ctx, actor, item.ChannelID, in)
		if sendErr == nil {
			_ = s.st.DeleteScheduledMessage(ctx, item.ScheduleID)
			continue
		}
		transient := errors.Is(sendErr, ErrRateLimited) || errors.Is(sendErr, ErrHostUnavailable) || errors.Is(sendErr, ErrOriginSeqConflict)
		attempts := item.Attempts + 1
		if transient && attempts < maxScheduledAttempts {
			delay := 10 * time.Second
			if errors.Is(sendErr, ErrHostUnavailable) {
				delay = 30 * time.Second
			}
			_ = s.st.RescheduleScheduledMessage(ctx, item.ScheduleID, attempts,
				scheduledStamp(time.Now().UTC().Add(delay)), sendErr.Error(), scheduledStamp(time.Now().UTC()))
			continue
		}
		// Permanent failure or exhausted retries: drop the pending row.
		_ = s.st.DeleteScheduledMessage(ctx, item.ScheduleID)
	}
	return nil
}
