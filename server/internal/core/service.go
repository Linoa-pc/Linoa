package core

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/handle"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/store"
)

const (
	timeLayout      = "2006-01-02T15:04:05.000Z"
	maxMessageChars = 8000
	defaultPage     = 50
	maxPage         = 200
	eventsPageMax   = 500
)

// Publisher receives committed events and read-state changes for real-time delivery.
type Publisher interface {
	PublishEvent(communityID string, ev *event.Event)
	PublishReadState(userID, channelID string, seq uint64)
	// PublishVoice delivers a raw voice-signaling frame to local sessions of targetHandle.
	PublishVoice(targetHandle string, frame []byte)
	// PublishPresence delivers a presence frame to local sessions of the given user IDs.
	PublishPresence(userIDs []string, frame []byte)
	// OnlineUsers returns the set of locally connected user IDs.
	OnlineUsers() map[string]bool
}

// Service implements the domain logic of a single Linoa server.
type Service struct {
	st           *store.Store
	serverName   string
	keyID        string
	keyCreatedAt string
	mediaDir     string
	priv         ed25519.PrivateKey
	pub          ed25519.PublicKey
	fed          *federation.Client
	keyHistory   []descriptor.KeyRecord

	mu        sync.RWMutex
	publisher Publisher

	pushMu   sync.RWMutex
	pushWake func(context.Context, []string)

	voiceMu    sync.Mutex
	voiceRooms map[string]*voiceRoom

	checkpointSyncMu sync.Mutex

	identityMu    sync.Mutex
	identityCache map[string]cachedActorIdentity

	allowPrivateOutbound bool
	outboundClient       *http.Client
}

// New creates a Service using the server's signing key and media storage directory.
func New(st *store.Store, serverName, keyID string, priv ed25519.PrivateKey, keyCreatedAt, mediaDir string) (*Service, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("core: invalid server private key length")
	}
	allowPrivateOutbound := false
	if v := strings.TrimSpace(os.Getenv("LINOA_WEBHOOKS_ALLOW_PRIVATE")); v == "1" || strings.EqualFold(v, "true") {
		allowPrivateOutbound = true
	}
	return &Service{
		st:                   st,
		serverName:           serverName,
		keyID:                keyID,
		keyCreatedAt:         keyCreatedAt,
		mediaDir:             mediaDir,
		priv:                 priv,
		pub:                  priv.Public().(ed25519.PublicKey),
		fed:                  federation.NewClient(serverName, keyID, priv),
		voiceRooms:           map[string]*voiceRoom{},
		identityCache:        map[string]cachedActorIdentity{},
		allowPrivateOutbound: allowPrivateOutbound,
		outboundClient:       newOutboundWebhookHTTPClient(allowPrivateOutbound),
	}, nil
}

func (s *Service) Store() *store.Store { return s.st }
func (s *Service) ServerName() string  { return s.serverName }
func (s *Service) MediaDir() string    { return s.mediaDir }

// SetKeyHistory sets the full server signing-key history published in the descriptor.
func (s *Service) SetKeyHistory(records []descriptor.KeyRecord) {
	s.keyHistory = append([]descriptor.KeyRecord(nil), records...)
}

// SetPushWake registers a callback used to send content-free wake-up pushes.
func (s *Service) SetPushWake(fn func(context.Context, []string)) {
	s.pushMu.Lock()
	s.pushWake = fn
	s.pushMu.Unlock()
}

func (s *Service) wakeE2EEHandles(ctx context.Context, handles []string, sender string) {
	s.pushMu.RLock()
	fn := s.pushWake
	s.pushMu.RUnlock()
	if fn == nil {
		return
	}
	suffix := "@" + s.serverName
	seen := map[string]bool{}
	ids := make([]string, 0, len(handles))
	for _, h := range handles {
		if h == sender || !strings.HasSuffix(h, suffix) {
			continue
		}
		localpart := strings.TrimSuffix(h, suffix)
		u, err := s.st.GetUserByLocalpart(ctx, localpart)
		if err != nil || u.DeletedAt != nil || seen[u.UserID] {
			continue
		}
		seen[u.UserID] = true
		ids = append(ids, u.UserID)
	}
	if len(ids) == 0 {
		return
	}
	go func() {
		wctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		fn(wctx, ids)
	}()
}

