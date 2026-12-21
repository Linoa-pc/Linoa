package federation

import (
	"context"
	"net/http"
	"net/url"
)

// InviteView is the wire representation of a community invite.
type InviteView struct {
	InviteID      string  `json:"invite_id"`
	Code          string  `json:"code"`
	CommunityID   string  `json:"community_id"`
	CreatorHandle string  `json:"creator_handle"`
	MaxUses       *int64  `json:"max_uses"`
	Uses          int64   `json:"uses"`
	ExpiresAt     *string `json:"expires_at"`
	Revoked       bool    `json:"revoked"`
	CreatedAt     string  `json:"created_at"`
	URL           string  `json:"url"`
}

// InviteCreateRequest asks the host to create an invite on behalf of a remote member.
type InviteCreateRequest struct {
	Actor     string  `json:"actor"`
	MaxUses   *int64  `json:"max_uses"`
	ExpiresAt *string `json:"expires_at"`
}

// InviteCreateResponse wraps a newly created invite.
type InviteCreateResponse struct {
	Invite InviteView `json:"invite"`
}

// InviteListResponse lists invites for the host community.
type InviteListResponse struct {
	Invites []InviteView `json:"invites"`
}

// InviteResolveResponse is the host's answer to GET /federation/v1/invites/{code}.
type InviteResolveResponse struct {
	Community   CommunityDescriptor `json:"community"`
	InviteValid bool                `json:"invite_valid"`
}

// ResolveInvite resolves an invite code on its host server.
func (c *Client) ResolveInvite(ctx context.Context, host, code string) (*InviteResolveResponse, error) {
	var out InviteResolveResponse
	_, err := c.doJSON(ctx, host, http.MethodGet, "/invites/"+url.PathEscape(code), nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateInvite creates an invite on the host for a remote member.
func (c *Client) CreateInvite(ctx context.Context, host, communityID string, req InviteCreateRequest) (*InviteView, error) {
	var out InviteCreateResponse
	_, err := c.doJSON(ctx, host, http.MethodPost, "/communities/"+url.PathEscape(communityID)+"/invites", req, &out)
	if err != nil {
		return nil, err
	}
	return &out.Invite, nil
}

// ListInvites lists invites on the host for a remote member.
func (c *Client) ListInvites(ctx context.Context, host, communityID, actor string) (*InviteListResponse, error) {
	var out InviteListResponse
	path := "/communities/" + url.PathEscape(communityID) + "/invites?actor=" + url.QueryEscape(actor)
	_, err := c.doJSON(ctx, host, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	if out.Invites == nil {
		out.Invites = []InviteView{}
	}
	return &out, nil
}

// RevokeInvite revokes an invite on the host for a remote member.
func (c *Client) RevokeInvite(ctx context.Context, host, communityID, inviteID, actor string) error {
	path := "/communities/" + url.PathEscape(communityID) + "/invites/" + url.PathEscape(inviteID) + "?actor=" + url.QueryEscape(actor)
	_, err := c.doJSON(ctx, host, http.MethodDelete, path, nil, nil)
	return err
}
