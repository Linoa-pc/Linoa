package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/store"
)

type SearchResultView struct {
	EventID       string `json:"event_id"`
	CommunityID   string `json:"community_id"`
	CommunityName string `json:"community_name"`
	CommunityKey  string `json:"community_handle"`
	ChannelID     string `json:"channel_id"`
	ChannelName   string `json:"channel_name"`
	Actor         string `json:"actor"`
	Content       string `json:"content"`
	CreatedAt     string `json:"created_at"`
	Seq           uint64 `json:"seq"`
}

type searchChannelMeta struct {
	communityID   string
	communityName string
	communityKey  string
	channelName   string
}

type parsedSearchQuery struct {
	Text          string
	From          string
	In            string
	HasAttachment bool
	MediaPrefix   string
	After         *time.Time
	Before        *time.Time
}

func parseSearchTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid date %q", raw)
}

func parseSearchQuery(raw string) (parsedSearchQuery, error) {
	var out parsedSearchQuery
	text := make([]string, 0, 8)
	for _, token := range strings.Fields(raw) {
		lower := strings.ToLower(token)
		switch {
		case strings.HasPrefix(lower, "from:") && len(token) > len("from:"):
			v := strings.TrimPrefix(strings.TrimSpace(token[len("from:"):]), "@")
			if v == "" {
				return out, fmt.Errorf("%w: invalid from filter", ErrInvalid)
			}
			out.From = v
		case strings.HasPrefix(lower, "in:") && len(token) > len("in:"):
			v := strings.TrimPrefix(strings.TrimSpace(token[len("in:"):]), "#")
			if v == "" {
				return out, fmt.Errorf("%w: invalid in filter", ErrInvalid)
			}
			out.In = v
		case strings.HasPrefix(lower, "has:") && len(token) > len("has:"):
			v := strings.ToLower(strings.TrimSpace(token[len("has:"):]))
			switch v {
			case "attachment", "file":
				out.HasAttachment = true
			case "image", "video", "audio":
				out.HasAttachment = true
				out.MediaPrefix = v + "/"
			default:
				return out, fmt.Errorf("%w: unknown has filter %q", ErrInvalid, v)
			}
		case strings.HasPrefix(lower, "before:") && len(token) > len("before:"):
			t, err := parseSearchTime(token[len("before:"):])
			if err != nil {
				return out, fmt.Errorf("%w: invalid before date", ErrInvalid)
			}
			out.Before = &t
		case strings.HasPrefix(lower, "after:") && len(token) > len("after:"):
			t, err := parseSearchTime(token[len("after:"):])
			if err != nil {
				return out, fmt.Errorf("%w: invalid after date", ErrInvalid)
			}
			out.After = &t
		default:
			text = append(text, token)
		}
	}
	out.Text = strings.Join(text, " ")
	return out, nil
}