// Federation exposes the signed S2S client (and descriptor cache) of this server.
func (s *Service) Federation() *federation.Client { return s.fed }

func (s *Service) isRemoteCommunity(c *store.Community) bool {
	return c != nil && c.AuthorityHost != "" && c.AuthorityHost != s.serverName
}

func (s *Service) communityHost(c *store.Community) string {
	if c != nil && c.AuthorityHost != "" {
		return c.AuthorityHost
	}
	return s.serverName
}

func (s *Service) communityHandle(c *store.Community) string {
	if c == nil {
		return ""
	}
	if s.isRemoteCommunity(c) {
		return c.Localpart // remote communities store the full handle in Localpart
	}
	return handle.Format(c.Localpart, s.serverName)
}

func (s *Service) requireHostCommunity(c *store.Community) error {
	if s.isRemoteCommunity(c) {
		return fmt.Errorf("%w: this action must be performed on the host server", ErrForbidden)
	}
	return nil
}

func (s *Service) communityAuthority(c *store.Community) AuthorityView {
	return AuthorityView{Mode: "host", Host: s.communityHost(c), Replicas: []string{}}
}

// SetPublisher sets the real-time event publisher (may be nil).
func (s *Service) SetPublisher(p Publisher) {
	s.mu.Lock()
	s.publisher = p
	s.mu.Unlock()
}

// BuildDescriptor signs a server descriptor reflecting the current server settings.
func (s *Service) BuildDescriptor(settings *store.ServerSettings) (*descriptor.Descriptor, error) {
	features := []string{"federation.host", "federation.participant", "e2ee.mls", "voice.webrtc", "oauth.pkce"}
	if settings.DirectoryEnabled {
		features = append(features, "discovery.directory")
	}
	scheme := federation.SchemeFor(s.serverName)
	wsScheme := federation.GatewaySchemeFor(s.serverName)
	desc := &descriptor.Descriptor{
		Server:      s.serverName,
		DisplayName: settings.DisplayName,
		Description: settings.Description,
		Software: &descriptor.Software{
			Name:    "linoa-server",
			Version: "0.3.0",
		},
		Protocol: descriptor.Protocol{
			Name:     "linoa",
			Versions: []string{"0.2"},
			Features: features,
		},
		Endpoints: descriptor.Endpoints{
			API:        scheme + "://" + s.serverName + "/api/v1",
			Federation: scheme + "://" + s.serverName + "/federation/v1",
			Gateway:    wsScheme + "://" + s.serverName + "/gateway/v1",
		},
		Registration: &descriptor.Registration{
			Mode:                      settings.RegistrationMode,
			EmailVerificationRequired: settings.EmailVerificationRequired,
			ProofOfWorkRequired:       settings.PowEnabled,
			ProofOfWorkDifficulty:     RegistrationPowDifficulty,
		},
		E2EE: &descriptor.E2EE{
			Protocol:     "mls",
			CipherSuites: []string{"MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519"},
		},
		Limits: &descriptor.Limits{
			MaxEventBytes:            65536,
			MaxMessageChars:          8000,
			MaxAttachmentsPerMessage: 10,
			MaxAttachmentBytes:       26214400,
			EventsPageMax:            500,
			GatewayReplayMax:         1000,
		},
		SetupRequired: !settings.SetupCompleted,
	}
	if len(s.keyHistory) > 0 {
		desc.Keys = append([]descriptor.KeyRecord(nil), s.keyHistory...)
	} else {
		desc.Keys = []descriptor.KeyRecord{{
			KeyID:     s.keyID,
			Alg:       signing.AlgEd25519,
			PublicKey: signing.PublicKeyToBase64(s.pub),
			Status:    descriptor.KeyStatusActive,
			CreatedAt: s.keyCreatedAt,
			ValidFrom: s.keyCreatedAt,
		}}
	}
	if err := descriptor.Sign(desc, s.keyID, s.priv); err != nil {
		return nil, err
	}
	return desc, nil
}

