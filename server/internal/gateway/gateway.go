// Package gateway implements the real-time WebSocket gateway (v1): identify,
// community stream with visibility stubs, per-channel subscriptions, replay,
// typing, heartbeats, and read-state fan-out.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/studio-nosa/linoa/server/internal/auth"
	"github.com/studio-nosa/linoa/server/internal/core"
	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/store"
	"github.com/studio-nosa/linoa/server/internal/webpush"
)

const (
	replayMax       = 1000
	sendBuffer      = 1024
	identifyTimeout = 30 * time.Second
	timeLayout      = "2006-01-02T15:04:05.000Z"
	heartbeatMS     = 30000
)

type Gateway struct {
	svc *core.Service
	st  *store.Store
	log *slog.Logger

	mu    sync.Mutex
	conns map[*client]struct{}
	push  *webpush.Notifier
}

// SetPushNotifier configures content-free Web Push wake-ups for new messages.
func (g *Gateway) SetPushNotifier(n *webpush.Notifier) {
	g.mu.Lock()
	g.push = n
	g.mu.Unlock()
}

// New creates a Gateway. It implements core.Publisher.
func New(svc *core.Service, log *slog.Logger) *Gateway {
	if log == nil {
		log = slog.Default()
	}
	return &Gateway{svc: svc, st: svc.Store(), log: log, conns: map[*client]struct{}{}}
}

type client struct {
	gw        *Gateway
	ws        *websocket.Conn
	send      chan []byte
	user      *store.User
	deviceID  string
	sessionID string
	// subs, channels, and voiceChannels are protected by gw.mu.
	subs          map[string]bool
	channels      map[string]bool
	voiceChannels map[string]bool
	closed        bool
}

type inFrame struct {
	Op string          `json:"op"`
	D  json.RawMessage `json:"d"`
}

func marshalFrame(op string, d any) []byte {
	b, _ := json.Marshal(map[string]any{"op": op, "d": d})
	return b
}

func errorFrame(code, message, communityID, channelID string, latestSeq *uint64) []byte {
	d := map[string]any{"code": code, "message": message}
	if communityID != "" {
		d["community_id"] = communityID
	}
	if channelID != "" {
		d["channel_id"] = channelID
	}
	if latestSeq != nil {
		d["latest_seq"] = *latestSeq
	}
	return marshalFrame("error", d)
}

func isContentType(typ string) bool {
	return strings.HasPrefix(typ, "message.") || strings.HasPrefix(typ, "reaction.") || strings.HasPrefix(typ, "x-linoa-pins.")
}

