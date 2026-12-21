package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

type CreateOutgoingWebhookInput struct {
	Name      string `json:"name"`
	ChannelID string `json:"channel_id"`
	URL       string `json:"url"`
}

type OutgoingWebhookView struct {
	WebhookID   string `json:"webhook_id"`
	CommunityID string `json:"community_id"`
	ChannelID   string `json:"channel_id"`
	ChannelName string `json:"channel_name,omitempty"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   string `json:"created_at"`
	Secret      string `json:"secret,omitempty"`
}

func outgoingWebhookViewFromFederation(in *federation.OutgoingWebhookView) OutgoingWebhookView {
	if in == nil {
		return OutgoingWebhookView{}
	}
	return OutgoingWebhookView{
		WebhookID: in.WebhookID, CommunityID: in.CommunityID, ChannelID: in.ChannelID,
		ChannelName: in.ChannelName, Name: in.Name, URL: in.URL,
		CreatedBy: in.CreatedBy, CreatedAt: in.CreatedAt, Secret: in.Secret,
	}
}

func generateOutgoingWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_out_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func isLoopbackOutboundHost(host string) bool {
	h := strings.ToLower(host)
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "[::1]"
}

func normalizeOutgoingWebhookURL(raw string, allowPrivate bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", fmt.Errorf("%w: invalid webhook URL", ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: invalid webhook URL", ErrInvalid)
	}
	if u.Scheme == "https" {
		return u.String(), nil
	}
	if allowPrivate && u.Scheme == "http" && isLoopbackOutboundHost(u.Hostname()) {
		return u.String(), nil
	}
	return "", fmt.Errorf("%w: webhook URL must use https", ErrInvalid)
}

func isDisallowedOutboundIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return true
	}
	return false
}

func newOutboundWebhookHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			if allowPrivate {
				return nil
			}
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || isDisallowedOutboundIP(ip) {
				return fmt.Errorf("webhooks: destination address %s is not allowed", host)
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 6 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("webhooks: redirects are not allowed")
		},
	}
}

func (s *Service) outgoingWebhookView(w *store.OutboundWebhook, channelName, secret string) OutgoingWebhookView {
	return OutgoingWebhookView{
		WebhookID: w.WebhookID, CommunityID: w.CommunityID, ChannelID: w.ChannelID,
		ChannelName: channelName, Name: w.Name, URL: w.URL, CreatedBy: w.CreatedBy,
		CreatedAt: w.CreatedAt, Secret: secret,
	}
}

func (s *Service) createOutgoingWebhookForHandle(ctx context.Context, actorHandle, communityID string, in CreateOutgoingWebhookInput) (*OutgoingWebhookView, error) {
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
	webhookURL, err := normalizeOutgoingWebhookURL(in.URL, s.allowPrivateOutbound)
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
	secret, err := generateOutgoingWebhookSecret()
	if err != nil {
		return nil, err
	}
	w := &store.OutboundWebhook{
		WebhookID: ulid.New("owh"), CommunityID: c.CommunityID, ChannelID: ch.ChannelID,
		Name: name, URL: webhookURL, Secret: secret, CreatedBy: actorHandle, CreatedAt: nowStamp(),
	}
	if err := s.st.CreateOutboundWebhook(ctx, w); err != nil {
		return nil, mapStoreErr(err)
	}
	view := s.outgoingWebhookView(w, ch.Name, secret)
	return &view, nil
}

func (s *Service) CreateOutgoingWebhook(ctx context.Context, actor *store.User, communityID string, in CreateOutgoingWebhookInput) (*OutgoingWebhookView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		w, ferr := s.fed.CreateOutgoingWebhook(ctx, s.communityHost(c), communityID, federation.OutgoingWebhookCreateRequest{
			Actor: actorHandle, Name: in.Name, ChannelID: in.ChannelID, URL: in.URL,
		})
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		view := outgoingWebhookViewFromFederation(w)
		return &view, nil
	}
	return s.createOutgoingWebhookForHandle(ctx, actorHandle, communityID, in)
}

func (s *Service) listOutgoingWebhooksForHandle(ctx context.Context, actorHandle, communityID string) ([]OutgoingWebhookView, error) {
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
	list, err := s.st.ListOutboundWebhooks(ctx, communityID)
	if err != nil {
		return nil, err
	}
	out := make([]OutgoingWebhookView, 0, len(list))
	for _, w := range list {
		channelName := ""
		if ch, err := s.st.GetChannel(ctx, w.ChannelID); err == nil && ch.CommunityID == communityID {
			channelName = ch.Name
		}
		out = append(out, s.outgoingWebhookView(w, channelName, ""))
	}
	return out, nil
}

func (s *Service) ListOutgoingWebhooks(ctx context.Context, actor *store.User, communityID string) ([]OutgoingWebhookView, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		resp, ferr := s.fed.ListOutgoingWebhooks(ctx, s.communityHost(c), communityID, actorHandle)
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		out := make([]OutgoingWebhookView, 0, len(resp.Webhooks))
		for i := range resp.Webhooks {
			out = append(out, outgoingWebhookViewFromFederation(&resp.Webhooks[i]))
		}
		return out, nil
	}
	return s.listOutgoingWebhooksForHandle(ctx, actorHandle, communityID)
}

func (s *Service) deleteOutgoingWebhookForHandle(ctx context.Context, actorHandle, communityID, webhookID string) error {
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
	return mapStoreErr(s.st.RevokeOutboundWebhook(ctx, communityID, strings.TrimSpace(webhookID), nowStamp()))
}

func (s *Service) DeleteOutgoingWebhook(ctx context.Context, actor *store.User, communityID, webhookID string) error {
	if actor == nil {
		return ErrForbidden
	}
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return mapStoreErr(err)
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		return mapFederationError(s.fed.DeleteOutgoingWebhook(ctx, s.communityHost(c), communityID, webhookID, actorHandle))
	}
	return s.deleteOutgoingWebhookForHandle(ctx, actorHandle, communityID, webhookID)
}

func (s *Service) enqueueOutboundWebhooks(ev *event.Event) {
	if ev == nil || ev.Type != "message.created" || ev.ChannelID == nil {
		return
	}
	if strings.HasPrefix(ev.Actor, "wh_") || strings.HasPrefix(ev.Actor, "wh:") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hooks, err := s.st.ListOutboundWebhooksForChannel(ctx, ev.CommunityID, *ev.ChannelID)
	if err != nil || len(hooks) == 0 {
		return
	}
	now := nowStamp()
	for _, h := range hooks {
		_ = s.st.EnqueueOutboundDelivery(ctx, ulid.New("dlv"), h.WebhookID, ev.EventID, now)
	}
}

type outboundWebhookPayload struct {
	DeliveryID      string           `json:"delivery_id"`
	Type            string           `json:"type"`
	CommunityID     string           `json:"community_id"`
	CommunityHandle string           `json:"community_handle,omitempty"`
	CommunityName   string           `json:"community_name,omitempty"`
	ChannelID       string           `json:"channel_id"`
	ChannelName     string           `json:"channel_name,omitempty"`
	Event           *event.Event     `json:"event"`
	Message         *outboundMessage `json:"message,omitempty"`
}

type outboundMessage struct {
	EventID         string  `json:"event_id"`
	Seq             uint64  `json:"seq"`
	Actor           string  `json:"actor"`
	DisplayName     string  `json:"display_name,omitempty"`
	Content         string  `json:"content"`
	ReplyTo         *string `json:"reply_to,omitempty"`
	AttachmentCount int     `json:"attachment_count"`
	CreatedAt       string  `json:"created_at"`
}

// ProcessOutboundWebhooksOnce delivers due outgoing webhook events with retries.
func (s *Service) ProcessOutboundWebhooksOnce(ctx context.Context) error {
	now := nowStamp()
	due, err := s.st.ListDueOutboundDeliveries(ctx, now, 20)
	if err != nil {
		return err
	}
	client := s.outboundClient
	if client == nil {
		client = newOutboundWebhookHTTPClient(s.allowPrivateOutbound)
	}
	for _, d := range due {
		w, err := s.st.GetOutboundWebhook(ctx, d.WebhookID)
		if err != nil || w.RevokedAt != nil {
			_ = s.st.DeleteOutboundDelivery(ctx, d.DeliveryID)
			continue
		}
		ev, err := s.st.GetEvent(ctx, d.EventID)
		if err != nil {
			_ = s.st.DeleteOutboundDelivery(ctx, d.DeliveryID)
			continue
		}
		payload := outboundWebhookPayload{
			DeliveryID: d.DeliveryID, Type: ev.Type, CommunityID: ev.CommunityID,
			ChannelID: w.ChannelID, Event: ev,
		}
		if c, err := s.st.GetCommunity(ctx, ev.CommunityID); err == nil {
			payload.CommunityHandle = s.communityHandle(c)
			payload.CommunityName = c.Name
		}
		if ch, err := s.st.GetChannel(ctx, w.ChannelID); err == nil {
			payload.ChannelName = ch.Name
		}
		if ev.Type == "message.created" && ev.ChannelID != nil {
			var p struct {
				Content     string  `json:"content"`
				ReplyTo     *string `json:"reply_to"`
				Attachments []any   `json:"attachments"`
			}
			_ = json.Unmarshal(ev.Payload, &p)
			msg := &outboundMessage{
				EventID: ev.EventID, Seq: ev.Seq, Actor: ev.Actor, Content: p.Content,
				ReplyTo: p.ReplyTo, AttachmentCount: len(p.Attachments), CreatedAt: ev.CreatedAt,
			}
			if m, err := s.st.GetMember(ctx, ev.CommunityID, ev.Actor); err == nil {
				msg.DisplayName = m.DisplayName
			}
			payload.Message = msg
		}
		body, err := json.Marshal(payload)
		if err != nil {
			_ = s.st.DeleteOutboundDelivery(ctx, d.DeliveryID)
			continue
		}
		mac := hmac.New(sha256.New, []byte(w.Secret))
		_, _ = mac.Write(body)
		sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		delivered := false
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "Linoa-Webhook/0.2")
			req.Header.Set("X-Linoa-Delivery", d.DeliveryID)
			req.Header.Set("X-Linoa-Webhook", w.WebhookID)
			req.Header.Set("X-Linoa-Signature", sig)
			resp, rerr := client.Do(req)
			if rerr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					delivered = true
				}
			}
		}
		if delivered {
			_ = s.st.DeleteOutboundDelivery(ctx, d.DeliveryID)
			continue
		}
		attempts := d.Attempts + 1
		if attempts >= 5 {
			_ = s.st.DeleteOutboundDelivery(ctx, d.DeliveryID)
			continue
		}
		backoff := time.Duration(1<<uint(min(attempts, 6))) * time.Second
		next := time.Now().UTC().Add(backoff).Format(timeLayout)
		_ = s.st.RetryOutboundDelivery(ctx, d.DeliveryID, attempts, next)
	}
	return nil
}

// HostCreateOutgoingWebhook handles POST /federation/v1/communities/{id}/outgoing-webhooks.
func (s *Service) HostCreateOutgoingWebhook(ctx context.Context, caller, communityID string, req federation.OutgoingWebhookCreateRequest) (*OutgoingWebhookView, error) {
	if serverDomain(req.Actor) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.createOutgoingWebhookForHandle(ctx, req.Actor, communityID, CreateOutgoingWebhookInput{
		Name: req.Name, ChannelID: req.ChannelID, URL: req.URL,
	})
}

// HostListOutgoingWebhooks handles GET /federation/v1/communities/{id}/outgoing-webhooks.
func (s *Service) HostListOutgoingWebhooks(ctx context.Context, caller, communityID, actorHandle string) ([]OutgoingWebhookView, error) {
	if serverDomain(actorHandle) != caller {
		return nil, fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.listOutgoingWebhooksForHandle(ctx, actorHandle, communityID)
}

// HostDeleteOutgoingWebhook handles DELETE /federation/v1/communities/{id}/outgoing-webhooks/{webhook_id}.
func (s *Service) HostDeleteOutgoingWebhook(ctx context.Context, caller, communityID, webhookID, actorHandle string) error {
	if serverDomain(actorHandle) != caller {
		return fmt.Errorf("%w: caller must be the actor's home server", ErrForbidden)
	}
	return s.deleteOutgoingWebhookForHandle(ctx, actorHandle, communityID, webhookID)
}
