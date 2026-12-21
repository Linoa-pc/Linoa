package federation

import (
	"context"
	"net/http"
	"net/url"
)

// ReportMessageView is the message snapshot embedded in a moderation report.
type ReportMessageView struct {
	EventID          string `json:"event_id"`
	ChannelID        string `json:"channel_id"`
	ChannelName      string `json:"channel_name"`
	Actor            string `json:"actor"`
	ActorDisplayName string `json:"actor_display_name"`
	Content          string `json:"content"`
	Redacted         bool   `json:"redacted"`
	AttachmentCount  int    `json:"attachment_count"`
	CreatedAt        string `json:"created_at"`
}

// ReportView is the wire representation of a moderation report.
type ReportView struct {
	ReportID            string             `json:"report_id"`
	CommunityID         string             `json:"community_id"`
	ChannelID           string             `json:"channel_id"`
	MessageEventID      string             `json:"message_event_id"`
	Reporter            string             `json:"reporter"`
	ReporterDisplayName string             `json:"reporter_display_name"`
	Reason              string             `json:"reason"`
	Status              string             `json:"status"`
	CreatedAt           string             `json:"created_at"`
	ResolvedBy          *string            `json:"resolved_by,omitempty"`
	ResolvedAt          *string            `json:"resolved_at,omitempty"`
	ResolutionNote      *string            `json:"resolution_note,omitempty"`
	Message             *ReportMessageView `json:"message,omitempty"`
}

// ReportCreateRequest asks the host to file a report on behalf of a member.
type ReportCreateRequest struct {
	Actor          string `json:"actor"`
	MessageEventID string `json:"message_event_id"`
	ChannelID      string `json:"channel_id,omitempty"`
	Reason         string `json:"reason"`
}

// ReportCreateResponse wraps a filed report.
type ReportCreateResponse struct {
	Report  ReportView `json:"report"`
	Created bool       `json:"created"`
}

// ReportListResponse lists reports for the host community.
type ReportListResponse struct {
	Reports []ReportView `json:"reports"`
}

// ReportUpdateRequest changes a report's moderation status.
type ReportUpdateRequest struct {
	Actor  string  `json:"actor"`
	Status string  `json:"status"`
	Note   *string `json:"note,omitempty"`
}

// ReportUpdateResponse wraps the updated report.
type ReportUpdateResponse struct {
	Report ReportView `json:"report"`
}

// CreateReport files a moderation report on the host for a remote member.
func (c *Client) CreateReport(ctx context.Context, host, communityID string, req ReportCreateRequest) (*ReportCreateResponse, error) {
	var out ReportCreateResponse
	path := "/communities/" + url.PathEscape(communityID) + "/reports"
	_, err := c.doJSON(ctx, host, http.MethodPost, path, req, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListReports lists moderation reports on the host for a remote moderator.
func (c *Client) ListReports(ctx context.Context, host, communityID, actor, status string) (*ReportListResponse, error) {
	var out ReportListResponse
	path := "/communities/" + url.PathEscape(communityID) + "/reports?actor=" + url.QueryEscape(actor) + "&status=" + url.QueryEscape(status)
	_, err := c.doJSON(ctx, host, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	if out.Reports == nil {
		out.Reports = []ReportView{}
	}
	return &out, nil
}

// UpdateReport resolves, dismisses, or reopens a report on the host.
func (c *Client) UpdateReport(ctx context.Context, host, communityID, reportID string, req ReportUpdateRequest) (*ReportView, error) {
	var out ReportUpdateResponse
	path := "/communities/" + url.PathEscape(communityID) + "/reports/" + url.PathEscape(reportID)
	_, err := c.doJSON(ctx, host, http.MethodPatch, path, req, &out)
	if err != nil {
		return nil, err
	}
	return &out.Report, nil
}
