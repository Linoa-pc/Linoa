// Package api implements the Linoa Client API, WebFinger, and descriptor endpoints.
package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/store"
)

const (
	accessTokenTTL  = 15 * time.Minute
	refreshTokenTTL = 30 * 24 * time.Hour
	timeLayout      = "2006-01-02T15:04:05.000Z"
)

type Config struct {
	ServerName     string
	CORSOrigins    []string
	VAPIDPublicKey string
	TurnURLs       []string
	TurnSecret     string
	TurnTTL        int
	DataDir        string
	// Mailer sends plain-text verification messages. Nil disables email verification.
	Mailer func(to, subject, body string) error
}

type Server struct {
	cfg       Config
	svc       *core.Service
	store     *store.Store
	log       *slog.Logger
	handler   http.Handler
	startedAt time.Time

	powMu         sync.Mutex
	powChallenges map[string]powChallenge
}

type authInfo struct {
	user    *store.User
	device  *store.Device
	session *store.Session
	oauth   *oauthAuthContext
}

type authedHandler func(http.ResponseWriter, *http.Request, *authInfo)

// New constructs the HTTP API handler set.
func New(cfg Config, svc *core.Service, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, svc: svc, store: svc.Store(), log: log, startedAt: time.Now(), powChallenges: map[string]powChallenge{}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/linoa", s.handleDescriptor)
	mux.HandleFunc("GET /.well-known/webfinger", s.handleWebFinger)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/v1/discover/communities", s.handleDiscover)

	mux.HandleFunc("POST /api/v1/oauth/token", s.handleOAuthToken)
	mux.HandleFunc("POST /api/v1/oauth/revoke", s.handleOAuthRevoke)
	mux.HandleFunc("GET /api/v1/oauth/authorize", s.requireAuth(s.handleOAuthAuthorizeInfo))
	mux.HandleFunc("POST /api/v1/oauth/authorize", s.requireAuth(s.handleOAuthAuthorizeDecision))
	mux.HandleFunc("GET /api/v1/oauth/apps", s.requireAuth(s.handleOAuthListApps))
	mux.HandleFunc("POST /api/v1/oauth/apps", s.requireAuth(s.handleOAuthCreateApp))
	mux.HandleFunc("DELETE /api/v1/oauth/apps/{app_id}", s.requireAuth(s.handleOAuthDeleteApp))
	mux.HandleFunc("GET /api/v1/oauth/connected", s.requireAuth(s.handleOAuthConnectedList))
	mux.HandleFunc("DELETE /api/v1/oauth/connected/{token_id}", s.requireAuth(s.handleOAuthConnectedRevoke))

	mux.HandleFunc("POST /api/v1/auth/pow/challenge", s.handlePowChallenge)
	mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/v1/auth/verify-email", s.handleVerifyEmail)
	mux.HandleFunc("POST /api/v1/auth/verify-email/resend", s.handleResendVerifyEmail)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)
	mux.HandleFunc("POST /api/v1/auth/logout", s.requireAuth(s.handleLogout))
	mux.HandleFunc("POST /api/v1/auth/mfa/verify", s.handleMFAVerify)
	mux.HandleFunc("POST /api/v1/auth/recover", s.handleRecover)
	mux.HandleFunc("POST /api/v1/auth/password/change", s.requireAuth(s.handlePasswordChange))
	mux.HandleFunc("POST /api/v1/auth/recovery-codes", s.requireAuth(s.handleRotateRecoveryCodes))
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/setup", s.requireAuth(s.handleTOTPSetup))
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/enable", s.requireAuth(s.handleTOTPEnable))
	mux.HandleFunc("POST /api/v1/auth/mfa/totp/disable", s.requireAuth(s.handleTOTPDisable))

	mux.HandleFunc("GET /api/v1/users/@me", s.requireAuth(s.handleGetMe))
	mux.HandleFunc("GET /api/v1/users/@me/notification-prefs", s.requireAuth(s.handleGetNotificationPrefs))
	mux.HandleFunc("PUT /api/v1/users/@me/notification-prefs", s.requireAuth(s.handleSetNotificationPrefs))
	mux.HandleFunc("DELETE /api/v1/users/@me", s.requireAuth(s.handleDeleteMe))
	mux.HandleFunc("PATCH /api/v1/users/@me", s.requireAuth(s.handlePatchMe))
	mux.HandleFunc("GET /api/v1/users/{handle}", s.requireAuth(s.handleGetUser))

	mux.HandleFunc("GET /api/v1/devices", s.requireAuth(s.handleListDevices))
	mux.HandleFunc("DELETE /api/v1/devices/{device_id}", s.requireAuth(s.handleRevokeDevice))

	// Server administration / first-run setup
	mux.HandleFunc("GET /api/v1/server/audit-logs", s.requireAuth(s.handleListAuditLogs))
	mux.HandleFunc("GET /api/v1/server/metrics", s.requireAuth(s.handleGetServerMetrics))
	mux.HandleFunc("GET /api/v1/server/backup", s.requireAuth(s.handleGetServerBackup))
	mux.HandleFunc("GET /api/v1/server/equivocation", s.requireAuth(s.handleListServerEquivocation))
	mux.HandleFunc("POST /api/v1/server/checkpoints/sync", s.requireAuth(s.handleSyncServerCheckpoints))
	mux.HandleFunc("GET /api/v1/server/setup", s.requireAuth(s.handleGetServerSetup))
	mux.HandleFunc("POST /api/v1/server/setup", s.requireAuth(s.handleCompleteServerSetup))
	mux.HandleFunc("PATCH /api/v1/server/settings", s.requireAuth(s.handleUpdateServerSettings))
	mux.HandleFunc("GET /api/v1/server/users", s.requireAuth(s.handleListServerUsers))
	mux.HandleFunc("GET /api/v1/server/communities", s.requireAuth(s.handleListServerCommunities))
	mux.HandleFunc("GET /api/v1/server/communities/{community_id}/migration", s.requireAuth(s.handleGetCommunityMigration))
	mux.HandleFunc("POST /api/v1/server/communities/{community_id}/migrate", s.requireAuth(s.idempotent(s.handleMigrateCommunity)))
	mux.HandleFunc("POST /api/v1/server/communities/{community_id}/migration/retry", s.requireAuth(s.idempotent(s.handleRetryCommunityMigration)))
	mux.HandleFunc("GET /api/v1/server/blocks", s.requireAuth(s.handleListFederationBlocks))
	mux.HandleFunc("POST /api/v1/server/blocks", s.requireAuth(s.idempotent(s.handleCreateFederationBlock)))
	mux.HandleFunc("DELETE /api/v1/server/blocks/{server}", s.requireAuth(s.idempotent(s.handleDeleteFederationBlock)))
	mux.HandleFunc("GET /api/v1/push/key", s.requireAuth(s.handlePushKey))
	mux.HandleFunc("GET /api/v1/push/subscriptions", s.requireAuth(s.handleListPushSubscriptions))
	mux.HandleFunc("POST /api/v1/push/subscriptions", s.requireAuth(s.handleCreatePushSubscription))
	mux.HandleFunc("DELETE /api/v1/push/subscriptions/{subscription_id}", s.requireAuth(s.handleDeletePushSubscription))
	mux.HandleFunc("GET /api/v1/server/invites", s.requireAuth(s.handleListServerInvites))
	mux.HandleFunc("POST /api/v1/server/invites", s.requireAuth(s.idempotent(s.handleCreateServerInvite)))
	mux.HandleFunc("DELETE /api/v1/server/invites/{invite_id}", s.requireAuth(s.idempotent(s.handleRevokeServerInvite)))
	mux.HandleFunc("GET /api/v1/server/bots", s.requireAuth(s.handleListServerBots))
	mux.HandleFunc("POST /api/v1/server/bots", s.requireAuth(s.idempotent(s.handleCreateServerBot)))
	mux.HandleFunc("DELETE /api/v1/server/bots/{user_id}", s.requireAuth(s.idempotent(s.handleDeleteServerBot)))
	mux.HandleFunc("GET /api/v1/bots/@me/commands", s.requireAuth(s.handleListOwnBotCommands))
	mux.HandleFunc("PUT /api/v1/bots/@me/commands/{name}", s.requireAuth(s.idempotent(s.handleRegisterBotCommand)))
	mux.HandleFunc("DELETE /api/v1/bots/@me/commands/{name}", s.requireAuth(s.idempotent(s.handleDeleteOwnBotCommand)))

	// Communities
	mux.HandleFunc("POST /api/v1/communities", s.requireAuth(s.idempotent(s.handleCreateCommunity)))
	mux.HandleFunc("GET /api/v1/communities", s.requireAuth(s.handleListCommunities))
	mux.HandleFunc("GET /api/v1/communities/resolve", s.requireAuth(s.handleResolveCommunity))
	mux.HandleFunc("GET /api/v1/communities/{community_id}", s.requireAuth(s.handleGetCommunity))
	mux.HandleFunc("PATCH /api/v1/communities/{community_id}", s.requireAuth(s.idempotent(s.handleUpdateCommunity)))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/transfer-ownership", s.requireAuth(s.idempotent(s.handleTransferOwnership)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}", s.requireAuth(s.idempotent(s.handleDeleteCommunity)))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/icon", s.requireAuth(s.handleGetCommunityIcon))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/join", s.requireAuth(s.idempotent(s.handleJoinCommunity)))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/leave", s.requireAuth(s.idempotent(s.handleLeaveCommunity)))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/events", s.requireAuth(s.handleCommunityEvents))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/pins", s.requireAuth(s.handleListPins))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/commands", s.requireAuth(s.handleListCommunityBotCommands))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/checkpoint", s.requireAuth(s.handleGetCommunityCheckpoint))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/equivocation", s.requireAuth(s.handleListCommunityEquivocation))
	mux.HandleFunc("GET /api/v1/join-requests/{request_id}", s.requireAuth(s.handleGetJoinRequest))
	mux.HandleFunc("POST /api/v1/invites/resolve", s.requireAuth(s.handleResolveInvite))

	// Invites
	mux.HandleFunc("GET /api/v1/communities/{community_id}/invites", s.requireAuth(s.handleListInvites))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/invites", s.requireAuth(s.idempotent(s.handleCreateInvite)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/invites/{invite_id}", s.requireAuth(s.idempotent(s.handleRevokeInvite)))

	// Join requests (moderation)
	mux.HandleFunc("GET /api/v1/communities/{community_id}/join-requests", s.requireAuth(s.handleListJoinRequests))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/join-requests/{request_id}/approve", s.requireAuth(s.idempotent(s.handleApproveJoinRequest)))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/join-requests/{request_id}/deny", s.requireAuth(s.idempotent(s.handleDenyJoinRequest)))

	// Members
	mux.HandleFunc("GET /api/v1/communities/{community_id}/members", s.requireAuth(s.handleListMembers))
	mux.HandleFunc("PATCH /api/v1/communities/{community_id}/members/{handle}", s.requireAuth(s.idempotent(s.handleUpdateMemberRoles)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/members/{handle}", s.requireAuth(s.idempotent(s.handleKickMember)))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/members/{handle}/timeout", s.requireAuth(s.idempotent(s.handleTimeoutMember)))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/bans", s.requireAuth(s.handleListBans))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/bans", s.requireAuth(s.idempotent(s.handleBanMember)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/bans/{handle}", s.requireAuth(s.idempotent(s.handleUnbanMember)))

	// Roles
	mux.HandleFunc("GET /api/v1/communities/{community_id}/roles", s.requireAuth(s.handleListRoles))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/roles", s.requireAuth(s.idempotent(s.handleCreateRole)))
	mux.HandleFunc("PATCH /api/v1/communities/{community_id}/roles/{role_id}", s.requireAuth(s.idempotent(s.handleUpdateRole)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/roles/{role_id}", s.requireAuth(s.idempotent(s.handleDeleteRole)))

	// Custom emoji and stickers
	mux.HandleFunc("GET /api/v1/communities/{community_id}/assets", s.requireAuth(s.handleListCommunityAssets))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/assets", s.requireAuth(s.idempotent(s.handleCreateCommunityAsset)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/assets/{asset_id}", s.requireAuth(s.idempotent(s.handleDeleteCommunityAsset)))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/assets/{asset_id}/image", s.requireAuth(s.handleGetCommunityAssetImage))

	// Channels and messages
	mux.HandleFunc("POST /api/v1/communities/{community_id}/channels", s.requireAuth(s.idempotent(s.handleCreateChannel)))
	mux.HandleFunc("PATCH /api/v1/channels/{channel_id}", s.requireAuth(s.idempotent(s.handleUpdateChannel)))
	mux.HandleFunc("DELETE /api/v1/channels/{channel_id}", s.requireAuth(s.idempotent(s.handleDeleteChannel)))
	mux.HandleFunc("GET /api/v1/channels/{channel_id}/messages", s.requireAuth(s.handleListMessages))
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/messages", s.requireAuth(s.idempotent(s.handleSendMessage)))
	mux.HandleFunc("POST /api/v1/channels/{channel_id}/scheduled-messages", s.requireAuth(s.idempotent(s.handleScheduleMessage)))
	mux.HandleFunc("GET /api/v1/scheduled-messages", s.requireAuth(s.handleListScheduledMessages))
	mux.HandleFunc("DELETE /api/v1/scheduled-messages/{schedule_id}", s.requireAuth(s.handleCancelScheduledMessage))
	mux.HandleFunc("GET /api/v1/messages/{event_id}/history", s.requireAuth(s.handleMessageHistory))
	mux.HandleFunc("PATCH /api/v1/messages/{event_id}", s.requireAuth(s.idempotent(s.handleEditMessage)))
	mux.HandleFunc("DELETE /api/v1/messages/{event_id}", s.requireAuth(s.idempotent(s.handleDeleteMessage)))
	mux.HandleFunc("GET /api/v1/messages/{event_id}/thread", s.requireAuth(s.handleGetThread))
	mux.HandleFunc("PUT /api/v1/messages/{event_id}/pin", s.requireAuth(s.idempotent(s.handlePinMessage)))
	mux.HandleFunc("DELETE /api/v1/messages/{event_id}/pin", s.requireAuth(s.idempotent(s.handleUnpinMessage)))
	mux.HandleFunc("PUT /api/v1/messages/{event_id}/reactions/{emoji}", s.requireAuth(s.idempotent(s.handleAddReaction)))
	mux.HandleFunc("DELETE /api/v1/messages/{event_id}/reactions/{emoji}", s.requireAuth(s.idempotent(s.handleRemoveReaction)))
	mux.HandleFunc("PUT /api/v1/channels/{channel_id}/read", s.requireAuth(s.handleSetReadState))
	mux.HandleFunc("GET /api/v1/read-states", s.requireAuth(s.handleListReadStates))
	mux.HandleFunc("GET /api/v1/search", s.requireAuth(s.handleSearchMessages))
	mux.HandleFunc("GET /api/v1/bookmarks", s.requireAuth(s.handleListBookmarks))
	mux.HandleFunc("PUT /api/v1/messages/{event_id}/bookmark", s.requireAuth(s.handleAddBookmark))
	mux.HandleFunc("DELETE /api/v1/messages/{event_id}/bookmark", s.requireAuth(s.handleRemoveBookmark))
	mux.HandleFunc("POST /api/v1/messages/{event_id}/report", s.requireAuth(s.idempotent(s.handleReportMessage)))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/reports", s.requireAuth(s.handleListReports))
	mux.HandleFunc("PATCH /api/v1/communities/{community_id}/reports/{report_id}", s.requireAuth(s.idempotent(s.handleUpdateReport)))
	mux.HandleFunc("GET /api/v1/communities/{community_id}/webhooks", s.requireAuth(s.handleListWebhooks))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/webhooks", s.requireAuth(s.idempotent(s.handleCreateWebhook)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/webhooks/{webhook_id}", s.requireAuth(s.idempotent(s.handleDeleteWebhook)))
	mux.HandleFunc("POST /api/v1/webhooks/{webhook_id}/{token}", s.handleExecuteWebhook)
	mux.HandleFunc("GET /api/v1/communities/{community_id}/outgoing-webhooks", s.requireAuth(s.handleListOutgoingWebhooks))
	mux.HandleFunc("POST /api/v1/communities/{community_id}/outgoing-webhooks", s.requireAuth(s.idempotent(s.handleCreateOutgoingWebhook)))
	mux.HandleFunc("DELETE /api/v1/communities/{community_id}/outgoing-webhooks/{webhook_id}", s.requireAuth(s.idempotent(s.handleDeleteOutgoingWebhook)))

	// E2EE (MLS relay profile)
	mux.HandleFunc("PUT /api/v1/users/@me/identity-key", s.requireAuth(s.handlePutIdentityKey))
	mux.HandleFunc("DELETE /api/v1/users/@me/identity-key", s.requireAuth(s.handleDeleteIdentityKey))
	mux.HandleFunc("PUT /api/v1/devices/{device_id}/key", s.requireAuth(s.handlePutDeviceKey))
	mux.HandleFunc("PUT /api/v1/devices/{device_id}/certificate", s.requireAuth(s.handlePutDeviceCertificate))
	mux.HandleFunc("PUT /api/v1/devices/{device_id}/key-packages", s.requireAuth(s.handlePutKeyPackages))
	mux.HandleFunc("GET /api/v1/e2ee/users/{handle}", s.requireAuth(s.handleGetE2EEUser))
	mux.HandleFunc("POST /api/v1/e2ee/users/{handle}/key-packages/claim", s.requireAuth(s.handleClaimKeyPackages))
	mux.HandleFunc("GET /api/v1/e2ee/backup/info", s.requireAuth(s.handleGetE2EEBackupInfo))
	mux.HandleFunc("GET /api/v1/e2ee/backup", s.requireAuth(s.handleGetE2EEBackup))
	mux.HandleFunc("PUT /api/v1/e2ee/backup", s.requireAuth(s.handlePutE2EEBackup))
	mux.HandleFunc("DELETE /api/v1/e2ee/backup", s.requireAuth(s.handleDeleteE2EEBackup))
	mux.HandleFunc("POST /api/v1/e2ee/attachments", s.requireAuth(s.handleCreateE2EEAttachment))
	mux.HandleFunc("PUT /api/v1/e2ee/attachments/{attachment_id}/content", s.requireAuth(s.handleUploadE2EEAttachmentContent))
	mux.HandleFunc("GET /api/v1/e2ee/attachments/{attachment_id}", s.requireAuth(s.handleGetE2EEAttachment))
	mux.HandleFunc("POST /api/v1/e2ee/envelopes", s.requireAuth(s.idempotent(s.handleSendEnvelope)))
	mux.HandleFunc("GET /api/v1/e2ee/envelopes", s.requireAuth(s.handlePullEnvelopes))
	mux.HandleFunc("POST /api/v1/e2ee/envelopes/ack", s.requireAuth(s.handleAckEnvelopes))
	mux.HandleFunc("GET /api/v1/e2ee/requests", s.requireAuth(s.handleListDMRequests))
	mux.HandleFunc("POST /api/v1/e2ee/requests/{handle}/accept", s.requireAuth(s.handleAcceptDMRequest))
	mux.HandleFunc("POST /api/v1/e2ee/requests/{handle}/reject", s.requireAuth(s.handleRejectDMRequest))
	mux.HandleFunc("POST /api/v1/e2ee/peers/{handle}/block", s.requireAuth(s.handleBlockPeer))
	mux.HandleFunc("DELETE /api/v1/e2ee/peers/{handle}/block", s.requireAuth(s.handleUnblockPeer))

	// Attachments and media
	mux.HandleFunc("POST /api/v1/attachments", s.requireAuth(s.handleCreateAttachment))
	mux.HandleFunc("PUT /api/v1/attachments/{attachment_id}/content", s.requireAuth(s.handleUploadAttachmentContent))
	mux.HandleFunc("GET /api/v1/attachments/{attachment_id}", s.requireAuth(s.handleGetAttachment))
	mux.HandleFunc("GET /api/v1/users/{handle}/avatar", s.requireAuth(s.handleGetUserAvatar))

	mux.HandleFunc("GET /api/v1/voice/ice-servers", s.requireAuth(s.handleVoiceIceServers))

	// Federation (server-to-server, signed requests). A manual dispatcher avoids
	// ServeMux conflicts between /communities/by-handle/{localpart} and
	// /communities/{community_id}/events.
	mux.HandleFunc("/federation/v1/", s.serveFederation)

	mux.HandleFunc("/", s.handleNotFound)
	s.handler = withCORS(mux, cfg.CORSOrigins)
	return s
}

func withCORS(next http.Handler, allowed []string) http.Handler {
	if len(allowed) == 0 {
		allowed = []string{"*"}
	}
	allowAll := false
	set := map[string]bool{}
	for _, o := range allowed {
		if o == "*" {
			allowAll = true
		}
		set[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && (allowAll || set[origin]) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Linoa-Idempotency-Key, Linoa-Version")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(header, "Bearer ")
		token = strings.TrimSpace(token)
		if !ok || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
			return
		}
		hash := auth.HashToken(token)
		sess, sessErr := s.store.GetSessionByAccessHash(r.Context(), hash)
		if sessErr == nil && sess.RevokedAt == nil && !isExpired(sess.AccessExpiresAt) {
			dev, err := s.store.GetDevice(r.Context(), sess.DeviceID)
			if err != nil || dev.RevokedAt != nil || dev.UserID != sess.UserID {
				writeError(w, http.StatusUnauthorized, "unauthorized", "device revoked")
				return
			}
			usr, err := s.store.GetUserByID(r.Context(), sess.UserID)
			if err != nil || usr.DeletedAt != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized", "account not found")
				return
			}
			next(w, r, &authInfo{user: usr, device: dev, session: sess})
			return
		}
		// Fall back to a third-party OAuth access token.
		ot, err := s.store.GetOAuthTokenByAccessHash(r.Context(), hash)
		if err != nil || ot.RevokedAt != nil || isExpired(ot.AccessExpiresAt) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired access token")
			return
		}
		app, err := s.store.GetOAuthApp(r.Context(), ot.AppID)
		if err != nil || app.RevokedAt != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "application revoked")
			return
		}
		dev, err := s.store.GetDevice(r.Context(), ot.DeviceID)
		if err != nil || dev.RevokedAt != nil || dev.UserID != ot.UserID {
			writeError(w, http.StatusUnauthorized, "unauthorized", "device revoked")
			return
		}
		usr, err := s.store.GetUserByID(r.Context(), ot.UserID)
		if err != nil || usr.DeletedAt != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "account not found")
			return
		}
		scopes := oauthScopeSet(ot.Scope)
		if !oauthAllows(r.Method, r.URL.Path, scopes) {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
			writeError(w, http.StatusForbidden, "insufficient_scope", "OAuth token scope does not allow this endpoint")
			return
		}
		_ = s.store.TouchOAuthToken(r.Context(), ot.TokenID, formatTime(time.Now()))
		next(w, r, &authInfo{
			user:   usr,
			device: dev,
			oauth:  &oauthAuthContext{Token: ot, App: app, Scopes: scopes},
		})
	}
}

