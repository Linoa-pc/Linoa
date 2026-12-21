package core

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

var botCommandNameRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

type RegisterBotCommandInput struct {
	Description string `json:"description"`
	ArgsHint    string `json:"args_hint"`
}

func requireBotAccount(bot *store.User) error {
	if bot == nil || !bot.IsBot || bot.DeletedAt != nil {
		return ErrForbidden
	}
	return nil
}

func (s *Service) ownBotCommandView(c *store.BotCommand) map[string]any {
	out := map[string]any{
		"command_id":  c.CommandID,
		"name":        c.Name,
		"description": c.Description,
		"args_hint":   c.ArgsHint,
		"created_at":  c.CreatedAt,
		"updated_at":  c.UpdatedAt,
	}
	if c.BotLocalpart != "" {
		out["bot"] = map[string]any{
			"user_id":      c.BotUserID,
			"handle":       handle.Format(c.BotLocalpart, s.serverName),
			"display_name": c.BotDisplayName,
			"avatar":       decodeAvatar(c.BotAvatarJSON),
		}
	}
	return out
}

func (s *Service) ListOwnBotCommands(ctx context.Context, bot *store.User) ([]map[string]any, error) {
	if err := requireBotAccount(bot); err != nil {
		return nil, err
	}
	cmds, err := s.st.ListBotCommandsByBot(ctx, bot.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(cmds))
	for _, c := range cmds {
		c.BotLocalpart = bot.Localpart
		c.BotDisplayName = bot.DisplayName
		c.BotAvatarJSON = bot.AvatarJSON
		out = append(out, s.ownBotCommandView(c))
	}
	return out, nil
}

// RegisterBotCommand creates or updates a slash command owned by a bot.
// The returned bool reports whether a new command was created.
func (s *Service) RegisterBotCommand(ctx context.Context, bot *store.User, name string, in RegisterBotCommandInput) (map[string]any, bool, error) {
	if err := requireBotAccount(bot); err != nil {
		return nil, false, err
	}
	name = strings.TrimSpace(name)
	if !botCommandNameRe.MatchString(name) {
		return nil, false, fmt.Errorf("%w: command name must be 1-32 lowercase letters, digits, hyphens, or underscores", ErrInvalid)
	}
	description := strings.TrimSpace(in.Description)
	if n := utf8.RuneCountInString(description); n < 1 || n > 100 {
		return nil, false, fmt.Errorf("%w: description must be 1-100 characters", ErrInvalid)
	}
	argsHint := strings.TrimSpace(in.ArgsHint)
	if n := utf8.RuneCountInString(argsHint); n > 64 {
		return nil, false, fmt.Errorf("%w: args_hint must be at most 64 characters", ErrInvalid)
	}
	now := time.Now().UTC().Format(timeLayout)
	existing, err := s.st.GetBotCommand(ctx, bot.UserID, name)
	if err == nil {
		if err := s.st.UpdateBotCommand(ctx, existing.CommandID, description, argsHint, now); err != nil {
			return nil, false, mapStoreErr(err)
		}
		existing.Description = description
		existing.ArgsHint = argsHint
		existing.UpdatedAt = now
		existing.BotLocalpart = bot.Localpart
		existing.BotDisplayName = bot.DisplayName
		existing.BotAvatarJSON = bot.AvatarJSON
		return s.ownBotCommandView(existing), false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, false, err
	}
	cmd := &store.BotCommand{
		CommandID:      ulid.New("cmd"),
		BotUserID:      bot.UserID,
		Name:           name,
		Description:    description,
		ArgsHint:       argsHint,
		CreatedAt:      now,
		UpdatedAt:      now,
		BotLocalpart:   bot.Localpart,
		BotDisplayName: bot.DisplayName,
		BotAvatarJSON:  bot.AvatarJSON,
	}
	if err := s.st.CreateBotCommand(ctx, cmd); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, false, ErrConflict
		}
		return nil, false, err
	}
	return s.ownBotCommandView(cmd), true, nil
}

func (s *Service) DeleteBotCommand(ctx context.Context, bot *store.User, name string) error {
	if err := requireBotAccount(bot); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if !botCommandNameRe.MatchString(name) {
		return ErrNotFound
	}
	if err := s.st.DeleteBotCommand(ctx, bot.UserID, name); err != nil {
		return mapStoreErr(err)
	}
	return nil
}

// ListCommunityBotCommands returns commands available to members of a
// community from bot accounts that belong to it.
func (s *Service) ListCommunityBotCommands(ctx context.Context, actor *store.User, communityID string) ([]map[string]any, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	if _, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor); err != nil {
		return nil, err
	}
	cmds, err := s.st.ListBotCommandsForCommunity(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, s.ownBotCommandView(c))
	}
	return out, nil
}
