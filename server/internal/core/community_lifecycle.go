package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/store"
)

// TransferOwnership hands community ownership to another active member.
// Only the current owner may transfer.
func (s *Service) TransferOwnership(ctx context.Context, actor *store.User, communityID, newOwnerRaw string) (*event.Event, error) {
	c, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	actorHandle := s.userHandle(actor)
	if c.OwnerHandle != actorHandle {
		return nil, fmt.Errorf("%w: only the owner can transfer ownership", ErrForbidden)
	}
	targetHandle, _, err := s.normalizeMemberHandle(newOwnerRaw)
	if err != nil {
		return nil, err
	}
	if targetHandle == c.OwnerHandle {
		return nil, fmt.Errorf("%w: user is already the owner", ErrInvalid)
	}
	if _, err := s.st.GetMember(ctx, communityID, targetHandle); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: new owner must be an active member", ErrInvalid)
		}
		return nil, err
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE communities SET owner_handle = ? WHERE community_id = ?`, targetHandle, communityID); err != nil {
			return err
		}
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, communityID, "community.updated", actorHandle, nil,
			map[string]any{"changes": map[string]any{"owner": targetHandle}}, now)
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}

// DeleteCommunity permanently deletes a community. Only the owner may delete it.
func (s *Service) DeleteCommunity(ctx context.Context, actor *store.User, communityID string) (*event.Event, error) {
	c, _, _, err := s.loadCommunityMemberRoles(ctx, communityID, actor)
	if err != nil {
		return nil, err
	}
	actorHandle := s.userHandle(actor)
	if c.OwnerHandle != actorHandle {
		return nil, fmt.Errorf("%w: only the owner can delete the community", ErrForbidden)
	}
	now := nowStamp()
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, communityID, "community.deleted", actorHandle, nil, map[string]any{}, now)
		if aerr != nil {
			return aerr
		}
		// Cascades remove channels, roles, members, invites, join requests, and events.
		_, derr := tx.ExecContext(ctx, `DELETE FROM communities WHERE community_id = ?`, communityID)
		return derr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(communityID, ev)
	return ev, nil
}
