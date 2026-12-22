package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"

	"github.com/studio-nosa/linoa/server/internal/event"
)

const eventColumns = `event_id, community_id, seq, type, actor, origin_server, origin_epoch, origin_seq, channel_id, created_at, payload_json, payload_sha256, origin_signature_json, actor_signature_json, signatures_json`

func scanEvent(r rowScanner) (*event.Event, error) {
	var ev event.Event
	var channelID, actorSig sql.NullString
	var payload, originSig, sigs string
	if err := r.Scan(
		&ev.EventID, &ev.CommunityID, &ev.Seq, &ev.Type, &ev.Actor,
		&ev.OriginServer, &ev.OriginEpoch, &ev.OriginSeq, &channelID,
		&ev.CreatedAt, &payload, &ev.PayloadSHA256, &originSig, &actorSig, &sigs,
	); err != nil {
		return nil, err
	}
	if channelID.Valid {
		v := channelID.String
		ev.ChannelID = &v
	}
	ev.Payload = json.RawMessage(payload)
	if err := json.Unmarshal([]byte(originSig), &ev.OriginSignature); err != nil {
		return nil, err
	}
	if actorSig.Valid && actorSig.String != "" {
		var as event.ActorSignature
		if err := json.Unmarshal([]byte(actorSig.String), &as); err != nil {
			return nil, err
		}
		ev.ActorSignature = &as
	}
	if err := json.Unmarshal([]byte(sigs), &ev.Signatures); err != nil {
		return nil, err
	}
	return &ev, nil
}

// GetEvent returns a canonical event by ID.
func (s *Store) GetEvent(ctx context.Context, eventID string) (*event.Event, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events WHERE event_id = ?`, eventID)
	ev, err := scanEvent(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return ev, nil
}

// GetEventBySeq returns the canonical event at a community sequence position.
func (s *Store) GetEventBySeq(ctx context.Context, communityID string, seq uint64) (*event.Event, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events WHERE community_id = ? AND seq = ?`, communityID, seq)
	ev, err := scanEvent(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return ev, nil
}

// ListEventsAfter returns up to limit events of a community with seq > since, ascending.
func (s *Store) ListEventsAfter(ctx context.Context, communityID string, since uint64, limit int) ([]*event.Event, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE community_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`,
		communityID, since, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*event.Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ListEventsByTypes returns community events matching any of types, ascending seq.
func (s *Store) ListEventsByTypes(ctx context.Context, communityID string, types []string) ([]*event.Event, error) {
	if len(types) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(types)), ",")
	args := make([]any, 0, len(types)+1)
	args = append(args, communityID)
	for _, typ := range types {
		args = append(args, typ)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE community_id = ? AND type IN (`+placeholders+`) ORDER BY seq ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*event.Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// FindMessageDeleted returns the latest message.deleted event in channelID
// whose payload targets targetEventID.
func (s *Store) FindMessageDeleted(ctx context.Context, channelID, targetEventID string) (*event.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE channel_id = ? AND type = 'message.deleted' ORDER BY seq DESC`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		var p struct {
			TargetEventID string `json:"target_event_id"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err == nil && p.TargetEventID == targetEventID {
			return ev, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nil, ErrNotFound
}

// FindEventByOrigin returns the event with the given origin identity.
func (s *Store) FindEventByOrigin(ctx context.Context, originServer, originEpoch string, originSeq uint64) (*event.Event, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE origin_server = ? AND origin_epoch = ? AND origin_seq = ?`,
		originServer, originEpoch, originSeq)
	ev, err := scanEvent(row)
	if err != nil {
		return nil, errOrNotFound(err)
	}
	return ev, nil
}

// ListChannelEvents returns channel-scoped events for a channel in ascending seq
// order. beforeSeq selects the page immediately before it, afterSeq selects
// strictly after it, and neither selects the latest page. hasMore reports
// whether more events exist in the selected direction.
func (s *Store) ListChannelEvents(ctx context.Context, channelID string, beforeSeq, afterSeq *uint64, limit int) ([]*event.Event, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	reverse := false
	request := limit + 1
	switch {
	case afterSeq != nil && beforeSeq == nil:
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+eventColumns+` FROM events WHERE channel_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`,
			channelID, *afterSeq, request)
	case beforeSeq != nil && afterSeq == nil:
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+eventColumns+` FROM events WHERE channel_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`,
			channelID, *beforeSeq, request)
		reverse = true
	default:
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+eventColumns+` FROM events WHERE channel_id = ? ORDER BY seq DESC LIMIT ?`,
			channelID, request)
		reverse = true
	}
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []*event.Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	if reverse {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, hasMore, nil
}

