package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/federation"
	"github.com/studio-nosa/linoa/server/internal/store"
)

const maxVoiceSignalBytes = 65536

type voiceRoomEntry struct {
	Handle     string
	HomeServer string
	Video      bool
}

type voiceRoom struct {
	CommunityID  string
	ChannelID    string
	Participants map[string]*voiceRoomEntry
}

// VoicePeer is a participant in a voice room as seen by clients.
type VoicePeer struct {
	Handle string `json:"handle"`
	Video  bool   `json:"video"`
}

// VoiceJoinResult is returned to a client joining a voice room.
type VoiceJoinResult struct {
	ChannelID string      `json:"channel_id"`
	Peers     []VoicePeer `json:"peers"`
}

type voiceDelivery struct {
	entry voiceRoomEntry
	frame []byte
}

func serverPartOfHandle(h string) string {
	if i := strings.LastIndex(h, "@"); i >= 0 && i+1 < len(h) {
		return h[i+1:]
	}
	return ""
}

func (s *Service) publishVoice(targetHandle string, frame []byte) {
	s.mu.RLock()
	p := s.publisher
	s.mu.RUnlock()
	if p != nil {
		p.PublishVoice(targetHandle, frame)
	}
}

func (s *Service) deliverVoice(ctx context.Context, communityID, channelID string, deliveries []voiceDelivery) {
	for _, d := range deliveries {
		if d.entry.HomeServer == s.serverName {
			s.publishVoice(d.entry.Handle, d.frame)
			continue
		}
		req := federation.VoiceEventsRequest{
			CommunityID: communityID,
			ChannelID:   channelID,
			Events:      []federation.VoiceEvent{{Target: d.entry.Handle, Frame: d.frame}},
		}
		_ = s.fed.SendVoiceEvents(ctx, d.entry.HomeServer, req)
	}
}

// VoiceJoin joins the caller to a channel's voice room, forwarding to the host for remote communities.
func (s *Service) VoiceJoin(ctx context.Context, actor *store.User, channelID string, video bool) (*VoiceJoinResult, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	ch, c, _, _, err := s.voiceChannelContext(ctx, actor, channelID)
	if err != nil {
		return nil, err
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		resp, ferr := s.fed.VoiceJoin(ctx, s.communityHost(c), federation.VoiceJoinRequest{
			CommunityID: c.CommunityID, ChannelID: ch.ChannelID,
			Participant: federation.VoiceParticipant{Handle: actorHandle, Video: video},
		})
		if ferr != nil {
			return nil, mapFederationError(ferr)
		}
		out := &VoiceJoinResult{ChannelID: resp.ChannelID, Peers: make([]VoicePeer, 0, len(resp.Peers))}
		for _, p := range resp.Peers {
			out.Peers = append(out.Peers, VoicePeer{Handle: p.Handle, Video: p.Video})
		}
		return out, nil
	}
	res, deliveries, err := s.hostVoiceJoin(c.CommunityID, ch.ChannelID, actorHandle, video)
	if err != nil {
		return nil, err
	}
	s.deliverVoice(ctx, c.CommunityID, ch.ChannelID, deliveries)
	return res, nil
}

func (s *Service) voiceChannelContext(ctx context.Context, actor *store.User, channelID string) (*store.Channel, *store.Community, *store.Member, []*store.Role, error) {
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return nil, nil, nil, nil, mapStoreErr(err)
	}
	c, m, roles, err := s.loadCommunityMemberRoles(ctx, ch.CommunityID, actor)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, nil, nil, nil, ErrForbidden
	}
	return ch, c, m, roles, nil
}

func (s *Service) hostVoiceJoin(communityID, channelID, handleStr string, video bool) (*VoiceJoinResult, []voiceDelivery, error) {
	home := serverPartOfHandle(handleStr)
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	room := s.voiceRooms[channelID]
	if room == nil {
		room = &voiceRoom{CommunityID: communityID, ChannelID: channelID, Participants: map[string]*voiceRoomEntry{}}
		s.voiceRooms[channelID] = room
	} else if room.CommunityID != communityID {
		return nil, nil, fmt.Errorf("%w: channel belongs to another community", ErrInvalid)
	}
	peers := make([]VoicePeer, 0, len(room.Participants))
	for h, p := range room.Participants {
		if h == handleStr {
			continue
		}
		peers = append(peers, VoicePeer{Handle: h, Video: p.Video})
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].Handle < peers[j].Handle })
	room.Participants[handleStr] = &voiceRoomEntry{Handle: handleStr, HomeServer: home, Video: video}
	frame, _ := json.Marshal(map[string]any{
		"op": "voice.peer_joined",
		"d": map[string]any{
			"channel_id": channelID,
			"peer":       VoicePeer{Handle: handleStr, Video: video},
		},
	})
	deliveries := make([]voiceDelivery, 0, len(room.Participants))
	for h, p := range room.Participants {
		if h == handleStr {
			continue
		}
		deliveries = append(deliveries, voiceDelivery{entry: *p, frame: frame})
	}
	return &VoiceJoinResult{ChannelID: channelID, Peers: peers}, deliveries, nil
}

