package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
)

type SendMessageInput struct {
	Content         string                `json:"content"`
	ReplyTo         *string               `json:"reply_to"`
	Attachments     []AttachmentRefInput  `json:"attachments"`
	Mentions        []string              `json:"mentions"`
	MentionRoles    []string              `json:"mention_roles"`
	MentionEveryone bool                  `json:"mention_everyone"`
	ForwardedFrom   *ForwardedFrom        `json:"forwarded_from,omitempty"`
	ActorSignature  *event.ActorSignature `json:"actor_signature,omitempty"`
}

// ForwardedFrom is display attribution attached to a forwarded message. It is
// client-supplied metadata describing the original message; the server only
// validates shape and bounds.
type ForwardedFrom struct {
	EventID       string `json:"event_id"`
	Author        string `json:"author"`
	DisplayName   string `json:"display_name"`
	ChannelName   string `json:"channel_name,omitempty"`
	CommunityName string `json:"community_name,omitempty"`
	CreatedAt     string `json:"created_at"`
}

func normalizeForwardedFrom(in *ForwardedFrom) (*ForwardedFrom, error) {
	if in == nil {
		return nil, nil
	}
	out := &ForwardedFrom{
		EventID:       strings.TrimSpace(in.EventID),
		Author:        strings.TrimSpace(in.Author),
		DisplayName:   strings.TrimSpace(in.DisplayName),
		ChannelName:   strings.TrimSpace(in.ChannelName),
		CommunityName: strings.TrimSpace(in.CommunityName),
		CreatedAt:     strings.TrimSpace(in.CreatedAt),
	}
	if out.EventID == "" || len(out.EventID) > 128 {
		return nil, fmt.Errorf("%w: invalid forwarded_from.event_id", ErrInvalid)
	}
	lp, srv, ok := handle.Split(out.Author)
	if !ok || lp == "" || srv == "" {
		return nil, fmt.Errorf("%w: invalid forwarded_from.author", ErrInvalid)
	}
	out.Author = handle.NormalizeLocalpart(lp) + "@" + srv
	if out.DisplayName == "" || utf8.RuneCountInString(out.DisplayName) > 64 {
		return nil, fmt.Errorf("%w: invalid forwarded_from.display_name", ErrInvalid)
	}
	if utf8.RuneCountInString(out.ChannelName) > 100 || utf8.RuneCountInString(out.CommunityName) > 100 {
		return nil, fmt.Errorf("%w: forwarded_from names are too long", ErrInvalid)
	}
	if _, err := time.Parse(time.RFC3339Nano, out.CreatedAt); err != nil {
		return nil, fmt.Errorf("%w: invalid forwarded_from.created_at", ErrInvalid)
	}
	return out, nil
}

func isTimedOut(m *store.Member) bool {
	if m == nil || m.TimedOutUntil == nil {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, *m.TimedOutUntil)
	if err != nil {
		return false
	}
	return time.Now().Before(t)
}

func validateMessageContent(content string, hasAttachments bool) error {
	if utf8.RuneCountInString(content) > maxMessageChars {
		return fmt.Errorf("%w: content exceeds %d characters", ErrInvalid, maxMessageChars)
	}
	if !hasAttachments && strings.TrimSpace(content) == "" {
		return fmt.Errorf("%w: content is required", ErrInvalid)
	}
	return nil
}

func canBypassSlowmode(c *store.Community, m *store.Member, roles []*store.Role) bool {
	return isOwner(c, m) || hasPerm(communityPermissions(c, m, roles), "manage_messages")
}

func (s *Service) checkSlowmode(ctx context.Context, ch *store.Channel, actorHandle string, bypass bool) error {
	if ch.SlowmodeSeconds <= 0 || bypass {
		return nil
	}
	last, ok, err := s.st.LatestChannelMessageAt(ctx, ch.ChannelID, actorHandle)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, last)
	if err != nil {
		return nil
	}
	wait := time.Duration(ch.SlowmodeSeconds)*time.Second - time.Since(t)
	if wait <= 0 {
		return nil
	}
	secs := int(wait / time.Second)
	if wait%time.Second != 0 {
		secs++
	}
	if secs < 1 {
		secs = 1
	}
	return fmt.Errorf("%w: slowmode active; retry in %ds", ErrRateLimited, secs)
}