// SearchMessageEvents finds non-redacted message.created events in the given
// channels whose current content (latest edit, or original if unedited) or
// attachment filenames contain query (case-insensitive), newest first.
func (s *Store) SearchMessageEvents(ctx context.Context, channelIDs []string, query string, limit int) ([]*event.Event, error) {
	if len(channelIDs) == 0 || strings.TrimSpace(query) == "" {
		return []*event.Event{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(channelIDs)), ",")

	contentSQL := `SELECT ` + eventColumns + ` FROM events e
		WHERE e.type = 'message.created'
		  AND COALESCE(json_extract(e.payload_json, '$.redacted'), 0) = 0
		  AND e.channel_id IN (` + placeholders + `)
		  AND instr(lower(COALESCE(
		      (SELECT json_extract(ed.payload_json, '$.content') FROM events ed
		       WHERE ed.community_id = e.community_id
		         AND ed.type = 'message.edited'
		         AND COALESCE(json_extract(ed.payload_json, '$.redacted'), 0) = 0
		         AND json_extract(ed.payload_json, '$.target_event_id') = e.event_id
		       ORDER BY ed.seq DESC LIMIT 1),
		      json_extract(e.payload_json, '$.content'), '')), lower(?)) > 0
		ORDER BY e.created_at DESC, e.seq DESC LIMIT ?`
	args := make([]any, 0, len(channelIDs)+2)
	for _, id := range channelIDs {
		args = append(args, id)
	}
	args = append(args, query, limit)
	rows, err := s.db.QueryContext(ctx, contentSQL, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := []*event.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		seen[ev.EventID] = true
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	// Attachment filename matches: prefilter in SQL, then confirm on parsed
	// filenames in Go (avoids JSON table-valued functions across drivers).
	attachSQL := `SELECT ` + eventColumns + ` FROM events e
		WHERE e.type = 'message.created'
		  AND COALESCE(json_extract(e.payload_json, '$.redacted'), 0) = 0
		  AND e.payload_json LIKE '%"attachments"%'
		  AND instr(lower(e.payload_json), lower(?)) > 0
		  AND e.channel_id IN (` + placeholders + `)
		ORDER BY e.created_at DESC, e.seq DESC LIMIT 200`
	args2 := make([]any, 0, len(channelIDs)+1)
	args2 = append(args2, query)
	for _, id := range channelIDs {
		args2 = append(args2, id)
	}
	arows, err := s.db.QueryContext(ctx, attachSQL, args2...)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	needle := strings.ToLower(query)
	for arows.Next() {
		ev, err := scanEvent(arows)
		if err != nil {
			return nil, err
		}
		if seen[ev.EventID] {
			continue
		}
		var payload struct {
			Attachments []struct {
				Filename string `json:"filename"`
			} `json:"attachments"`
		}
		if json.Unmarshal(ev.Payload, &payload) != nil {
			continue
		}
		matched := false
		for _, a := range payload.Attachments {
			if strings.Contains(strings.ToLower(a.Filename), needle) {
				matched = true
				break
			}
		}
		if matched {
			seen[ev.EventID] = true
			out = append(out, ev)
		}
	}
	if err := arows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].Seq > out[j].Seq
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MessageSearchFilter narrows a message search. Times are inclusive After and
// exclusive Before, formatted as the server's UTC timestamp layout.
type MessageSearchFilter struct {
	ChannelIDs    []string
	Query         string
	Actor         string
	After         string
	Before        string
	HasAttachment bool
	MediaPrefix   string
	Limit         int
}

// SearchMessageEventsFiltered finds non-redacted message.created events with
// optional actor, time, attachment, media type, and text filters. Text matches
// the latest edit or the raw payload (attachment filenames are confirmed in
// the caller). Results are newest first.
func (s *Store) SearchMessageEventsFiltered(ctx context.Context, f MessageSearchFilter) ([]*event.Event, error) {
	if len(f.ChannelIDs) == 0 {
		return []*event.Event{}, nil
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 50
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(f.ChannelIDs)), ",")
	where := []string{
		"e.type = 'message.created'",
		"COALESCE(json_extract(e.payload_json, '$.redacted'), 0) = 0",
		"e.channel_id IN (" + placeholders + ")",
	}
	args := make([]any, 0, len(f.ChannelIDs)+8)
	for _, id := range f.ChannelIDs {
		args = append(args, id)
	}
	if actor := strings.TrimSpace(f.Actor); actor != "" {
		if strings.Contains(actor, "@") {
			where = append(where, "lower(e.actor) = lower(?)")
			args = append(args, actor)
		} else {
			where = append(where, "lower(substr(e.actor, 1, instr(e.actor, '@') - 1)) = lower(?)")
			args = append(args, actor)
		}
	}
	if f.After != "" {
		where = append(where, "e.created_at >= ?")
		args = append(args, f.After)
	}
	if f.Before != "" {
		where = append(where, "e.created_at < ?")
		args = append(args, f.Before)
	}
	if f.HasAttachment {
		where = append(where, "json_array_length(json_extract(e.payload_json, '$.attachments')) > 0")
	}
	if f.MediaPrefix != "" {
		where = append(where, "instr(lower(e.payload_json), lower(?)) > 0")
		args = append(args, `"content_type":"`+f.MediaPrefix)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, `(instr(lower(COALESCE(
			(SELECT json_extract(ed.payload_json, '$.content') FROM events ed
			 WHERE ed.community_id = e.community_id
			   AND ed.type = 'message.edited'
			   AND COALESCE(json_extract(ed.payload_json, '$.redacted'), 0) = 0
			   AND json_extract(ed.payload_json, '$.target_event_id') = e.event_id
			 ORDER BY ed.seq DESC LIMIT 1),
			json_extract(e.payload_json, '$.content'), '')), lower(?)) > 0
			OR instr(lower(e.payload_json), lower(?)) > 0)`)
		args = append(args, q, q)
	}
	fetch := f.Limit * 4
	if fetch < 200 {
		fetch = 200
	}
	if fetch > 500 {
		fetch = 500
	}
	args = append(args, fetch)
	query := `SELECT ` + eventColumns + ` FROM events e
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY e.created_at DESC, e.seq DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*event.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// LatestMessageEdit returns the latest non-redacted edited content for a message.
func (s *Store) LatestMessageEdit(ctx context.Context, communityID, targetEventID string) (string, bool, error) {
	var payload string
	err := s.db.QueryRowContext(ctx,
		`SELECT payload_json FROM events
		 WHERE community_id = ? AND type = 'message.edited'
		   AND COALESCE(json_extract(payload_json, '$.redacted'), 0) = 0
		   AND json_extract(payload_json, '$.target_event_id') = ?
		 ORDER BY seq DESC LIMIT 1`,
		communityID, targetEventID,
	).Scan(&payload)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var p struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return "", false, nil
	}
	return p.Content, true, nil
}

// ListEventsRange returns canonical events with fromSeq < seq <= maxSeq in ascending order.
func (s *Store) ListEventsRange(ctx context.Context, communityID string, fromSeq, maxSeq uint64) ([]*event.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE community_id = ? AND seq > ? AND seq <= ? ORDER BY seq ASC`,
		communityID, fromSeq, maxSeq,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*event.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// GetPinState returns whether targetEventID is currently pinned in channelID.