func (s *Server) writeCoreError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	switch {
	case errors.Is(err, core.ErrInvalid):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, core.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, core.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, core.ErrNotMember):
		status, code = http.StatusForbidden, "not_member"
	case errors.Is(err, core.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.Is(err, core.ErrTimedOut):
		status, code = http.StatusForbidden, "timed_out"
	case errors.Is(err, core.ErrOwnerCannotLeave):
		status, code = http.StatusConflict, "owner_cannot_leave"
	case errors.Is(err, core.ErrInviteRequired):
		status, code = http.StatusForbidden, "invite_required"
	case errors.Is(err, core.ErrInviteInvalid):
		status, code = http.StatusForbidden, "invite_invalid"
	case errors.Is(err, core.ErrBanned):
		status, code = http.StatusForbidden, "user_banned"
	case errors.Is(err, core.ErrOriginSeqConflict):
		status, code = http.StatusConflict, "origin_seq_conflict"
	case errors.Is(err, core.ErrHostUnavailable):
		status, code = http.StatusServiceUnavailable, "host_unavailable"
	case errors.Is(err, core.ErrRateLimited):
		status, code = http.StatusTooManyRequests, "rate_limited"
	case errors.Is(err, core.ErrKeyPackagesUnavailable):
		status, code = http.StatusNotFound, "key_packages_unavailable"
	case errors.Is(err, core.ErrDMBlocked):
		status, code = http.StatusForbidden, "dm_blocked"
	case errors.Is(err, core.ErrServerBlocked):
		status, code = http.StatusForbidden, "server_blocked"
	case errors.Is(err, core.ErrFrozen):
		status, code = http.StatusConflict, "community_frozen"
	case errors.Is(err, core.ErrMoved):
		status, code = http.StatusMovedPermanently, "moved"
	case errors.Is(err, core.ErrWebhookInvalid):
		status, code = http.StatusUnauthorized, "invalid_webhook"
	default:
		s.log.Error("internal error", "err", err)
		writeError(w, status, code, "internal server error")
		return
	}
	writeError(w, status, code, err.Error())
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func isExpired(rfc3339 string) bool {
	t, err := time.Parse(time.RFC3339Nano, rfc3339)
	if err != nil {
		return true
	}
	return !time.Now().Before(t)
}