// ServerSettingsInput is a partial update of server settings.
type ServerSettingsInput struct {
	DisplayName               *string `json:"display_name"`
	Description               *string `json:"description"`
	RegistrationMode          *string `json:"registration_mode"`
	DirectoryEnabled          *bool   `json:"directory_enabled"`
	PowEnabled                *bool   `json:"pow_enabled"`
	EmailVerificationRequired *bool   `json:"email_verification_required"`
}

// RegistrationPowDifficulty is the number of leading zero bits required from
// registration proof-of-work challenges.
const RegistrationPowDifficulty = 18

// UpdateServerSettings validates and applies a settings change by a server admin.
// If completeSetup is true, the first-run setup is marked completed.
func (s *Service) UpdateServerSettings(ctx context.Context, actor *store.User, in ServerSettingsInput, completeSetup bool) (*store.ServerSettings, error) {
	if actor == nil || !actor.IsAdmin {
		return nil, ErrForbidden
	}
	cur, err := s.st.GetServerSettings(ctx)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	next := *cur
	if in.DisplayName != nil {
		name := strings.TrimSpace(*in.DisplayName)
		if n := utf8.RuneCountInString(name); n < 1 || n > 80 {
			return nil, fmt.Errorf("%w: display_name must be 1-80 characters", ErrInvalid)
		}
		next.DisplayName = name
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > 500 {
			return nil, fmt.Errorf("%w: description must be at most 500 characters", ErrInvalid)
		}
		next.Description = *in.Description
	}
	if in.RegistrationMode != nil {
		switch *in.RegistrationMode {
		case "open", "invite", "closed":
			next.RegistrationMode = *in.RegistrationMode
		default:
			return nil, fmt.Errorf("%w: registration_mode must be open, invite, or closed", ErrInvalid)
		}
	}
	if in.DirectoryEnabled != nil {
		next.DirectoryEnabled = *in.DirectoryEnabled
	}
	if in.PowEnabled != nil {
		next.PowEnabled = *in.PowEnabled
	}
	if in.EmailVerificationRequired != nil {
		next.EmailVerificationRequired = *in.EmailVerificationRequired
	}
	if completeSetup {
		next.SetupCompleted = true
	}
	next.UpdatedAt = nowStamp()
	if err := s.st.UpdateServerSettings(ctx, &next); err != nil {
		return nil, mapStoreErr(err)
	}
	return &next, nil
}

func (s *Service) publishEvent(communityID string, ev *event.Event) {
	if ev != nil && ev.Type == "message.created" && ev.ChannelID != nil {
		s.enqueueOutboundWebhooks(ev)
	}
	s.mu.RLock()
	p := s.publisher
	s.mu.RUnlock()
	if p != nil && ev != nil {
		p.PublishEvent(communityID, ev)
	}
}

func (s *Service) publishEvents(communityID string, evs []*event.Event) {
	for _, ev := range evs {
		s.publishEvent(communityID, ev)
	}
}

func (s *Service) publishReadState(userID, channelID string, seq uint64) {
	s.mu.RLock()
	p := s.publisher
	s.mu.RUnlock()
	if p != nil {
		p.PublishReadState(userID, channelID, seq)
	}
}

func nowStamp() string { return time.Now().UTC().Format(timeLayout) }

func (s *Service) userHandle(u *store.User) string {
	return u.Localpart + "@" + s.serverName
}

func mapStoreErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	return err
}

func nullableStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func decodeAvatar(raw *string) any {
	if raw == nil || *raw == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(*raw), &v); err != nil {
		return nil
	}
	return v
}

// ---- API views ----

type AuthorityView struct {
	Mode     string   `json:"mode"`
	Host     string   `json:"host"`
	Replicas []string `json:"replicas"`
}

type ChannelView struct {
	ChannelID       string                  `json:"channel_id"`
	Name            string                  `json:"name"`
	Topic           *string                 `json:"topic"`
	Category        *string                 `json:"category"`
	Position        int                     `json:"position"`
	Visibility      string                  `json:"visibility"`
	AllowedRoles    []string                `json:"allowed_roles"`
	Overrides       []store.ChannelOverride `json:"overrides"`
	SlowmodeSeconds int                     `json:"slowmode_seconds"`
}

type RoleView struct {
	RoleID      string   `json:"role_id"`
	Name        string   `json:"name"`
	Color       *string  `json:"color"`
	Position    int      `json:"position"`
	Permissions []string `json:"permissions"`
	Mentionable bool     `json:"mentionable"`
}

type ProfileView struct {
	DisplayName string `json:"display_name"`
	Avatar      any    `json:"avatar"`
	IsBot       bool   `json:"is_bot,omitempty"`
	Presence    string `json:"presence,omitempty"`
	StatusText  string `json:"status_text,omitempty"`
	StatusEmoji string `json:"status_emoji,omitempty"`
}

type UserBriefView struct {
	UserID  string      `json:"user_id"`
	Handle  string      `json:"handle"`
	Profile ProfileView `json:"profile"`
}

type MemberView struct {
	User          UserBriefView `json:"user"`
	Roles         []string      `json:"roles"`
	HomeServer    string        `json:"home_server"`
	JoinedAt      string        `json:"joined_at"`
	TimedOutUntil *string       `json:"timed_out_until"`
}

type CommunityView struct {
	CommunityID     string        `json:"community_id"`
	Handle          string        `json:"handle"`
	Name            string        `json:"name"`
	Description     string        `json:"description"`
	Icon            any           `json:"icon"`
	Visibility      string        `json:"visibility"`
	JoinPolicy      string        `json:"join_policy"`
	Owner           string        `json:"owner"`
	Authority       AuthorityView `json:"authority"`
	LatestSeq       uint64        `json:"latest_seq"`
	HistoryFloorSeq uint64        `json:"history_floor_seq"`
	MemberCount     int           `json:"member_count"`
	EveryoneRoleID  string        `json:"everyone_role_id"`
	Channels        []ChannelView `json:"channels"`
	Roles           []RoleView    `json:"roles"`
	Permissions     []string      `json:"permissions"`
	MigratedFrom    *string       `json:"migrated_from"`
	CreatedAt       string        `json:"created_at"`
}

type CommunitySummary struct {
	CommunityID      string        `json:"community_id"`
	Handle           string        `json:"handle"`
	Name             string        `json:"name"`
	Description      string        `json:"description,omitempty"`
	JoinPolicy       string        `json:"join_policy,omitempty"`
	Icon             any           `json:"icon"`
	Authority        AuthorityView `json:"authority"`
	MemberCount      int           `json:"member_count"`
	LatestSeq        uint64        `json:"latest_seq"`
	LocalLastApplied uint64        `json:"local_last_applied_seq"`
	IsRemote         bool          `json:"is_remote"`
}

type EventStub struct {
	CommunityID string `json:"community_id"`
	Seq         uint64 `json:"seq"`
	Type        string `json:"type"`
}

func channelView(ch *store.Channel) ChannelView {
	allowed := ch.AllowedRoles
	if allowed == nil {
		allowed = []string{}
	}
	overrides := ch.Overrides
	if overrides == nil {
		overrides = []store.ChannelOverride{}
	}
	return ChannelView{
		ChannelID: ch.ChannelID, Name: ch.Name, Topic: ch.Topic, Category: ch.Category,
		Position: ch.Position, Visibility: ch.Visibility, AllowedRoles: allowed, Overrides: overrides,
		SlowmodeSeconds: ch.SlowmodeSeconds,
	}
}

