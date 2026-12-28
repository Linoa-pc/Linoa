// Package federation implements the server-to-server wire types and signed
// HTTP client used by Linoa Federation.
package federation

import (
	"encoding/json"

	"github.com/studio-nosa/linoa/server/internal/event"
)

type Authority struct {
	Mode     string   `json:"mode"`
	Host     string   `json:"host"`
	Replicas []string `json:"replicas"`
}

type ChannelOverride struct {
	RoleID string   `json:"role_id"`
	Allow  []string `json:"allow"`
	Deny   []string `json:"deny"`
}

type Channel struct {
	ChannelID       string            `json:"channel_id"`
	Name            string            `json:"name"`
	Topic           *string           `json:"topic"`
	Category        *string           `json:"category"`
	Position        int               `json:"position"`
	Visibility      string            `json:"visibility"`
	AllowedRoles    []string          `json:"allowed_roles"`
	Overrides       []ChannelOverride `json:"overrides"`
	SlowmodeSeconds int               `json:"slowmode_seconds"`
}

type Role struct {
	RoleID      string   `json:"role_id"`
	Name        string   `json:"name"`
	Color       *string  `json:"color"`
	Position    int      `json:"position"`
	Permissions []string `json:"permissions"`
	Mentionable bool     `json:"mentionable"`
}

type CommunityDescriptor struct {
	CommunityID     string          `json:"community_id"`
	Handle          string          `json:"handle"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Icon            json.RawMessage `json:"icon"`
	Visibility      string          `json:"visibility"`
	JoinPolicy      string          `json:"join_policy"`
	Owner           string          `json:"owner"`
	Authority       Authority       `json:"authority"`
	LatestSeq       uint64          `json:"latest_seq"`
	HistoryFloorSeq uint64          `json:"history_floor_seq"`
	MemberCount     int             `json:"member_count"`
	EveryoneRoleID  string          `json:"everyone_role_id"`
	Channels        []Channel       `json:"channels"`
	Roles           []Role          `json:"roles"`
	MigratedFrom    *string         `json:"migrated_from"`
	CreatedAt       string          `json:"created_at"`
}

type Profile struct {
	DisplayName string          `json:"display_name"`
	Avatar      json.RawMessage `json:"avatar"`
	StatusText  string          `json:"status_text,omitempty"`
	StatusEmoji string          `json:"status_emoji,omitempty"`
}

// UserProfile is the public profile returned by GET /federation/v1/users/{localpart}.
type UserProfile struct {
	UserID      string          `json:"user_id"`
	Handle      string          `json:"handle"`
	DisplayName string          `json:"display_name"`
	Avatar      json.RawMessage `json:"avatar"`
	Bio         string          `json:"bio"`
	IdentityKey json.RawMessage `json:"identity_key"`
	StatusText  string          `json:"status_text"`
	StatusEmoji string          `json:"status_emoji"`
	CreatedAt   string          `json:"created_at"`
}

type JoinUser struct {
	UserID  string  `json:"user_id"`
	Handle  string  `json:"handle"`
	Profile Profile `json:"profile"`
}

type JoinRequest struct {
	RequestID  string   `json:"request_id"`
	User       JoinUser `json:"user"`
	InviteCode *string  `json:"invite_code"`
	Message    *string  `json:"message"`
}

type JoinResponse struct {
	Status    string               `json:"status"`
	Community *CommunityDescriptor `json:"community,omitempty"`
	RequestID string               `json:"request_id,omitempty"`
}

type LeaveUser struct {
	UserID string `json:"user_id"`
	Handle string `json:"handle"`
}

type LeaveRequest struct {
	User LeaveUser `json:"user"`
}

type SubmitEventRequest struct {
	Type            string                `json:"type"`
	Actor           string                `json:"actor"`
	OriginEpoch     string                `json:"origin_epoch"`
	OriginSeq       uint64                `json:"origin_seq"`
	ChannelID       *string               `json:"channel_id,omitempty"`
	CreatedAt       string                `json:"created_at"`
	Payload         json.RawMessage       `json:"payload"`
	PayloadSHA256   string                `json:"payload_sha256"`
	OriginSignature event.Signature       `json:"origin_signature"`
	ActorSignature  *event.ActorSignature `json:"actor_signature,omitempty"`
}

type SubmitEventResponse struct {
	Event *event.Event `json:"event"`
}

type JoinStatusResponse struct {
	RequestID   string               `json:"request_id"`
	CommunityID string               `json:"community_id"`
	Status      string               `json:"status"`
	Community   *CommunityDescriptor `json:"community,omitempty"`
}

type AttachmentRegisterRequest struct {
	AttachmentID string `json:"attachment_id"`
	Actor        string `json:"actor"`
	Filename     string `json:"filename"`
	ContentType  string `json:"content_type"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
}