func (s *Store) GetPinState(ctx context.Context, channelID, targetEventID string) (bool, error) {
	var typ string
	err := s.db.QueryRowContext(ctx,
		`SELECT type FROM events
		 WHERE channel_id = ? AND type IN ('x-linoa-pins.pinned', 'x-linoa-pins.unpinned')
		   AND json_extract(payload_json, '$.target_event_id') = ?
		 ORDER BY seq DESC LIMIT 1`,
		channelID, targetEventID,
	).Scan(&typ)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return typ == "x-linoa-pins.pinned", nil
}

// ListCommunityPinEvents returns pin/unpin events for a community in ascending order.
func (s *Store) ListCommunityPinEvents(ctx context.Context, communityID string) ([]*event.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE community_id = ? AND type IN ('x-linoa-pins.pinned', 'x-linoa-pins.unpinned')
		 ORDER BY seq ASC`,
		communityID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*event.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ListThreadEvents returns the root message, its direct replies, and thread
// content events targeting the root or its replies, ascending by seq.
func (s *Store) ListThreadEvents(ctx context.Context, communityID, channelID, rootEventID string, limit int) ([]*event.Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE community_id = ? AND channel_id = ?
		   AND (
		     (type = 'message.created' AND (event_id = ? OR json_extract(payload_json, '$.reply_to') = ?))
		     OR (
		       type IN ('message.edited', 'message.deleted', 'reaction.added', 'reaction.removed', 'x-linoa-pins.pinned', 'x-linoa-pins.unpinned')
		       AND json_extract(payload_json, '$.target_event_id') IN (
		         SELECT event_id FROM events
		         WHERE community_id = ? AND channel_id = ? AND type = 'message.created'
		           AND (event_id = ? OR json_extract(payload_json, '$.reply_to') = ?)
		       )
		     )
		   )
		 ORDER BY seq ASC LIMIT ?`,
		communityID, channelID, rootEventID, rootEventID, communityID, channelID, rootEventID, rootEventID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*event.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ListMessageEdits returns all message.edited events targeting a message, in order.
func (s *Store) ListMessageEdits(ctx context.Context, communityID, targetEventID string) ([]*event.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE community_id = ? AND type = 'message.edited'
		   AND json_extract(payload_json, '$.target_event_id') = ?
		 ORDER BY seq ASC`,
		communityID, targetEventID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*event.Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
