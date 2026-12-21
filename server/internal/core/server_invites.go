package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

// CreateServerInviteInput is a partial registration invite creation request.
type CreateServerInviteInput struct {
	MaxUses   *int64  `json:"max_uses"`
	ExpiresAt *string `json:"expires_at"`
	Note      *string `json:"note"`
}

// ServerInviteView is the client/federation representation of a registration invite.
type ServerInviteView struct {
	InviteID      string  `json:"invite_id"`
	Code          string  `json:"code"`
	CreatorHandle string  `json:"creator_handle"`
	Note          string  `json:"note"`
	MaxUses       *int64  `json:"max_uses"`
	Uses          int64   `json:"uses"`
	ExpiresAt     *string `json:"expires_at"`
	Revoked       bool    `json:"revoked"`
	CreatedAt     string  `json:"created_at"`
	URL           string  `json:"url"`
}

func (s *Service) serverInviteView(inv *store.ServerInvite) ServerInviteView {
	scheme := "https"
	if federation.IsLocalDevServer(s.serverName) {
		scheme = "http"
	}
	return ServerInviteView{
		InviteID: inv.InviteID, Code: inv.Code, CreatorHandle: inv.CreatorHandle, Note: inv.Note,
		MaxUses: inv.MaxUses, Uses: inv.Uses, ExpiresAt: inv.ExpiresAt, Revoked: inv.RevokedAt != nil,
		CreatedAt: inv.CreatedAt, URL: scheme + "://" + s.serverName + "/?invite=" + inv.Code,
	}
}

func requireServerAdmin(actor *store.User) error {
	if actor == nil || !actor.IsAdmin {
		return ErrForbidden
	}
	return nil
}

// CreateServerInvite creates a registration invite. Server administrators only.
func (s *Service) CreateServerInvite(ctx context.Context, actor *store.User, in CreateServerInviteInput) (*ServerInviteView, error) {
	if err := requireServerAdmin(actor); err != nil {
		return nil, err
	}
	maxUses, expiresAt, err := validateCreateInviteInput(CreateInviteInput{MaxUses: in.MaxUses, ExpiresAt: in.ExpiresAt})
	if err != nil {
		return nil, err
	}
	note := ""
	if in.Note != nil {
		note = strings.TrimSpace(*in.Note)
		if utf8.RuneCountInString(note) > 120 {
			return nil, fmt.Errorf("%w: note must be at most 120 characters", ErrInvalid)
		}
	}
	now := nowStamp()
	creatorID := actor.UserID
	inv := &store.ServerInvite{
		CreatorUserID: &creatorID,
		CreatorHandle: s.userHandle(actor),
		Note:          note,
		MaxUses:       maxUses,
		Uses:          0,
		ExpiresAt:     expiresAt,
		CreatedAt:     now,
	}
	for attempt := 0; attempt < 5; attempt++ {
		code, cerr := generateInviteCode()
		if cerr != nil {
			return nil, cerr
		}
		inv.InviteID = ulid.New("sinv")
		inv.Code = code
		err = s.st.CreateServerInvite(ctx, inv)
		if err == nil {
			view := s.serverInviteView(inv)
			return &view, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, err
		}
	}
	return nil, errors.New("core: failed to generate a unique server invite code")
}

// ListServerInvites lists registration invites. Server administrators only.
func (s *Service) ListServerInvites(ctx context.Context, actor *store.User) ([]ServerInviteView, error) {
	if err := requireServerAdmin(actor); err != nil {
		return nil, err
	}
	list, err := s.st.ListServerInvites(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ServerInviteView, 0, len(list))
	for _, inv := range list {
		out = append(out, s.serverInviteView(inv))
	}
	return out, nil
}

// RevokeServerInvite revokes a registration invite. Server administrators only.
func (s *Service) RevokeServerInvite(ctx context.Context, actor *store.User, inviteID string) error {
	if err := requireServerAdmin(actor); err != nil {
		return err
	}
	return mapStoreErr(s.st.RevokeServerInvite(ctx, inviteID, nowStamp()))
}