// SearchMessages searches accessible channel messages for the caller.
// Supported filters in the query string: from:<user>, in:<channel>, has:attachment,
// has:image|video|audio, before:<date|RFC3339>, after:<date|RFC3339>.
func (s *Service) SearchMessages(ctx context.Context, actor *store.User, query, communityID, channelID string, limit int) ([]SearchResultView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return []SearchResultView{}, nil
	}
	if utf8.RuneCountInString(query) > 300 {
		return nil, fmt.Errorf("%w: query is too long", ErrInvalid)
	}
	parsed, err := parseSearchQuery(query)
	if err != nil {
		return nil, err
	}
	if parsed.Text == "" && parsed.From == "" && parsed.In == "" && !parsed.HasAttachment && parsed.After == nil && parsed.Before == nil {
		return nil, fmt.Errorf("%w: query is empty", ErrInvalid)
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	actorHandle := s.userHandle(actor)
	meta := map[string]searchChannelMeta{}

	addCommunity := func(c *store.Community) error {
		m, err := s.st.GetMember(ctx, c.CommunityID, actorHandle)
		if err != nil {
			return nil
		}
		roles, err := s.st.ListRoles(ctx, c.CommunityID)
		if err != nil {
			return err
		}
		channels, err := s.st.ListChannels(ctx, c.CommunityID)
		if err != nil {
			return err
		}
		for _, ch := range channels {
			if !canViewChannel(c, m, ch, roles) {
				continue
			}
			meta[ch.ChannelID] = searchChannelMeta{
				communityID:   c.CommunityID,
				communityName: c.Name,
				communityKey:  s.communityHandle(c),
				channelName:   ch.Name,
			}
		}
		return nil
	}

	if channelID != "" {
		ch, err := s.st.GetChannel(ctx, channelID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if communityID != "" && ch.CommunityID != communityID {
			return []SearchResultView{}, nil
		}
		c, err := s.st.GetCommunity(ctx, ch.CommunityID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if err := addCommunity(c); err != nil {
			return nil, err
		}
	} else if communityID != "" {
		c, err := s.st.GetCommunity(ctx, communityID)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		if err := addCommunity(c); err != nil {
			return nil, err
		}
	} else {
		communities, err := s.st.ListCommunitiesByMember(ctx, actorHandle)
		if err != nil {
			return nil, err
		}
		for _, c := range communities {
			if err := addCommunity(c); err != nil {
				return nil, err
			}
		}
	}

	if parsed.In != "" {
		filtered := map[string]searchChannelMeta{}
		want := strings.ToLower(parsed.In)
		for id, m := range meta {
			if id == parsed.In || strings.ToLower(m.channelName) == want {
				filtered[id] = m
			}
		}
		meta = filtered
		if len(meta) == 0 {
			return []SearchResultView{}, nil
		}
	}

	channelIDs := make([]string, 0, len(meta))
	for id := range meta {
		channelIDs = append(channelIDs, id)
	}
	filter := store.MessageSearchFilter{
		ChannelIDs:    channelIDs,
		Query:         parsed.Text,
		Actor:         parsed.From,
		HasAttachment: parsed.HasAttachment,
		MediaPrefix:   parsed.MediaPrefix,
		Limit:         limit,
	}
	if parsed.After != nil {
		filter.After = parsed.After.Format(timeLayout)
	}
	if parsed.Before != nil {
		filter.Before = parsed.Before.Format(timeLayout)
	}
	events, err := s.st.SearchMessageEventsFiltered(ctx, filter)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(parsed.Text)
	out := make([]SearchResultView, 0, len(events))
	for _, ev := range events {
		if ev.ChannelID == nil {
			continue
		}
		m, ok := meta[*ev.ChannelID]
		if !ok {
			continue
		}
		var payload struct {
			Content     string `json:"content"`
			Redacted    bool   `json:"redacted"`
			Attachments []struct {
				Filename    string `json:"filename"`
				ContentType string `json:"content_type"`
			} `json:"attachments"`
		}
		if err := json.Unmarshal(ev.Payload, &payload); err != nil || payload.Redacted {
			continue
		}
		if parsed.HasAttachment && len(payload.Attachments) == 0 {
			continue
		}
		if parsed.MediaPrefix != "" {
			mediaOK := false
			for _, a := range payload.Attachments {
				if strings.HasPrefix(strings.ToLower(a.ContentType), parsed.MediaPrefix) {
					mediaOK = true
					break
				}
			}
			if !mediaOK {
				continue
			}
		}
		content := payload.Content
		if editedContent, ok, err := s.st.LatestMessageEdit(ctx, ev.CommunityID, ev.EventID); err == nil && ok {
			content = editedContent
		}
		if needle != "" && !strings.Contains(strings.ToLower(content), needle) {
			nameMatch := false
			for _, a := range payload.Attachments {
				if strings.Contains(strings.ToLower(a.Filename), needle) {
					nameMatch = true
					break
				}
			}
			if !nameMatch {
				continue
			}
		}
		attachmentNames := make([]string, 0, len(payload.Attachments))
		for _, a := range payload.Attachments {
			if strings.TrimSpace(a.Filename) != "" {
				attachmentNames = append(attachmentNames, strings.TrimSpace(a.Filename))
			}
		}
		if strings.TrimSpace(content) == "" && len(attachmentNames) > 0 {
			content = strings.Join(attachmentNames, ", ")
		} else if len(attachmentNames) > 0 && needle != "" {
			matched := make([]string, 0, len(attachmentNames))
			for _, name := range attachmentNames {
				if strings.Contains(strings.ToLower(name), needle) && !strings.Contains(strings.ToLower(content), needle) {
					matched = append(matched, name)
				}
			}
			if len(matched) > 0 {
				content = content + " · " + strings.Join(matched, ", ")
			}
		}
		out = append(out, SearchResultView{
			EventID:       ev.EventID,
			CommunityID:   m.communityID,
			CommunityName: m.communityName,
			CommunityKey:  m.communityKey,
			ChannelID:     *ev.ChannelID,
			ChannelName:   m.channelName,
			Actor:         ev.Actor,
			Content:       content,
			CreatedAt:     ev.CreatedAt,
			Seq:           ev.Seq,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