func roleView(r *store.Role) RoleView {
	perms := r.Permissions
	if perms == nil {
		perms = []string{}
	}
	return RoleView{
		RoleID: r.RoleID, Name: r.Name, Color: r.Color, Position: r.Position,
		Permissions: perms, Mentionable: r.Mentionable,
	}
}

func (s *Service) memberView(m *store.Member) MemberView {
	roles := m.Roles
	if roles == nil {
		roles = []string{}
	}
	presence := "offline"
	if serverPartOfHandle(m.UserHandle) == s.serverName {
		presence = effectivePresence(m.PresenceStatus, s.onlineUsers()[m.UserID])
	}
	return MemberView{
		User: UserBriefView{
			UserID: m.UserID,
			Handle: m.UserHandle,
			Profile: ProfileView{
				DisplayName: m.DisplayName, Avatar: decodeAvatar(m.AvatarJSON), IsBot: m.IsBot,
				Presence: presence, StatusText: m.StatusText, StatusEmoji: m.StatusEmoji,
			},
		},
		Roles: roles, HomeServer: s.serverName, JoinedAt: m.JoinedAt, TimedOutUntil: m.TimedOutUntil,
	}
}

func (s *Service) authority() AuthorityView {
	return AuthorityView{Mode: "host", Host: s.serverName, Replicas: []string{}}
}

func isContentEvent(ev *event.Event) bool {
	if ev == nil {
		return false
	}
	if len(ev.Type) >= 8 && ev.Type[:8] == "message." {
		return true
	}
	if len(ev.Type) >= 9 && ev.Type[:9] == "reaction." {
		return true
	}
	if len(ev.Type) >= 13 && ev.Type[:13] == "x-linoa-pins." {
		return true
	}
	return false
}

// ---- Context loaders ----

func (s *Service) loadCommunityMemberRoles(ctx context.Context, communityID string, user *store.User) (*store.Community, *store.Member, []*store.Role, error) {
	return s.loadCommunityMemberRolesByHandle(ctx, communityID, s.userHandle(user))
}

func (s *Service) loadCommunityMemberRolesByHandle(ctx context.Context, communityID, userHandle string) (*store.Community, *store.Member, []*store.Role, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, nil, nil, mapStoreErr(err)
	}
	roles, err := s.st.ListRoles(ctx, communityID)
	if err != nil {
		return nil, nil, nil, err
	}
	m, err := s.st.GetMember(ctx, communityID, userHandle)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return c, nil, roles, ErrNotMember
		}
		return nil, nil, nil, err
	}
	return c, m, roles, nil
}

func (s *Service) loadChannelContext(ctx context.Context, user *store.User, channelID string) (*store.Channel, *store.Community, *store.Member, []*store.Role, error) {
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return nil, nil, nil, nil, mapStoreErr(err)
	}
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, ch.CommunityID, user)
	if err != nil {
		return ch, c, m, roles, err
	}
	return ch, c, m, roles, nil
}

// IsMember reports whether user has an active membership in communityID.
func (s *Service) IsMember(ctx context.Context, communityID string, user *store.User) (bool, error) {
	if _, err := s.st.GetMember(ctx, communityID, s.userHandle(user)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// CanUserViewChannelByID reports whether the user can view the channel.
func (s *Service) CanUserViewChannelByID(ctx context.Context, user *store.User, channelID string) (bool, error) {
	_, c, m, roles, err := s.loadChannelContext(ctx, user, channelID)
	if err != nil {
		if errors.Is(err, ErrNotMember) {
			return false, nil
		}
		return false, err
	}
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return false, err
	}
	return canViewChannel(c, m, ch, roles), nil
}