func (s *Service) SendMessage(ctx context.Context, actor *store.User, channelID string, in SendMessageInput) (*event.Event, error) {
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, channelID)
	if err != nil {
		return nil, err
	}
	if err := s.checkSlowmode(ctx, ch, s.userHandle(actor), canBypassSlowmode(c, m, roles)); err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.sendRemoteMessage(ctx, actor, c, ch, in)
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	cperms := channelPermissions(c, m, ch, roles)
	if !hasPerm(cperms, "send_messages") {
		return nil, fmt.Errorf("%w: missing permission send_messages", ErrForbidden)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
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
	actorHandle := s.userHandle(actor)
	attachments := make([]AttachmentView, 0, len(in.Attachments))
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
		attachments = append(attachments, AttachmentView{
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
	mentions := make([]string, 0, len(in.Mentions))
	if len(in.Mentions) > 25 {
		return nil, fmt.Errorf("%w: too many mentions", ErrInvalid)
	}
	for _, h := range in.Mentions {
		lp, srv, ok := handle.Split(strings.TrimSpace(h))
		if !ok || lp == "" || srv == "" {
			return nil, fmt.Errorf("%w: invalid mention handle", ErrInvalid)
		}
		mentions = append(mentions, handle.NormalizeLocalpart(lp)+"@"+srv)
	}
	mentionRoles := make([]string, 0, len(in.MentionRoles))
	if len(in.MentionRoles) > 25 {
		return nil, fmt.Errorf("%w: too many role mentions", ErrInvalid)
	}
	if len(in.MentionRoles) > 0 {
		roleByID := map[string]*store.Role{}
		for _, r := range roles {
			roleByID[r.RoleID] = r
		}
		communityPerms := communityPermissions(c, m, roles)
		seen := map[string]bool{}
		for _, rid := range in.MentionRoles {
			r, ok := roleByID[rid]
			if !ok || r.IsEveryone {
				return nil, fmt.Errorf("%w: invalid role mention", ErrInvalid)
			}
			if !r.Mentionable && !hasPerm(communityPerms, "manage_roles") {
				return nil, fmt.Errorf("%w: role is not mentionable", ErrInvalid)
			}
			if !seen[rid] {
				seen[rid] = true
				mentionRoles = append(mentionRoles, rid)
			}
		}
	}
	if in.MentionEveryone {
		communityPerms := communityPermissions(c, m, roles)
		if !hasPerm(communityPerms, "mention_everyone") {
			return nil, fmt.Errorf("%w: missing permission mention_everyone", ErrForbidden)
		}
	}
	payload := struct {
		Content         string           `json:"content"`
		ReplyTo         *string          `json:"reply_to"`
		Attachments     []AttachmentView `json:"attachments"`
		Mentions        []string         `json:"mentions"`
		MentionRoles    []string         `json:"mention_roles"`
		MentionEveryone bool             `json:"mention_everyone"`
		ForwardedFrom   *ForwardedFrom   `json:"forwarded_from,omitempty"`
	}{
		Content: in.Content, ReplyTo: in.ReplyTo, Attachments: attachments,
		Mentions: mentions, MentionRoles: mentionRoles, MentionEveryone: in.MentionEveryone,
		ForwardedFrom: forwardedFrom,
	}
	if err := s.verifyActorSignatureForPayload(ctx, "message.created", actorHandle, &channelID, payload, in.ActorSignature); err != nil {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventWithActorTx(ctx, tx, c.CommunityID, "message.created", actorHandle, &channelID, payload, now, in.ActorSignature)
		if err != nil {
			return err
		}
		for _, att := range attachments {
			res, err := tx.ExecContext(ctx,
				`UPDATE attachments SET community_id = ?, message_event_id = ? WHERE attachment_id = ? AND status = 'uploaded' AND message_event_id IS NULL`,
				c.CommunityID, ev.EventID, att.AttachmentID,
			)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("%w: attachment %s is no longer available", ErrConflict, att.AttachmentID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) EditMessage(ctx context.Context, actor *store.User, messageEventID, content string, actorSig ...*event.ActorSignature) (*event.Event, error) {
	var sig *event.ActorSignature
	if len(actorSig) > 0 {
		sig = actorSig[0]
	}
	target, err := s.st.GetEvent(ctx, messageEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.ChannelID == nil {
		return nil, ErrNotFound
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *target.ChannelID)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.editRemoteMessage(ctx, actor, c, target, content, sig)
	}
	if target.Actor != s.userHandle(actor) {
		return nil, fmt.Errorf("%w: only the author can edit a message", ErrForbidden)
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if event.IsRedacted(target.Payload) {
		return nil, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
	if err := validateMessageContent(content, false); err != nil {
		return nil, err
	}
	payload := struct {
		TargetEventID string `json:"target_event_id"`
		Content       string `json:"content"`
	}{messageEventID, content}
	actorHandle := s.userHandle(actor)
	if err := s.verifyActorSignatureForPayload(ctx, "message.edited", actorHandle, target.ChannelID, payload, sig); err != nil {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventWithActorTx(ctx, tx, c.CommunityID, "message.edited", actorHandle, target.ChannelID, payload, now, sig)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) DeleteMessage(ctx context.Context, actor *store.User, messageEventID string, actorSig ...*event.ActorSignature) (*event.Event, error) {
	var sig *event.ActorSignature
	if len(actorSig) > 0 {
		sig = actorSig[0]
	}
	target, err := s.st.GetEvent(ctx, messageEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.ChannelID == nil {
		return nil, ErrNotFound
	}
	// Capture attachment IDs before payload redaction hides them.
	attachmentIDs := attachmentIDsFromPayload(target.Payload)
	if event.IsRedacted(target.Payload) {
		existing, ferr := s.st.FindMessageDeleted(ctx, *target.ChannelID, messageEventID)
		if ferr != nil {
			if errors.Is(ferr, store.ErrNotFound) {
				return nil, fmt.Errorf("%w: message already deleted", ErrConflict)
			}
			return nil, ferr
		}
		return existing, nil
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *target.ChannelID)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.deleteRemoteMessage(ctx, actor, c, target, messageEventID, sig)
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	actorHandle := s.userHandle(actor)
	if target.Actor != actorHandle {
		cperms := channelPermissions(c, m, ch, roles)
		if !hasPerm(cperms, "manage_messages") {
			return nil, fmt.Errorf("%w: missing permission manage_messages", ErrForbidden)
		}
		if !isOwner(c, m) {
			if author, aerr := s.st.GetMember(ctx, c.CommunityID, target.Actor); aerr == nil {
				if memberRank(author, roles) >= memberRank(m, roles) {
					return nil, fmt.Errorf("%w: cannot delete a message from a member at or above your rank", ErrForbidden)
				}
			} else if !errors.Is(aerr, store.ErrNotFound) {
				return nil, aerr
			}
		}
	}
	payload := map[string]any{"target_event_id": messageEventID}
	if err := s.verifyActorSignatureForPayload(ctx, "message.deleted", actorHandle, target.ChannelID, payload, sig); err != nil {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventWithActorTx(ctx, tx, c.CommunityID, "message.deleted", actorHandle, target.ChannelID, payload, now, sig)
		if err != nil {
			return err
		}
		if err := s.redactTargetTx(ctx, tx, c.CommunityID, messageEventID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attachments SET status = 'deleted' WHERE message_event_id = ?`, messageEventID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range attachmentIDs {
		s.removeBlob(id)
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func validateEmoji(emoji string) error {
	if emoji == "" || len(emoji) > 64 || !utf8.ValidString(emoji) {
		return fmt.Errorf("%w: invalid emoji", ErrInvalid)
	}
	for _, r := range emoji {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: invalid emoji", ErrInvalid)
		}
	}
	return nil
}

func (s *Service) reactionActive(ctx context.Context, channelID, targetEventID, actorHandle, emoji string) (bool, error) {
	events, _, err := s.st.ListChannelEvents(ctx, channelID, nil, nil, 100000)
	if err != nil {
		return false, err
	}
	active := false
	for _, ev := range events {
		if ev.Type != "reaction.added" && ev.Type != "reaction.removed" {
			continue
		}
		if ev.Actor != actorHandle {
			continue
		}
		var p struct {
			TargetEventID string `json:"target_event_id"`
			Emoji         string `json:"emoji"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			continue
		}
		if p.TargetEventID == targetEventID && p.Emoji == emoji {
			active = ev.Type == "reaction.added"
		}
	}
	return active, nil
}

func (s *Service) loadReactionTarget(ctx context.Context, actor *store.User, messageEventID string) (*event.Event, *store.Channel, *store.Community, *store.Member, []*store.Role, error) {
	target, err := s.st.GetEvent(ctx, messageEventID)
	if err != nil {
		return nil, nil, nil, nil, nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.ChannelID == nil {
		return nil, nil, nil, nil, nil, ErrNotFound
	}
	if event.IsRedacted(target.Payload) {
		return nil, nil, nil, nil, nil, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *target.ChannelID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, nil, nil, nil, nil, ErrForbidden
	}
	return target, ch, c, m, roles, nil
}

func (s *Service) AddReaction(ctx context.Context, actor *store.User, messageEventID, emoji string, actorSig ...*event.ActorSignature) (*event.Event, error) {
	var sig *event.ActorSignature
	if len(actorSig) > 0 {
		sig = actorSig[0]
	}
	if err := validateEmoji(emoji); err != nil {
		return nil, err
	}
	_, ch, c, m, roles, err := s.loadReactionTarget(ctx, actor, messageEventID)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.addRemoteReaction(ctx, actor, c, ch, messageEventID, emoji, sig)
	}
	cperms := channelPermissions(c, m, ch, roles)
	if !hasPerm(cperms, "add_reactions") {
		return nil, fmt.Errorf("%w: missing permission add_reactions", ErrForbidden)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
	actorHandle := s.userHandle(actor)
	active, err := s.reactionActive(ctx, ch.ChannelID, messageEventID, actorHandle, emoji)
	if err != nil {
		return nil, err
	}
	if active {
		return nil, nil // idempotent no-op
	}
	payload := map[string]any{"target_event_id": messageEventID, "emoji": emoji}
	if err := s.verifyActorSignatureForPayload(ctx, "reaction.added", actorHandle, &ch.ChannelID, payload, sig); err != nil {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventWithActorTx(ctx, tx, c.CommunityID, "reaction.added", actorHandle, &ch.ChannelID, payload, now, sig)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) RemoveReaction(ctx context.Context, actor *store.User, messageEventID, emoji string, actorSig ...*event.ActorSignature) (*event.Event, error) {
	var sig *event.ActorSignature
	if len(actorSig) > 0 {
		sig = actorSig[0]
	}
	if err := validateEmoji(emoji); err != nil {
		return nil, err
	}
	_, ch, c, m, _, err := s.loadReactionTarget(ctx, actor, messageEventID)
	if err != nil {
		return nil, err
	}
	if s.isRemoteCommunity(c) {
		return s.removeRemoteReaction(ctx, actor, c, ch, messageEventID, emoji, sig)
	}
	if isTimedOut(m) {
		return nil, ErrTimedOut
	}
	actorHandle := s.userHandle(actor)
	active, err := s.reactionActive(ctx, ch.ChannelID, messageEventID, actorHandle, emoji)
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, nil // idempotent no-op
	}
	payload := map[string]any{"target_event_id": messageEventID, "emoji": emoji}
	if err := s.verifyActorSignatureForPayload(ctx, "reaction.removed", actorHandle, &ch.ChannelID, payload, sig); err != nil {
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		ev, err = s.appendEventWithActorTx(ctx, tx, c.CommunityID, "reaction.removed", actorHandle, &ch.ChannelID, payload, now, sig)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) ListChannelMessages(ctx context.Context, user *store.User, channelID string, beforeSeq, afterSeq *uint64, limit int) ([]*event.Event, bool, uint64, error) {
	ch, c, m, roles, err := s.loadChannelContext(ctx, user, channelID)
	if err != nil {
		return nil, false, 0, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, false, 0, ErrForbidden
	}
	if beforeSeq != nil && afterSeq != nil {
		return nil, false, 0, fmt.Errorf("%w: only one of before_seq or after_seq may be supplied", ErrInvalid)
	}
	if limit <= 0 {
		limit = defaultPage
	}
	if limit > maxPage {
		limit = maxPage
	}
	events, hasMore, err := s.st.ListChannelEvents(ctx, channelID, beforeSeq, afterSeq, limit)
	if err != nil {
		return nil, false, 0, err
	}
	return events, hasMore, c.LatestSeq, nil
}

// ListCommunityEvents returns the user's community stream: community/role/member/
// channel-metadata events in full and message/reaction events as redacted stubs.
func (s *Service) ListCommunityEvents(ctx context.Context, user *store.User, communityID string, since uint64, limit int) ([]any, uint64, uint64, bool, error) {
	c, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, user)
	if err != nil {
		return nil, 0, 0, false, err
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > eventsPageMax {
		limit = eventsPageMax
	}
	events, err := s.st.ListEventsAfter(ctx, communityID, since, limit+1)
	if err != nil {
		return nil, 0, 0, false, err
	}
	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}
	items := make([]any, 0, len(events))
	for _, ev := range events {
		if isContentEvent(ev) {
			items = append(items, EventStub{CommunityID: ev.CommunityID, Seq: ev.Seq, Type: "redacted"})
		} else {
			items = append(items, ev)
		}
	}
	return items, c.LatestSeq, c.HistoryFloorSeq, hasMore, nil
}

func (s *Service) SetReadState(ctx context.Context, user *store.User, channelID string, seq uint64) error {
	ch, c, m, roles, err := s.loadChannelContext(ctx, user, channelID)
	if err != nil {
		return err
	}
	if !canViewChannel(c, m, ch, roles) {
		return ErrForbidden
	}
	if seq > c.LatestSeq {
		return fmt.Errorf("%w: last_read_seq exceeds latest sequence", ErrInvalid)
	}
	if err := s.st.UpsertReadState(ctx, user.UserID, channelID, seq, nowStamp()); err != nil {
		return err
	}
	s.publishReadState(user.UserID, channelID, seq)
	return nil
}

func (s *Service) ListReadStates(ctx context.Context, user *store.User, communityID string) ([]*store.ReadState, error) {
	if _, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, user); err != nil {
		return nil, err
	}
	return s.st.ListReadStatesForCommunity(ctx, user.UserID, communityID)
}

// ThreadView contains a root message, its direct replies, and thread events.
type ThreadView struct {
	RootEventID string         `json:"root_event_id"`
	ReplyCount  int            `json:"reply_count"`
	Events      []*event.Event `json:"events"`
}

// GetThread returns the reply thread for a channel message.
func (s *Service) GetThread(ctx context.Context, actor *store.User, rootEventID string) (*ThreadView, error) {
	root, err := s.st.GetEvent(ctx, rootEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if root.Type != "message.created" || root.ChannelID == nil {
		return nil, ErrNotFound
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *root.ChannelID)
	if err != nil {
		return nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	events, err := s.st.ListThreadEvents(ctx, c.CommunityID, ch.ChannelID, root.EventID, 500)
	if err != nil {
		return nil, err
	}
	replyCount := 0
	for _, ev := range events {
		if ev.Type != "message.created" || ev.EventID == root.EventID {
			continue
		}
		var p struct {
			ReplyTo string `json:"reply_to"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.ReplyTo == root.EventID {
			replyCount++
		}
	}
	return &ThreadView{RootEventID: root.EventID, ReplyCount: replyCount, Events: events}, nil
}