func (s *Service) hostVoiceLeave(communityID, channelID, handleStr string) []voiceDelivery {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	room := s.voiceRooms[channelID]
	if room == nil || room.CommunityID != communityID {
		return nil
	}
	if _, ok := room.Participants[handleStr]; !ok {
		return nil
	}
	delete(room.Participants, handleStr)
	if len(room.Participants) == 0 {
		delete(s.voiceRooms, channelID)
		return nil
	}
	frame, _ := json.Marshal(map[string]any{
		"op": "voice.peer_left",
		"d":  map[string]any{"channel_id": channelID, "handle": handleStr},
	})
	deliveries := make([]voiceDelivery, 0, len(room.Participants))
	for _, p := range room.Participants {
		deliveries = append(deliveries, voiceDelivery{entry: *p, frame: frame})
	}
	return deliveries
}

func (s *Service) hostVoiceSignal(communityID, channelID, from, to string, data json.RawMessage) []voiceDelivery {
	if len(data) == 0 || len(data) > maxVoiceSignalBytes || !json.Valid(data) {
		return nil
	}
	s.voiceMu.Lock()
	room := s.voiceRooms[channelID]
	if room == nil || room.CommunityID != communityID {
		s.voiceMu.Unlock()
		return nil
	}
	if _, ok := room.Participants[from]; !ok {
		s.voiceMu.Unlock()
		return nil
	}
	target, ok := room.Participants[to]
	s.voiceMu.Unlock()
	if !ok || to == from {
		return nil
	}
	frame, _ := json.Marshal(map[string]any{
		"op": "voice.signal",
		"d": map[string]any{
			"channel_id": channelID,
			"from":       from,
			"data":       data,
		},
	})
	return []voiceDelivery{{entry: *target, frame: frame}}
}

// VoiceSignal relays an opaque signaling payload to another participant in the room.
func (s *Service) VoiceSignal(ctx context.Context, actor *store.User, channelID, toRaw string, data json.RawMessage) error {
	if actor == nil {
		return ErrForbidden
	}
	if len(data) == 0 || len(data) > maxVoiceSignalBytes || !json.Valid(data) {
		return fmt.Errorf("%w: signal data must be valid JSON up to %d bytes", ErrInvalid, maxVoiceSignalBytes)
	}
	to, err := normalizeAnyMemberHandle(toRaw)
	if err != nil {
		return err
	}
	ch, c, _, _, err := s.voiceChannelContext(ctx, actor, channelID)
	if err != nil {
		return err
	}
	from := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		ferr := s.fed.VoiceSignal(ctx, s.communityHost(c), federation.VoiceSignalRequest{
			CommunityID: c.CommunityID, ChannelID: ch.ChannelID, From: from, To: to, Data: data,
		})
		if ferr != nil {
			return mapFederationError(ferr)
		}
		return nil
	}
	deliveries := s.hostVoiceSignal(c.CommunityID, ch.ChannelID, from, to, data)
	s.deliverVoice(ctx, c.CommunityID, ch.ChannelID, deliveries)
	return nil
}

// VoiceLeave removes the caller from a channel's voice room.
func (s *Service) VoiceLeave(ctx context.Context, actor *store.User, channelID string) error {
	if actor == nil {
		return nil
	}
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return nil
	}
	c, err := s.st.GetCommunity(ctx, ch.CommunityID)
	if err != nil {
		return nil
	}
	actorHandle := s.userHandle(actor)
	if s.isRemoteCommunity(c) {
		_ = s.fed.VoiceLeave(ctx, s.communityHost(c), federation.VoiceLeaveRequest{
			CommunityID: c.CommunityID, ChannelID: ch.ChannelID, Handle: actorHandle,
		})
		return nil
	}
	deliveries := s.hostVoiceLeave(c.CommunityID, ch.ChannelID, actorHandle)
	s.deliverVoice(ctx, c.CommunityID, ch.ChannelID, deliveries)
	return nil
}

// ---- Federation endpoints (host and participant home server) ----

// HostVoiceJoin handles POST /federation/v1/voice/join on the community host.
func (s *Service) HostVoiceJoin(ctx context.Context, caller string, req federation.VoiceJoinRequest) (*federation.VoiceJoinResponse, error) {
	if serverPartOfHandle(req.Participant.Handle) != caller {
		return nil, fmt.Errorf("%w: caller must be the participant's home server", ErrForbidden)
	}
	c, ch, m, roles, err := s.federationVoiceHostContext(ctx, req.CommunityID, req.ChannelID, req.Participant.Handle)
	if err != nil {
		return nil, err
	}
	if !canViewChannel(c, m, ch, roles) {
		return nil, ErrForbidden
	}
	res, deliveries, err := s.hostVoiceJoin(c.CommunityID, ch.ChannelID, req.Participant.Handle, req.Participant.Video)
	if err != nil {
		return nil, err
	}
	s.deliverVoice(ctx, c.CommunityID, ch.ChannelID, deliveries)
	out := &federation.VoiceJoinResponse{ChannelID: res.ChannelID, Peers: make([]federation.VoiceParticipant, 0, len(res.Peers))}
	for _, p := range res.Peers {
		out.Peers = append(out.Peers, federation.VoiceParticipant{Handle: p.Handle, Video: p.Video})
	}
	return out, nil
}

