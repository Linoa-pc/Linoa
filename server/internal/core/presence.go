package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/store"
)

const (
	maxStatusTextChars  = 128
	maxStatusEmojiChars = 32
)

func normalizePresenceStatus(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "online":
		return "online", nil
	case "idle":
		return "idle", nil
	case "dnd":
		return "dnd", nil
	case "invisible":
		return "invisible", nil
	default:
		return "", fmt.Errorf("%w: presence_status must be online, idle, dnd, or invisible", ErrInvalid)
	}
}

func effectivePresence(pref string, online bool) string {
	if !online {
		return "offline"
	}
	switch pref {
	case "idle", "dnd":
		return pref
	case "invisible":
		return "offline"
	default:
		return "online"
	}
}

func (s *Service) onlineUsers() map[string]bool {
	s.mu.RLock()
	p := s.publisher
	s.mu.RUnlock()
	if p == nil {
		return map[string]bool{}
	}
	return p.OnlineUsers()
}

func (s *Service) publishPresence(userIDs []string, frame []byte) {
	if len(userIDs) == 0 {
		return
	}
	s.mu.RLock()
	p := s.publisher
	s.mu.RUnlock()
	if p != nil {
		p.PublishPresence(userIDs, frame)
	}
}

// SetUserStatus updates the caller's presence preference and custom status.
func (s *Service) SetUserStatus(ctx context.Context, actor *store.User, presenceRaw, statusText, statusEmoji string) (*store.User, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	presence, err := normalizePresenceStatus(presenceRaw)
	if err != nil {
		return nil, err
	}
	statusText = strings.TrimSpace(statusText)
	statusEmoji = strings.TrimSpace(statusEmoji)
	if utf8.RuneCountInString(statusText) > maxStatusTextChars {
		return nil, fmt.Errorf("%w: status_text must be at most %d characters", ErrInvalid, maxStatusTextChars)
	}
	if utf8.RuneCountInString(statusEmoji) > maxStatusEmojiChars {
		return nil, fmt.Errorf("%w: status_emoji must be at most %d characters", ErrInvalid, maxStatusEmojiChars)
	}
	before := *actor
	if err := s.st.UpdateUserStatus(ctx, actor.UserID, presence, statusText, statusEmoji); err != nil {
		return nil, mapStoreErr(err)
	}
	u, err := s.st.GetUserByID(ctx, actor.UserID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	statusChanged := before.StatusText != u.StatusText || before.StatusEmoji != u.StatusEmoji
	if statusChanged {
		if err := s.PropagateProfileUpdate(ctx, u, false, false, true); err != nil {
			// best effort; status is still saved locally
			_ = err
		}
	}
	s.broadcastPresence(ctx, u, true)
	return u, nil
}

// broadcastPresence sends the user's effective presence to everyone sharing a
// community with them (and to the user's own sessions).
func (s *Service) broadcastPresence(ctx context.Context, u *store.User, includeSelf bool) {
	if u == nil {
		return
	}
	online := s.onlineUsers()[u.UserID]
	presence := effectivePresence(u.PresenceStatus, online)
	handle := s.userHandle(u)
	frame, _ := json.Marshal(map[string]any{
		"op": "presence",
		"d": map[string]any{
			"user_id":      u.UserID,
			"handle":       handle,
			"presence":     presence,
			"status_text":  u.StatusText,
			"status_emoji": u.StatusEmoji,
		},
	})
	targets := s.presenceAudience(ctx, handle)
	if !includeSelf {
		filtered := targets[:0]
		for _, id := range targets {
			if id != u.UserID {
				filtered = append(filtered, id)
			}
		}
		targets = filtered
	}
	s.publishPresence(targets, frame)
}

// presenceAudience returns user IDs that share at least one community with handle.
func (s *Service) presenceAudience(ctx context.Context, handle string) []string {
	communities, err := s.st.ListCommunitiesByMember(ctx, handle)
	if err != nil || len(communities) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, c := range communities {
		members, err := s.st.ListMembers(ctx, c.CommunityID)
		if err != nil {
			continue
		}
		for _, m := range members {
			if m.UserID != "" && !seen[m.UserID] {
				seen[m.UserID] = true
				out = append(out, m.UserID)
			}
		}
	}
	return out
}

// BroadcastPresenceForUser is called by the gateway when a user's first
// connection opens or last connection closes.
func (s *Service) BroadcastPresenceForUser(ctx context.Context, userID string) {
	u, err := s.st.GetUserByID(ctx, userID)
	if err != nil || u.DeletedAt != nil {
		return
	}
	s.broadcastPresence(ctx, u, false)
}
