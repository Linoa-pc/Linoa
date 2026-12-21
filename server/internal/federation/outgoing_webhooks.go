package federation

import (
	"context"
	"net/http"
	"net/url"
)

// OutgoingWebhookView is the wire representation of an outgoing webhook.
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

type OutgoingWebhookCreateRequest struct {
	Actor     string `json:"actor"`
	Name      string `json:"name"`
	ChannelID string `json:"channel_id"`
	URL       string `json:"url"`
}

type OutgoingWebhookCreateResponse struct {
	Webhook OutgoingWebhookView `json:"webhook"`
}

type OutgoingWebhookListResponse struct {
	Webhooks []OutgoingWebhookView `json:"webhooks"`
}

// CreateOutgoingWebhook creates an outgoing webhook on the host for a remote manager.
func (c *Client) CreateOutgoingWebhook(ctx context.Context, host, communityID string, req OutgoingWebhookCreateRequest) (*OutgoingWebhookView, error) {
	var out OutgoingWebhookCreateResponse
	path := "/communities/" + url.PathEscape(communityID) + "/outgoing-webhooks"
	_, err := c.doJSON(ctx, host, http.MethodPost, path, req, &out)
	if err != nil {
		return nil, err
	}
	return &out.Webhook, nil
}

// ListOutgoingWebhooks lists outgoing webhooks on the host for a remote manager.
func (c *Client) ListOutgoingWebhooks(ctx context.Context, host, communityID, actor string) (*OutgoingWebhookListResponse, error) {
	var out OutgoingWebhookListResponse
	path := "/communities/" + url.PathEscape(communityID) + "/outgoing-webhooks?actor=" + url.QueryEscape(actor)
	_, err := c.doJSON(ctx, host, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	if out.Webhooks == nil {
		out.Webhooks = []OutgoingWebhookView{}
	}
	return &out, nil
}

// DeleteOutgoingWebhook revokes an outgoing webhook on the host for a remote manager.
func (c *Client) DeleteOutgoingWebhook(ctx context.Context, host, communityID, webhookID, actor string) error {
	path := "/communities/" + url.PathEscape(communityID) + "/outgoing-webhooks/" + url.PathEscape(webhookID) + "?actor=" + url.QueryEscape(actor)
	_, err := c.doJSON(ctx, host, http.MethodDelete, path, nil, nil)
	return err
}