// HostVoiceSignal handles POST /federation/v1/voice/signal on the host.
func (s *Service) HostVoiceSignal(ctx context.Context, caller string, req federation.VoiceSignalRequest) error {
	if serverPartOfHandle(req.From) != caller {
		return fmt.Errorf("%w: caller must be the sender's home server", ErrForbidden)
	}
	if to, err := normalizeAnyMemberHandle(req.To); err == nil {
		req.To = to
	} else {
		return err
	}
	if len(req.Data) == 0 || len(req.Data) > maxVoiceSignalBytes || !json.Valid(req.Data) {
		return fmt.Errorf("%w: invalid signal data", ErrInvalid)
	}
	c, ch, _, _, err := s.federationVoiceHostContext(ctx, req.CommunityID, req.ChannelID, req.From)
	if err != nil {
		return err
	}
	deliveries := s.hostVoiceSignal(c.CommunityID, ch.ChannelID, req.From, req.To, req.Data)
	s.deliverVoice(ctx, c.CommunityID, ch.ChannelID, deliveries)
	return nil
}

// HostVoiceLeave handles POST /federation/v1/voice/leave on the host.
func (s *Service) HostVoiceLeave(ctx context.Context, caller string, req federation.VoiceLeaveRequest) error {
	if serverPartOfHandle(req.Handle) != caller {
		return fmt.Errorf("%w: caller must be the participant's home server", ErrForbidden)
	}
	c, ch, _, err := s.federationVoiceHostCommunity(ctx, req.CommunityID, req.ChannelID)
	if err != nil {
		return err
	}
	deliveries := s.hostVoiceLeave(c.CommunityID, ch.ChannelID, req.Handle)
	s.deliverVoice(ctx, c.CommunityID, ch.ChannelID, deliveries)
	return nil
}

func (s *Service) federationVoiceHostCommunity(ctx context.Context, communityID, channelID string) (*store.Community, *store.Channel, []*store.Role, error) {
	c, err := s.st.GetCommunity(ctx, communityID)
	if err != nil {
		return nil, nil, nil, mapStoreErr(err)
	}
	if s.isRemoteCommunity(c) {
		return nil, nil, nil, ErrForbidden
	}
	ch, err := s.st.GetChannel(ctx, channelID)
	if err != nil {
		return nil, nil, nil, mapStoreErr(err)
	}
	if ch.CommunityID != c.CommunityID {
		return nil, nil, nil, ErrNotFound
	}
	roles, err := s.st.ListRoles(ctx, communityID)
	if err != nil {
		return nil, nil, nil, err
	}
	return c, ch, roles, nil
}

func (s *Service) federationVoiceHostContext(ctx context.Context, communityID, channelID, handleStr string) (*store.Community, *store.Channel, *store.Member, []*store.Role, error) {
	c, ch, roles, err := s.federationVoiceHostCommunity(ctx, communityID, channelID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	norm, nerr := normalizeAnyMemberHandle(handleStr)
	if nerr != nil {
		return nil, nil, nil, nil, nerr
	}
	m, merr := s.st.GetMember(ctx, communityID, norm)
	if merr != nil {
		if errors.Is(merr, store.ErrNotFound) {
			return nil, nil, nil, nil, ErrNotMember
		}
		return nil, nil, nil, nil, merr
	}
	return c, ch, m, roles, nil
}

// HandleVoiceEvents handles POST /federation/v1/voice/events on a participant home server.
func (s *Service) HandleVoiceEvents(ctx context.Context, caller string, req federation.VoiceEventsRequest) error {
	ch, err := s.st.GetChannel(ctx, req.ChannelID)
	if err != nil {
		return mapStoreErr(err)
	}
	if ch.CommunityID != req.CommunityID {
		return ErrNotFound
	}
	c, err := s.st.GetCommunity(ctx, req.CommunityID)
	if err != nil {
		return mapStoreErr(err)
	}
	if s.communityHost(c) != caller {
		return fmt.Errorf("%w: caller is not this community's host", ErrForbidden)
	}
	if len(req.Events) > 100 {
		return fmt.Errorf("%w: too many events in one batch", ErrInvalid)
	}
	for _, ev := range req.Events {
		target, terr := normalizeAnyMemberHandle(ev.Target)
		if terr != nil || serverPartOfHandle(target) != s.serverName {
			continue
		}
		if len(ev.Frame) == 0 || len(ev.Frame) > maxVoiceSignalBytes+1024 || !json.Valid(ev.Frame) {
			continue
		}
		s.publishVoice(target, []byte(ev.Frame))
	}
	return nil
}
