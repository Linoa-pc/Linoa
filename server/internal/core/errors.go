// Package core implements Linoa Server's domain logic: communities, channels,
// roles, members, the signed event log, permissions, and message operations.
package core

import "errors"

var (
	ErrInvalid                = errors.New("invalid request")
	ErrNotFound               = errors.New("not found")
	ErrForbidden              = errors.New("forbidden")
	ErrNotMember              = errors.New("not a member")
	ErrConflict               = errors.New("conflict")
	ErrTimedOut               = errors.New("timed out")
	ErrOwnerCannotLeave       = errors.New("owner cannot leave")
	ErrInviteRequired         = errors.New("invite required")
	ErrInviteInvalid          = errors.New("invite invalid")
	ErrBanned                 = errors.New("user is banned")
	ErrOriginSeqConflict      = errors.New("origin sequence conflict")
	ErrHostUnavailable        = errors.New("host unavailable")
	ErrRateLimited            = errors.New("rate limited")
	ErrKeyPackagesUnavailable = errors.New("key packages unavailable")
	ErrDMBlocked              = errors.New("dm blocked")
	ErrServerBlocked          = errors.New("server blocked")
	ErrFrozen                 = errors.New("community frozen for migration")
	ErrMoved                  = errors.New("community moved")
	ErrWebhookInvalid         = errors.New("invalid webhook")
)
