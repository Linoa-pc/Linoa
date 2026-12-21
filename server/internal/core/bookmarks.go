package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/store"
)

type BookmarkView struct {
	EventID       string `json:"event_id"`
	CommunityID   string `json:"community_id"`
	CommunityName string `json:"community_name"`
	ChannelID     string `json:"channel_id"`
	ChannelName   string `json:"channel_name"`
	Actor         string `json:"actor"`
	Content       string `json:"content"`
	CreatedAt     string `json:"created_at"`
	BookmarkedAt  string `json:"bookmarked_at"`
}

// BookmarkMessage saves a visible, non-deleted message for the actor.
func (s *Service) BookmarkMessage(ctx context.Context, actor *store.User, eventID string) error {
	if actor == nil {
		return ErrForbidden
	}
	ev, err := s.st.GetEvent(ctx, strings.TrimSpace(eventID))
	if err != nil {
		return mapStoreErr(err)
	}
	if ev.Type != "message.created" || ev.ChannelID == nil {
		return ErrNotFound
	}
	if event.IsRedacted(ev.Payload) {
		return fmt.Errorf("%w: message is deleted", ErrConflict)
	}
	ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *ev.ChannelID)
	if err != nil {
		return err
	}
	if !canViewChannel(c, m, ch, roles) {
		return ErrForbidden
	}
	return s.st.AddBookmark(ctx, actor.UserID, ev.EventID, nowStamp())
}

// RemoveBookmark removes a saved message for the actor (idempotent).
func (s *Service) RemoveBookmark(ctx context.Context, actor *store.User, eventID string) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.st.RemoveBookmark(ctx, actor.UserID, strings.TrimSpace(eventID))
}

// ListBookmarks returns saved messages the actor can still view, with current
// edited content and attachment filenames.
func (s *Service) ListBookmarks(ctx context.Context, actor *store.User, limit int) ([]BookmarkView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	bookmarks, err := s.st.ListBookmarks(ctx, actor.UserID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]BookmarkView, 0, len(bookmarks))
	for _, b := range bookmarks {
		ev, err := s.st.GetEvent(ctx, b.EventID)
		if err != nil || ev.Type != "message.created" || ev.ChannelID == nil {
			continue
		}
		if event.IsRedacted(ev.Payload) {
			continue
		}
		ch, c, m, roles, err := s.loadChannelContext(ctx, actor, *ev.ChannelID)
		if err != nil || !canViewChannel(c, m, ch, roles) {
			continue
		}
		var payload struct {
			Content     string `json:"content"`
			Attachments []struct {
				Filename string `json:"filename"`
			} `json:"attachments"`
		}
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			continue
		}
		content := payload.Content
		if edited, ok, err := s.st.LatestMessageEdit(ctx, ev.CommunityID, ev.EventID); err == nil && ok {
			content = edited
		}
		if strings.TrimSpace(content) == "" && len(payload.Attachments) > 0 {
			names := make([]string, 0, len(payload.Attachments))
			for _, a := range payload.Attachments {
				if strings.TrimSpace(a.Filename) != "" {
					names = append(names, strings.TrimSpace(a.Filename))
				}
			}
			content = strings.Join(names, ", ")
		}
		out = append(out, BookmarkView{
			EventID:       ev.EventID,
			CommunityID:   c.CommunityID,
			CommunityName: c.Name,
			ChannelID:     ch.ChannelID,
			ChannelName:   ch.Name,
			Actor:         ev.Actor,
			Content:       content,
			CreatedAt:     ev.CreatedAt,
			BookmarkedAt:  b.CreatedAt,
		})
	}
	return out, nil
}
