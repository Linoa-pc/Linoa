package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

type CreateWebhookInput struct {
	Name      string `json:"name"`
	ChannelID string `json:"channel_id"`
}

type WebhookView struct {
	WebhookID   string `json:"webhook_id"`
	CommunityID string `json:"community_id"`
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name,omitempty"`
	Name        string `json:"name"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   string `json:"created_at"`
	URL         string `json:"url,omitempty"`
	Token       string `json:"token,omitempty"`
}

type WebhookMeta struct {
	WebhookID string `json:"webhook_id"`
	Name      string `json:"name"`
}

func webhookViewFromFederation(in *federation.WebhookView) WebhookView {
	if in == nil {
		return WebhookView{}
	}
	return WebhookView{
		WebhookID: in.WebhookID, CommunityID: in.CommunityID, ChannelID: in.ChannelID,
		ChannelName: in.ChannelName, Name: in.Name, CreatedBy: in.CreatedBy,
		CreatedAt: in.CreatedAt, URL: in.URL, Token: in.Token,
	}
}

func generateWebhookToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func normalizeWebhookName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return "", fmt.Errorf("%w: webhook name must be 1-64 characters", ErrInvalid)
	}
	return name, nil
}

func (s *Service) webhookView(w *store.Webhook, channelName, token string) WebhookView {
	v := WebhookView{
		WebhookID: w.WebhookID, CommunityID: w.CommunityID, ChannelID: w.ChannelID,
		ChannelName: channelName, Name: w.Name, CreatedBy: w.CreatedBy, CreatedAt: w.CreatedAt,
	}
	if token != "" {
		scheme := "https"
		if federation.IsLocalDevServer(s.serverName) {
			scheme = "http"
		}
		v.Token = token
		v.URL = scheme + "://" + s.serverName + "/api/v1/webhooks/" + w.WebhookID + "/" + token
	}
	return v
}

func (s *Service) webhookActor(webhookID string) string {
	suffix := strings.TrimPrefix(webhookID, "whk_")
	if suffix == webhookID {
		suffix = webhookID
	}
	return "wh_" + strings.ToLower(suffix) + "@" + s.serverName
}

func (s *Service) createWebhookForHandle(ctx context.Context, actorHandle, communityID string, in CreateWebhookInput) (*WebhookView, error) {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return nil, err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return nil, err
	}
	if c.Frozen {
		return nil, ErrFrozen
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, fmt.Errorf("%w: missing permission manage_community", ErrForbidden)
	}
	name, err := normalizeWebhookName(in.Name)
	if err != nil {
		return nil, err
	}
	channelID := strings.TrimSpace(in.ChannelID)
	if channelID == "" {
		return nil, fmt.Errorf("%w: channel_id is required", ErrInvalid)
	}
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	if ch.CommunityID != c.CommunityID {
		return nil, ErrNotFound
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	token, err := generateWebhookToken()
	if err != nil {
		return nil, err
	}
	w := &store.Webhook{
		WebhookID: ulid.New("whk"), CommunityID: c.CommunityID, ChannelID: ch.ChannelID,
		Name: name, TokenHash: auth.HashToken(token), CreatedBy: actorHandle, CreatedAt: nowStamp(),
	}
	if err := s.st.CreateWebhook(ctx, w); err != nil {
		return nil, mapStoreErr(err)
	}
	view := s.webhookView(w, ch.Name, token)
	return &view, nil
}

func (s *Service) CreateWebhook(ctx context.Context, actor *store.User, communityID string, in CreateWebhookInput) (*WebhookView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		w, ferr := s.fed.CreateWebhook(ctx, s.communityHost(c), communityID, federation.WebhookCreateRequest{
			Actor: actorHandle, Name: in.Name, ChannelID: in.ChannelID,
		})
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		view := webhookViewFromFederation(w)
		return &view, nil
	}
	return s.createWebhookForHandle(ctx, actorHandle, communityID, in)
}

func (s *Service) listWebhooksForHandle(ctx context.Context, actorHandle, communityID string) ([]WebhookView, error) {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return nil, err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return nil, err
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return nil, fmt.Errorf("%w: missing permission manage_community", ErrForbidden)
	}
	list, err := s.st.ListWebhooks(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]WebhookView, 0, len(list))
	for _, w := range list {
		channelName := ""
		if ch, err := s.st.GetChannel(ctx, w.ChannelID); err == nil && ch.CommunityID == communityID {
			channelName = ch.Name
		}
		out = append(out, s.webhookView(w, channelName, ""))
	}
	return out, nil
}

func (s *Service) ListWebhooks(ctx context.Context, actor *store.User, communityID string) ([]WebhookView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		resp, ferr := s.fed.ListWebhooks(ctx, s.communityHost(c), communityID, actorHandle)
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		out := make([]WebhookView, 0, len(resp.Webhooks))
		for i := range resp.Webhooks {
			out = append(out, webhookViewFromFederation(&resp.Webhooks[i]))
		}
		return out, nil
	}
	return s.listWebhooksForHandle(ctx, actorHandle, communityID)
}

func (s *Service) deleteWebhookForHandle(ctx context.Context, actorHandle, communityID, webhookID string) error {
	c, m, roles, err := s.loadCommunityMemberRolesByHandle(ctx, communityID, actorHandle)
	if err != nil {
		return err
	}
	if err := s.requireHostCommunity(c); err != nil {
		return err
	}
	if c.Frozen {
		return ErrFrozen
	}
	if !hasPerm(communityPermissions(c, m, roles), "manage_community") {
		return fmt.Errorf("%w: missing permission manage_community", ErrForbidden)
	}
	return mapStoreErr(s.st.RevokeWebhook(ctx, communityID, strings.TrimSpace(webhookID), nowStamp()))
}

func (s *Service) DeleteWebhook(ctx context.Context, actor *store.User, communityID, webhookID string) error {
	if actor == nil {
		return ErrForbidden
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		return mapFederationError(s.fed.DeleteWebhook(ctx, s.communityHost(c), communityID, webhookID, actorHandle))
	}
	return s.deleteWebhookForHandle(ctx, actorHandle, communityID, webhookID)
}

// ExecuteWebhook posts a message into the webhook's channel without a user session.
func (s *Service) ExecuteWebhook(ctx context.Context, webhookID, token, content string) (*event.Event, error) {
	webhookID = strings.TrimSpace(webhookID)
	token = strings.TrimSpace(token)
	if webhookID == "" || token == "" {
		return nil, ErrWebhookInvalid
	}
	w, err := s.st.GetWebhookByTokenHash(ctx, auth.HashToken(token))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrWebhookInvalid
		}
		return nil, mapStoreErr(err)
	}
	if w.WebhookID != webhookID || w.RevokedAt != nil {
		return nil, ErrWebhookInvalid
	}
	c, err := s.st.GetCommunity(ctx, w.CommunityID)
	if err != nil {
		return nil, ErrWebhookInvalid
	}
	if s.isRemoteCommunity(c) {
		return nil, ErrWebhookInvalid
	}
	if c.Frozen {
		return nil, ErrFrozen
	}
	ch, err := s.st.GetChannel(ctx, w.ChannelID)
	if err != nil || ch.CommunityID != c.CommunityID {
		return nil, ErrNotFound
	}
	if err := validateMessageContent(content, false); err != nil {
		return nil, err
	}
	actor := s.webhookActor(w.WebhookID)
	payload := struct {
		Content         string           `json:"content"`
		ReplyTo         *string          `json:"reply_to"`
		Attachments     []AttachmentView `json:"attachments"`
		Mentions        []string         `json:"mentions"`
		MentionRoles    []string         `json:"mention_roles"`
		MentionEveryone bool             `json:"mention_everyone"`
		Webhook         *WebhookMeta     `json:"webhook,omitempty"`
	}{
		Content: content, ReplyTo: nil, Attachments: []AttachmentView{},
		Mentions: []string{}, MentionRoles: []string{}, MentionEveryone: false,
		Webhook: &WebhookMeta{WebhookID: w.WebhookID, Name: w.Name},
	}
	var ev *event.Event
	err = s.st.WithTx(ctx, func(tx *sql.Tx) error {
		var aerr error
		ev, aerr = s.appendEventTx(ctx, tx, c.CommunityID, "message.created", actor, &ch.ChannelID, payload, nowStamp())
		return aerr
	})
	if err != nil {
		return nil, err
	}
	s.publishEvent(c.CommunityID, ev)
	return ev, nil
}

// HostCreateWebhook handles POST /federation/v1/communities/{id}/webhooks.
func (s *Service) HostCreateWebhook(ctx context.Context, caller, communityID string, req federation.WebhookCreateRequest) (*WebhookView, error) {
	if serverDomain(req.Actor) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.createWebhookForHandle(ctx, req.Actor, communityID, CreateWebhookInput{Name: req.Name, ChannelID: req.ChannelID})
}

// HostListWebhooks handles GET /federation/v1/communities/{id}/webhooks.
func (s *Service) HostListWebhooks(ctx context.Context, caller, communityID, actorHandle string) ([]WebhookView, error) {
	if serverDomain(actorHandle) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.listWebhooksForHandle(ctx, actorHandle, communityID)
}

// HostDeleteWebhook handles DELETE /federation/v1/communities/{id}/webhooks/{webhook_id}.
func (s *Service) HostDeleteWebhook(ctx context.Context, caller, communityID, webhookID, actorHandle string) error {
	if serverDomain(actorHandle) != caller {
		return fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.deleteWebhookForHandle(ctx, actorHandle, communityID, webhookID)
}