// ServeHTTP upgrades the connection and runs the gateway session.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)

	writeCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	err = ws.Write(writeCtx, websocket.MessageText, marshalFrame("hello", map[string]any{
		"gateway_version":       "v1",
		"heartbeat_interval_ms": heartbeatMS,
		"server_time":           time.Now().UTC().Format(timeLayout),
	}))
	cancel()
	if err != nil {
		ws.CloseNow()
		return
	}

	// Wait for identify.
	idCtx, cancelID := context.WithTimeout(r.Context(), identifyTimeout)
	_, raw, err := ws.Read(idCtx)
	cancelID()
	if err != nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "identify timeout")
		return
	}
	var first inFrame
	if err := json.Unmarshal(raw, &first); err != nil || first.Op != "identify" {
		wctx, wc := context.WithTimeout(context.Background(), 5*time.Second)
		_ = ws.Write(wctx, websocket.MessageText, errorFrame("invalid_request", "expected identify frame", "", "", nil))
		wc()
		_ = ws.Close(websocket.StatusPolicyViolation, "expected identify")
		return
	}
	var id struct {
		Token    string `json:"token"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(first.D, &id); err != nil {
		_ = ws.Close(websocket.StatusPolicyViolation, "bad identify")
		return
	}
	u, dev, sessionID, err := g.authenticate(r.Context(), id.Token, id.DeviceID)
	if err != nil {
		wctx, wc := context.WithTimeout(context.Background(), 5*time.Second)
		_ = ws.Write(wctx, websocket.MessageText, errorFrame("unauthorized", "invalid or expired access token", "", "", nil))
		wc()
		_ = ws.Close(4000, "unauthorized")
		return
	}

	c := &client{
		gw: g, ws: ws, send: make(chan []byte, sendBuffer),
		user: u, deviceID: dev.DeviceID, sessionID: sessionID,
		subs: map[string]bool{}, channels: map[string]bool{}, voiceChannels: map[string]bool{},
	}

	communities := []map[string]any{}
	if sums, err := g.svc.ListUserCommunities(r.Context(), u); err == nil {
		for _, s := range sums {
			communities = append(communities, map[string]any{
				"community_id": s.CommunityID,
				"latest_seq":   s.LatestSeq,
			})
		}
	}
	ready := marshalFrame("ready", map[string]any{
		"session_id": sessionID,
		"user": map[string]any{
			"user_id":         u.UserID,
			"handle":          u.Localpart + "@" + g.svc.ServerName(),
			"display_name":    u.DisplayName,
			"avatar":          nil,
			"presence_status": u.PresenceStatus,
			"status_text":     u.StatusText,
			"status_emoji":    u.StatusEmoji,
		},
		"communities": communities,
	})
	wctx, wc := context.WithTimeout(r.Context(), 10*time.Second)
	err = ws.Write(wctx, websocket.MessageText, ready)
	wc()
	if err != nil {
		ws.CloseNow()
		return
	}

	g.mu.Lock()
	wasOnline := false
	for other := range g.conns {
		if !other.closed && other.user != nil && other.user.UserID == u.UserID {
			wasOnline = true
			break
		}
	}
	g.conns[c] = struct{}{}
	g.mu.Unlock()
	if !wasOnline {
		go g.svc.BroadcastPresenceForUser(context.Background(), u.UserID)
	}

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for msg := range c.send {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := c.ws.Write(ctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.ws.CloseNow()
				return
			}
		}
		_ = c.ws.Close(websocket.StatusNormalClosure, "")
	}()

	defer func() {
		g.mu.Lock()
		delete(g.conns, c)
		voiceChannels := make([]string, 0, len(c.voiceChannels))
		for chID := range c.voiceChannels {
			voiceChannels = append(voiceChannels, chID)
		}
		c.voiceChannels = map[string]bool{}
		// If the same user has already rejoined a voice room on a newer
		// connection (for example after a gateway reconnect), do not let the
		// stale connection's cleanup remove them from the room.
		stillInVoice := map[string]bool{}
		if c.user != nil {
			for other := range g.conns {
				if other.closed || other.user == nil || other.user.UserID != c.user.UserID {
					continue
				}
				for chID := range other.voiceChannels {
					stillInVoice[chID] = true
				}
			}
		}
		if !c.closed {
			c.closed = true
			close(c.send)
		}
		stillOnline := false
		if c.user != nil {
			for other := range g.conns {
				if !other.closed && other.user != nil && other.user.UserID == c.user.UserID {
					stillOnline = true
					break
				}
			}
		}
		g.mu.Unlock()
		<-writerDone
		c.ws.CloseNow()
		if c.user != nil && !stillOnline {
			go g.svc.BroadcastPresenceForUser(context.Background(), c.user.UserID)
		}
		for _, chID := range voiceChannels {
			if stillInVoice[chID] {
				continue
			}
			lctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = g.svc.VoiceLeave(lctx, c.user, chID)
			cancel()
		}
	}()

	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		var f inFrame
		if err := json.Unmarshal(data, &f); err != nil {
			g.sendFrame(c, errorFrame("invalid_request", "malformed frame", "", "", nil))
			continue
		}
		g.handleFrame(r.Context(), c, f)
	}
}

func (g *Gateway) authenticate(ctx context.Context, token, deviceID string) (*store.User, *store.Device, string, error) {
	if strings.TrimSpace(token) == "" {
		return nil, nil, "", errors.New("missing token")
	}
	hash := auth.HashToken(token)
	sess, err := g.st.GetSessionByAccessHash(ctx, hash)
	if err == nil && sess.RevokedAt == nil {
		exp, parseErr := time.Parse(time.RFC3339Nano, sess.AccessExpiresAt)
		if parseErr != nil || !time.Now().Before(exp) {
			return nil, nil, "", errors.New("expired token")
		}
		if deviceID != "" && deviceID != sess.DeviceID {
			return nil, nil, "", errors.New("device mismatch")
		}
		dev, err := g.st.GetDevice(ctx, sess.DeviceID)
		if err != nil || dev.RevokedAt != nil || dev.UserID != sess.UserID {
			return nil, nil, "", errors.New("revoked device")
		}
		u, err := g.st.GetUserByID(ctx, sess.UserID)
		if err != nil || u.DeletedAt != nil {
			return nil, nil, "", errors.New("account not found")
		}
		return u, dev, sess.SessionID, nil
	}
	// Gateway access for third-party OAuth tokens requires the gateway scope.
	ot, err := g.st.GetOAuthTokenByAccessHash(ctx, hash)
	if err != nil || ot.RevokedAt != nil {
		return nil, nil, "", errors.New("invalid token")
	}
	exp, err := time.Parse(time.RFC3339Nano, ot.AccessExpiresAt)
	if err != nil || !time.Now().Before(exp) {
		return nil, nil, "", errors.New("expired token")
	}
	app, err := g.st.GetOAuthApp(ctx, ot.AppID)
	if err != nil || app.RevokedAt != nil {
		return nil, nil, "", errors.New("application revoked")
	}
	hasGateway := false
	for _, scope := range strings.Fields(ot.Scope) {
		if scope == "gateway" {
			hasGateway = true
			break
		}
	}
	if !hasGateway {
		return nil, nil, "", errors.New("gateway scope required")
	}
	if deviceID != "" && deviceID != ot.DeviceID {
		return nil, nil, "", errors.New("device mismatch")
	}
	dev, err := g.st.GetDevice(ctx, ot.DeviceID)
	if err != nil || dev.RevokedAt != nil || dev.UserID != ot.UserID {
		return nil, nil, "", errors.New("revoked device")
	}
	u, err := g.st.GetUserByID(ctx, ot.UserID)
	if err != nil || u.DeletedAt != nil {
		return nil, nil, "", errors.New("account not found")
	}
	return u, dev, "oauth-" + ot.TokenID, nil
}

// enqueue must be called with g.mu held (or before the client is registered).
func (g *Gateway) enqueue(c *client, frame []byte) {
	if c.closed {
		return
	}
	select {
	case c.send <- frame:
	default:
		// Slow consumer: close so it reconnects and resyncs via cursors.
		c.closed = true
		close(c.send)
		go c.ws.CloseNow()
	}
}

func (g *Gateway) sendFrame(c *client, frame []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.enqueue(c, frame)
}

func (g *Gateway) sendError(c *client, code, message string) {
	g.sendFrame(c, errorFrame(code, message, "", "", nil))
}

func (g *Gateway) handleFrame(ctx context.Context, c *client, f inFrame) {
	switch f.Op {
	case "heartbeat":
		g.sendFrame(c, marshalFrame("heartbeat_ack", map[string]any{"server_time": time.Now().UTC().Format(timeLayout)}))

	case "subscribe":
		var d struct {
			CommunityID string  `json:"community_id"`
			SinceSeq    *uint64 `json:"since_seq"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.CommunityID == "" {
			g.sendError(c, "invalid_request", "bad subscribe payload")
			return
		}
		g.handleSubscribe(ctx, c, d.CommunityID, d.SinceSeq)

	case "unsubscribe":
		var d struct {
			CommunityID string `json:"community_id"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.CommunityID == "" {
			g.sendError(c, "invalid_request", "bad unsubscribe payload")
			return
		}
		g.mu.Lock()
		delete(c.subs, d.CommunityID)
		g.enqueue(c, marshalFrame("unsubscribed", map[string]any{"community_id": d.CommunityID}))
		g.mu.Unlock()

	case "subscribe_channel":
		var d struct {
			ChannelID string  `json:"channel_id"`
			SinceSeq  *uint64 `json:"since_seq"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.ChannelID == "" {
			g.sendError(c, "invalid_request", "bad subscribe_channel payload")
			return
		}
		g.handleSubscribeChannel(ctx, c, d.ChannelID, d.SinceSeq)

	case "unsubscribe_channel":
		var d struct {
			ChannelID string `json:"channel_id"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.ChannelID == "" {
			g.sendError(c, "invalid_request", "bad unsubscribe_channel payload")
			return
		}
		g.mu.Lock()
		delete(c.channels, d.ChannelID)
		g.enqueue(c, marshalFrame("unsubscribed_channel", map[string]any{"channel_id": d.ChannelID}))
		g.mu.Unlock()

	case "typing":
		var d struct {
			ChannelID string `json:"channel_id"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.ChannelID == "" {
			g.sendError(c, "invalid_request", "bad typing payload")
			return
		}
		g.handleTyping(ctx, c, d.ChannelID)

	case "voice.join":
		var d struct {
			ChannelID string `json:"channel_id"`
			Video     bool   `json:"video"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.ChannelID == "" {
			g.sendError(c, "invalid_request", "bad voice.join payload")
			return
		}
		res, err := g.svc.VoiceJoin(ctx, c.user, d.ChannelID, d.Video)
		if err != nil {
			g.sendFrame(c, errorFrame(voiceErrorCode(err), err.Error(), "", d.ChannelID, nil))
			return
		}
		g.mu.Lock()
		c.voiceChannels[d.ChannelID] = true
		g.enqueue(c, marshalFrame("voice.joined", map[string]any{"channel_id": res.ChannelID, "peers": res.Peers}))
		g.mu.Unlock()

	case "voice.leave":
		var d struct {
			ChannelID string `json:"channel_id"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.ChannelID == "" {
			g.sendError(c, "invalid_request", "bad voice.leave payload")
			return
		}
		_ = g.svc.VoiceLeave(ctx, c.user, d.ChannelID)
		g.mu.Lock()
		delete(c.voiceChannels, d.ChannelID)
		g.enqueue(c, marshalFrame("voice.left", map[string]any{"channel_id": d.ChannelID}))
		g.mu.Unlock()

	case "voice.signal":
		var d struct {
			ChannelID string          `json:"channel_id"`
			To        string          `json:"to"`
			Data      json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(f.D, &d); err != nil || d.ChannelID == "" || d.To == "" {
			g.sendError(c, "invalid_request", "bad voice.signal payload")
			return
		}
		if err := g.svc.VoiceSignal(ctx, c.user, d.ChannelID, d.To, d.Data); err != nil {
			g.sendFrame(c, errorFrame(voiceErrorCode(err), err.Error(), "", d.ChannelID, nil))
		}

	default:
		g.sendError(c, "invalid_request", "unknown op")
	}
}

func (g *Gateway) itemFrameLocked(c *client, ev *event.Event) []byte {
	if ev.ChannelID != nil && isContentType(ev.Type) {
		full := c.channels[*ev.ChannelID]
		if full {
			ok, err := g.svc.CanUserViewChannelByID(context.Background(), c.user, *ev.ChannelID)
			full = err == nil && ok
		}
		if !full {
			return marshalFrame("event", map[string]any{"event": map[string]any{
				"community_id": ev.CommunityID, "seq": ev.Seq, "type": "redacted",
			}})
		}
	}
	return marshalFrame("event", map[string]any{"event": ev})
}

func (g *Gateway) handleSubscribe(ctx context.Context, c *client, communityID string, sinceSeq *uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c.closed {
		return
	}
	ok, err := g.svc.IsMember(ctx, communityID, c.user)
	if err != nil || !ok {
		g.enqueue(c, errorFrame("not_member", "not a member of this community", communityID, "", nil))
		return
	}
	comm, err := g.st.GetCommunity(ctx, communityID)
	if err != nil {
		g.enqueue(c, errorFrame("not_found", "community not found", communityID, "", nil))
		return
	}
	latest := comm.LatestSeq
	since := latest
	replaying := sinceSeq != nil
	if replaying {
		since = *sinceSeq
		if since > latest {
			since = latest
		}
		if latest-since > replayMax {
			g.enqueue(c, errorFrame("replay_too_large", "replay exceeds limit; catch up via REST", communityID, "", &latest))
			return
		}
	}
	g.enqueue(c, marshalFrame("subscribed", map[string]any{
		"community_id": communityID, "latest_seq": latest, "replaying": replaying,
	}))
	if replaying && since < latest {
		events, err := g.st.ListEventsAfter(ctx, communityID, since, replayMax)
		if err == nil {
			for _, ev := range events {
				g.enqueue(c, g.itemFrameLocked(c, ev))
			}
		}
	}
	c.subs[communityID] = true
}

func (g *Gateway) handleSubscribeChannel(ctx context.Context, c *client, channelID string, sinceSeq *uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c.closed {
		return
	}
	ch, err := g.st.GetChannel(ctx, channelID)
	if err != nil {
		g.enqueue(c, errorFrame("not_found", "channel not found", "", channelID, nil))
		return
	}
	if !c.subs[ch.CommunityID] {
		g.enqueue(c, errorFrame("not_member", "subscribe to the community first", ch.CommunityID, channelID, nil))
		return
	}
	ok, err := g.svc.CanUserViewChannelByID(ctx, c.user, channelID)
	if err != nil || !ok {
		g.enqueue(c, errorFrame("forbidden", "cannot view this channel", ch.CommunityID, channelID, nil))
		return
	}
	comm, err := g.st.GetCommunity(ctx, ch.CommunityID)
	if err != nil {
		g.enqueue(c, errorFrame("not_found", "community not found", ch.CommunityID, channelID, nil))
		return
	}
	replaying := sinceSeq != nil
	if replaying {
		since := *sinceSeq
		if comm.LatestSeq > since && comm.LatestSeq-since > replayMax {
			latest := comm.LatestSeq
			g.enqueue(c, errorFrame("replay_too_large", "channel replay exceeds limit; catch up via REST", ch.CommunityID, channelID, &latest))
			return
		}
	}
	g.enqueue(c, marshalFrame("subscribed_channel", map[string]any{
		"channel_id": channelID, "latest_seq": comm.LatestSeq, "replaying": replaying,
	}))
	if replaying {
		events, _, err := g.st.ListChannelEvents(ctx, channelID, nil, sinceSeq, replayMax)
		if err == nil {
			for _, ev := range events {
				g.enqueue(c, marshalFrame("event", map[string]any{"event": ev}))
			}
		}
	}
	c.channels[channelID] = true
}

func (g *Gateway) handleTyping(ctx context.Context, c *client, channelID string) {
	ok, err := g.svc.CanUserViewChannelByID(ctx, c.user, channelID)
	if err != nil || !ok {
		return
	}
	frame := marshalFrame("typing", map[string]any{
		"channel_id": channelID,
		"actor":      c.user.Localpart + "@" + g.svc.ServerName(),
		"expires_at": time.Now().UTC().Add(6 * time.Second).Format(timeLayout),
	})
	g.mu.Lock()
	for other := range g.conns {
		if other == c || other.closed || other.user == nil {
			continue
		}
		if other.channels[channelID] {
			g.enqueue(other, frame)
		}
	}
	g.mu.Unlock()
}

// PublishEvent implements core.Publisher: broadcast a committed community event
// to subscribed sessions, downgrading channel content to stubs when not subscribed.
func (g *Gateway) PublishEvent(communityID string, ev *event.Event) {
	if ev == nil {
		return
	}
	g.mu.Lock()
	for c := range g.conns {
		if c.closed || c.user == nil || !c.subs[communityID] {
			continue
		}
		g.enqueue(c, g.itemFrameLocked(c, ev))
	}
	notifier := g.push
	g.mu.Unlock()
	if notifier != nil && ev.Type == "message.created" {
		go g.wakeCommunity(notifier, communityID, ev)
	}
}

type wakePayload struct {
	Mentions        []string `json:"mentions"`
	MentionRoles    []string `json:"mention_roles"`
	MentionEveryone bool     `json:"mention_everyone"`
	ReplyTo         string   `json:"reply_to"`
}

func wakeMentionsMember(p wakePayload, m *store.Member) bool {
	if p.MentionEveryone {
		return true
	}
	myHandle := strings.ToLower(strings.TrimSpace(m.UserHandle))
	myLocal := myHandle
	if at := strings.IndexByte(myHandle, '@'); at > 0 {
		myLocal = myHandle[:at]
	}
	for _, raw := range p.Mentions {
		h := strings.ToLower(strings.TrimSpace(raw))
		local := h
		if at := strings.IndexByte(h, '@'); at > 0 {
			local = h[:at]
		}
		if h == myHandle || local == myLocal {
			return true
		}
	}
	if len(p.MentionRoles) > 0 && len(m.Roles) > 0 {
		roles := map[string]bool{}
		for _, r := range m.Roles {
			roles[r] = true
		}
		for _, r := range p.MentionRoles {
			if roles[r] {
				return true
			}
		}
	}
	return false
}

func parseClockMinutes(v string) (int, bool) {
	if len(v) != 5 || v[2] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(v[:2])
	m, err2 := strconv.Atoi(v[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// quietHoursActive reports whether now falls inside the user's local-time
// quiet-hours window. Windows crossing midnight (start > end) are supported.
func quietHoursActive(q *store.QuietHours, now time.Time) bool {
	if q == nil || !q.Enabled {
		return false
	}
	start, ok1 := parseClockMinutes(q.Start)
	end, ok2 := parseClockMinutes(q.End)
	if !ok1 || !ok2 || start == end {
		return false
	}
	local := now.UTC().Add(time.Duration(q.TimezoneOffsetMinutes) * time.Minute)
	mins := local.Hour()*60 + local.Minute()
	if start < end {
		return mins >= start && mins < end
	}
	return mins >= start || mins < end
}

func shouldWakeMember(prefs *store.NotificationPrefs, communityID, channelID string, m *store.Member, p wakePayload) bool {
	level := "all"
	threadOverride := false
	if prefs != nil {
		if p.ReplyTo != "" {
			if lvl, ok := prefs.Threads[p.ReplyTo]; ok {
				level = lvl
				threadOverride = true
			}
		}
		if !threadOverride {
			if lvl, ok := prefs.Channels[channelID]; ok {
				level = lvl
			} else if lvl, ok := prefs.Communities[communityID]; ok {
				level = lvl
			}
		}
		mentions := wakeMentionsMember(p, m)
		if quietHoursActive(&prefs.QuietHours, time.Now()) {
			if !prefs.QuietHours.AllowMentions || !mentions {
				return false
			}
		}
	}
	switch level {
	case "none":
		return false
	case "mentions":
		return wakeMentionsMember(p, m)
	default:
		return true
	}
}

func (g *Gateway) wakeCommunity(n *webpush.Notifier, communityID string, ev *event.Event) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	members, err := g.st.ListMembers(ctx, communityID)
	if err != nil {
		return
	}
	var payload wakePayload
	_ = json.Unmarshal(ev.Payload, &payload)
	channelID := ""
	if ev.ChannelID != nil {
		channelID = *ev.ChannelID
	}
	suffix := "@" + g.svc.ServerName()
	userIDs := make([]string, 0, len(members))
	for _, m := range members {
		if m.UserHandle == ev.Actor || !strings.HasSuffix(m.UserHandle, suffix) {
			continue
		}
		prefs, err := g.st.GetNotificationPrefs(ctx, m.UserID)
		if err != nil {
			prefs = nil
		}
		if !shouldWakeMember(prefs, communityID, channelID, m, payload) {
			continue
		}
		userIDs = append(userIDs, m.UserID)
	}
	if len(userIDs) > 0 {
		n.WakeUsers(ctx, userIDs)
	}
}

func voiceErrorCode(err error) string {
	switch {
	case errors.Is(err, core.ErrNotMember):
		return "not_member"
	case errors.Is(err, core.ErrForbidden):
		return "forbidden"
	case errors.Is(err, core.ErrNotFound):
		return "not_found"
	case errors.Is(err, core.ErrInvalid):
		return "invalid_request"
	case errors.Is(err, core.ErrHostUnavailable):
		return "host_unavailable"
	default:
		return "internal_error"
	}
}

// PublishVoice implements core.Publisher: deliver a raw voice frame to local sessions of a user.
func (g *Gateway) PublishVoice(targetHandle string, frame []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.conns {
		if c.closed || c.user == nil {
			continue
		}
		if c.user.Localpart+"@"+g.svc.ServerName() == targetHandle {
			g.enqueue(c, frame)
		}
	}
}

// PublishPresence implements core.Publisher: deliver a presence frame to local sessions of the given users.
func (g *Gateway) PublishPresence(userIDs []string, frame []byte) {
	if len(userIDs) == 0 {
		return
	}
	want := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		want[id] = true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.conns {
		if c.closed || c.user == nil || !want[c.user.UserID] {
			continue
		}
		g.enqueue(c, frame)
	}
}

// OnlineUsers implements core.Publisher: returns the set of locally connected user IDs.
func (g *Gateway) OnlineUsers() map[string]bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]bool{}
	for c := range g.conns {
		if !c.closed && c.user != nil {
			out[c.user.UserID] = true
		}
	}
	return out
}

// PublishReadState implements core.Publisher: notify a user's other sessions.
func (g *Gateway) PublishReadState(userID, channelID string, seq uint64) {
	frame := marshalFrame("read_state", map[string]any{"channel_id": channelID, "last_read_seq": seq})
	g.mu.Lock()
	defer g.mu.Unlock()
	for c := range g.conns {
		if c.closed || c.user == nil {
			continue
		}
		if c.user.UserID == userID {
			g.enqueue(c, frame)
		}
	}
}
