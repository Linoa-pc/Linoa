package federation

import (
	"context"
	"net/http"
	"net/url"
)

// WebhookView is the wire representation of an incoming webhook.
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

// WebhookCreateRequest asks the host to create an incoming webhook.
type WebhookCreateRequest struct {
	Actor     string `json:"actor"`
	Name      string `json:"name"`
	ChannelID string `json:"channel_id"`
}

type WebhookCreateResponse struct {
	Webhook WebhookView `json:"webhook"`
}

type WebhookListResponse struct {
	Webhooks []WebhookView `json:"webhooks"`
}

// CreateWebhook creates an incoming webhook on the host for a remote manager.
func (c *Client) CreateWebhook(ctx context.Context, host, communityID string, req WebhookCreateRequest) (*WebhookView, error) {
	var out WebhookCreateResponse
	path := "/communities/" + url.PathEscape(communityID) + "/webhooks"
	_, err := c.doJSON(ctx, host, http.MethodPost, path, req, &out)
	if err != nil {
		return nil, err
	}
	return &out.Webhook, nil
}

// ListWebhooks lists incoming webhooks on the host for a remote manager.
func (c *Client) ListWebhooks(ctx context.Context, host, communityID, actor string) (*WebhookListResponse, error) {
	var out WebhookListResponse
	path := "/communities/" + url.PathEscape(communityID) + "/webhooks?actor=" + url.QueryEscape(actor)
	_, err := c.doJSON(ctx, host, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	if out.Webhooks == nil {
		out.Webhooks = []WebhookView{}
	}
	return &out, nil
}

// DeleteWebhook revokes an incoming webhook on the host for a remote manager.
func (c *Client) DeleteWebhook(ctx context.Context, host, communityID, webhookID, actor string) error {
	path := "/communities/" + url.PathEscape(communityID) + "/webhooks/" + url.PathEscape(webhookID) + "?actor=" + url.QueryEscape(actor)
	_, err := c.doJSON(ctx, host, http.MethodDelete, path, nil, nil)
	return err
}
