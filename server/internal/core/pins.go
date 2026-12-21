package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
)

const (
	eventPinned   = "x-linoa-pins.pinned"
	eventUnpinned = "x-linoa-pins.unpinned"
)

// PinnedMessageView is a currently pinned channel message.
type PinnedMessageView struct {
	EventID     string `json:"event_id"`
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	Actor       string `json:"actor"`
	Content     string `json:"content"`
	PinnedBy    string `json:"pinned_by"`
	PinnedAt    string `json:"pinned_at"`
	PinnedSeq   uint64 `json:"pinned_seq"`
	CreatedAt   string `json:"created_at"`
}

// PinMessage pins or unpins a channel message. Requires manage_messages on the
// message's channel. Returns (nil, nil) for a semantic no-op.
func (s *Service) PinMessage(ctx context.Context, actor *store.User, messageEventID string, pin bool) (*event.Event, error) {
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
		if !canViewChannel(c, m, ch, roles) {
			return nil, ErrForbidden
		}
		return s.pinRemoteMessage(ctx, actor, c, target, pin)
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if !hasPerm(channelPermissions(c, m, ch, roles), "manage_messages") {
		return nil, fmt.Errorf("%w: missing permission manage_messages", ErrForbidden)
	}
	if pin && event.IsRedacted(target.Payload) {
		return nil, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	pinned, err := s.st.GetPinState(ctx, ch.ChannelID, messageEventID)
	if err != nil {
		return nil, err
	}
	if pinned == pin {
		return nil, nil
	}
	typ := eventUnpinned
	if pin {
		typ = eventPinned
	}
	actorHandle := s.userHandle(actor)
	payload := map[string]any{"target_event_id": messageEventID}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, typ, actorHandle, target.ChannelID, payload, nowStamp())
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

func (s *Service) pinRemoteMessage(ctx context.Context, actor *store.User, c *store.Community, target *event.Event, pin bool) (*event.Event, error) {
	typ := eventUnpinned
	if pin {
		typ = eventPinned
	}
	payload := map[string]any{"target_event_id": target.EventID}
	return s.submitCandidate(ctx, c.CommunityID, s.userHandle(actor), typ, target.ChannelID, payload)
}

func (s *Service) hostValidatePinEvent(ctx context.Context, c *store.Community, caller string, req federation.SubmitEventRequest) (*event.Event, error) {
	if req.ChannelID == nil {
		return nil, fmt.Errorf("%w: channel_id is required", ErrInvalid)
	}
	var p struct {
		TargetEventID string `json:"target_event_id"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil || p.TargetEventID == "" {
		return nil, fmt.Errorf("%w: malformed pin payload", ErrInvalid)
	}
	target, err := s.st.GetEvent(ctx, p.TargetEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if target.Type != "message.created" || target.CommunityID != c.CommunityID || target.ChannelID == nil || *target.ChannelID != *req.ChannelID {
		return nil, ErrNotFound
	}
	ch, _, m, roles, err := s.hostChannelContext(ctx, c.CommunityID, target.ChannelID, req.Actor)
	if err != nil {
		return nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if !hasPerm(channelPermissions(c, m, ch, roles), "manage_messages") {
		return nil, fmt.Errorf("%w: missing permission manage_messages", ErrForbidden)
	}
	pin := req.Type == eventPinned
	if pin && event.IsRedacted(target.Payload) {
		return nil, fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	pinned, err := s.st.GetPinState(ctx, ch.ChannelID, target.EventID)
	if err != nil {
		return nil, err
	}
	if pinned == pin {
		return nil, nil
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendSubmittedEventTx(ctx, tx, c.CommunityID, req.Type, req.Actor, req.ChannelID, req.CreatedAt, req.Payload, req.PayloadSHA256, caller, req.OriginEpoch, req.OriginSeq, req.OriginSignature, req.ActorSignature)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

// ListPinnedMessages returns currently pinned, non-deleted messages in channels
// the caller can view, newest pin first.
func (s *Service) ListPinnedMessages(ctx context.Context, actor *store.User, communityID string) ([]PinnedMessageView, error) {
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	_ = c
	channels, err := s.st.ListChannels(ctx, communityID)
	if err != nil {
		return nil, err
	}
	channelNames := map[string]string{}
	for _, ch := range channels {
		if canViewChannel(c, m, ch, roles) {
			channelNames[ch.ChannelID] = ch.Name
		}
	}
	pinEvents, err := s.st.ListCommunityPinEvents(ctx, communityID)
	if err != nil {
		return nil, err
	}
	latest := map[string]*event.Event{}
	for _, ev := range pinEvents {
		var p struct {
			TargetEventID string `json:"target_event_id"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.TargetEventID != "" {
			latest[p.TargetEventID] = ev
		}
	}
	out := make([]PinnedMessageView, 0, len(latest))
	for targetID, pe := range latest {
		if pe.Type != eventPinned {
			continue
		}
		msg, err := s.st.GetEvent(ctx, targetID)
		if err != nil || msg.Type != "message.created" || msg.ChannelID == nil || event.IsRedacted(msg.Payload) {
			continue
		}
		chName, ok := channelNames[*msg.ChannelID]
		if !ok {
			continue
		}
		var payload struct {
			Content     string `json:"content"`
			Attachments []struct {
				Filename string `json:"filename"`
			} `json:"attachments"`
		}
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			continue
		}
		content := payload.Content
		if edited, ok, err := s.st.LatestMessageEdit(ctx, communityID, msg.EventID); err == nil && ok {
			content = edited
		}
		if strings.TrimSpace(content) == "" {
			names := make([]string, 0, len(payload.Attachments))
			for _, a := range payload.Attachments {
				if strings.TrimSpace(a.Filename) != "" {
					names = append(names, strings.TrimSpace(a.Filename))
				}
			}
			content = strings.Join(names, ", ")
		}
		out = append(out, PinnedMessageView{
			EventID: msg.EventID, ChannelID: *msg.ChannelID, ChannelName: chName,
			Actor: msg.Actor, Content: content,
			PinnedBy: pe.Actor, PinnedAt: pe.CreatedAt, PinnedSeq: pe.Seq, CreatedAt: msg.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PinnedSeq > out[j].PinnedSeq })
	if len(out) > 100 {
		out = out[:100]
	}
	return out, nil
}