type InboxRequest struct {
	DeliveryID    string            `json:"delivery_id"`
	CommunityID   string            `json:"community_id,omitempty"`
	Events        []json.RawMessage `json:"events"`
	Notifications []json.RawMessage `json:"notifications"`
}

type Member struct {
	User struct {
		UserID  string  `json:"user_id"`
		Handle  string  `json:"handle"`
		Profile Profile `json:"profile"`
	} `json:"user"`
	Roles         []string `json:"roles"`
	HomeServer    string   `json:"home_server"`
	JoinedAt      string   `json:"joined_at"`
	TimedOutUntil *string  `json:"timed_out_until"`
}

// CommunityCheckpoint is a host-signed statement about the community log head.
type CommunityCheckpoint struct {
	Kind        string `json:"kind"`
	CommunityID string `json:"community_id"`
	Signer      string `json:"signer"`
	KeyID       string `json:"key_id"`
	Alg         string `json:"alg"`
	Seq         uint64 `json:"seq"`
	EventID     string `json:"event_id"`
	EventHash   string `json:"event_hash"`
	CreatedAt   string `json:"created_at"`
	Signature   string `json:"signature"`
}

type CheckpointResponse struct {
	Checkpoint CommunityCheckpoint `json:"checkpoint"`
}

type CheckpointsResponse struct {
	Checkpoints []CommunityCheckpoint `json:"checkpoints"`
}

type MembersResponse struct {
	Members []Member `json:"members"`
}

type EventsResponse struct {
	Events          []json.RawMessage `json:"events"`
	LatestSeq       uint64            `json:"latest_seq"`
	HistoryFloorSeq uint64            `json:"history_floor_seq"`
	HasMore         bool              `json:"has_more"`
}

type Stub struct {
	CommunityID string `json:"community_id"`
	Seq         uint64 `json:"seq"`
	Type        string `json:"type"`
}

// APIError represents a structured error returned by a federation endpoint.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

// MigrationAcceptRequest asks the target host to sign linoa.authority_accept.v1.
type MigrationAcceptRequest struct {
	FromHost          string `json:"from_host"`
	NewLocalpart      string `json:"new_localpart"`
	LastSeqBefore     uint64 `json:"last_seq_before"`
	LastEventIDBefore string `json:"last_event_id_before"`
}

type MigrationAcceptResponse struct {
	AcceptSignature event.Signature `json:"accept_signature"`
}

// CommunityExport is the linoa-community-export/1 transfer payload.
type CommunityExport struct {
	Format          string              `json:"format"`
	ExportedAt      string              `json:"exported_at"`
	Community       CommunityDescriptor `json:"community"`
	HistoryFloorSeq uint64              `json:"history_floor_seq"`
	LatestSeq       uint64              `json:"latest_seq"`
	Events          []json.RawMessage   `json:"events"`
	// Invites is an implementation extension so non-event-sourced invites survive migration.
	Invites []InviteExport `json:"invites,omitempty"`
}

type InviteExport struct {
	InviteID      string  `json:"invite_id"`
	Code          string  `json:"code"`
	CreatorHandle string  `json:"creator_handle"`
	MaxUses       *int64  `json:"max_uses"`
	Uses          int64   `json:"uses"`
	ExpiresAt     *string `json:"expires_at"`
	RevokedAt     *string `json:"revoked_at"`
	CreatedAt     string  `json:"created_at"`
}

type MigrationImportRequest struct {
	Export      CommunityExport `json:"export"`
	CommitEvent *event.Event    `json:"commit_event"`
}
