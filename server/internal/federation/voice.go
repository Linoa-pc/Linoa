package federation

import (
	"context"
	"encoding/json"
	"net/http"
)

// VoiceParticipant is a participant in a channel voice room.
type VoiceParticipant struct {
	Handle string `json:"handle"`
	Video  bool   `json:"video"`
}

// VoiceJoinRequest asks a community's host to join a channel's voice room.
type VoiceJoinRequest struct {
	CommunityID string           `json:"community_id"`
	ChannelID   string           `json:"channel_id"`
	Participant VoiceParticipant `json:"participant"`
}

// VoiceJoinResponse lists the existing peers a joiner should connect to.
type VoiceJoinResponse struct {
	ChannelID string             `json:"channel_id"`
	Peers     []VoiceParticipant `json:"peers"`
}

// VoiceSignalRequest relays one opaque WebRTC signaling message to a peer.
type VoiceSignalRequest struct {
	CommunityID string          `json:"community_id"`
	ChannelID   string          `json:"channel_id"`
	From        string          `json:"from"`
	To          string          `json:"to"`
	Data        json.RawMessage `json:"data"`
}

// VoiceLeaveRequest removes a participant from a voice room.
type VoiceLeaveRequest struct {
	CommunityID string `json:"community_id"`
	ChannelID   string `json:"channel_id"`
	Handle      string `json:"handle"`
}

// VoiceEvent carries a pre-built gateway frame for a local target user.
type VoiceEvent struct {
	Target string          `json:"target"`
	Frame  json.RawMessage `json:"frame"`
}

// VoiceEventsRequest delivers host-originated voice frames to a participant home server.
type VoiceEventsRequest struct {
	CommunityID string       `json:"community_id"`
	ChannelID   string       `json:"channel_id"`
	Events      []VoiceEvent `json:"events"`
}

func (c *Client) VoiceJoin(ctx context.Context, host string, req VoiceJoinRequest) (*VoiceJoinResponse, error) {
	var out VoiceJoinResponse
	_, err := c.doJSON(ctx, host, http.MethodPost, "/voice/join", req, &out)
	if err != nil {
		return nil, err
	}
	if out.Peers == nil {
		out.Peers = []VoiceParticipant{}
	}
	return &out, nil
}

func (c *Client) VoiceSignal(ctx context.Context, host string, req VoiceSignalRequest) error {
	_, err := c.doJSON(ctx, host, http.MethodPost, "/voice/signal", req, nil)
	return err
}

func (c *Client) VoiceLeave(ctx context.Context, host string, req VoiceLeaveRequest) error {
	_, err := c.doJSON(ctx, host, http.MethodPost, "/voice/leave", req, nil)
	return err
}

func (c *Client) SendVoiceEvents(ctx context.Context, destination string, req VoiceEventsRequest) error {
	_, err := c.doJSON(ctx, destination, http.MethodPost, "/voice/events", req, nil)
	return err
}
