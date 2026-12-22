package core

import (
	"context"
	"encoding/json"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/store"
)

type MessageHistoryEntry struct {
	EventID   string `json:"event_id"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
	Kind      string `json:"kind"` // original | edit
}

type MessageHistoryView struct {
	MessageID string                `json:"message_id"`
	Deleted   bool                  `json:"deleted"`
	Versions  []MessageHistoryEntry `json:"versions"`
}

// MessageHistory returns the original content and every edit version of a
// message visible to the caller. Deleted messages hide all content.
func (s *Service) MessageHistory(ctx context.Context, actor *store.User, messageEventID string) (*MessageHistoryView, error) {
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
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	if event.IsRedacted(target.Payload) {
		return &MessageHistoryView{MessageID: messageEventID, Deleted: true, Versions: []MessageHistoryEntry{}}, nil
	}
	var original struct {
		Content string `json:"content"`
	}
	_ = json.Unmarshal(target.Payload, &original)
	versions := []MessageHistoryEntry{{
		EventID: target.EventID, Content: original.Content, CreatedAt: target.CreatedAt, Kind: "original",
	}}
	edits, err := s.st.ListMessageEdits(ctx, c.CommunityID, messageEventID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	for _, ed := range edits {
		if event.IsRedacted(ed.Payload) {
			continue
		}
		var p struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal(ed.Payload, &p); err != nil {
			continue
		}
		versions = append(versions, MessageHistoryEntry{
			EventID: ed.EventID, Content: p.Content, CreatedAt: ed.CreatedAt, Kind: "edit",
		})
	}
	return &MessageHistoryView{MessageID: messageEventID, Deleted: false, Versions: versions}, nil
}
