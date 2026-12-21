package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/studio-nosa/linoa/server/internal/event"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

// appendEventTx builds, signs, sequences, and inserts a canonical event plus
// advances the community's latest_seq and the server's origin_seq counter.
func (s *Service) appendEventTx(ctx context.Context, tx *sql.Tx, communityID, typ, actor string, channelID *string, payload any, now string) (*event.Event, error) {
	return s.appendEventInternalTx(ctx, tx, communityID, typ, actor, channelID, payload, now, false, nil)
}

func (s *Service) appendEventWithActorTx(ctx context.Context, tx *sql.Tx, communityID, typ, actor string, channelID *string, payload any, now string, actorSig *event.ActorSignature) (*event.Event, error) {
	return s.appendEventInternalTx(ctx, tx, communityID, typ, actor, channelID, payload, now, false, actorSig)
}

func (s *Service) appendEventAllowFrozenTx(ctx context.Context, tx *sql.Tx, communityID, typ, actor string, channelID *string, payload any, now string) (*event.Event, error) {
	return s.appendEventInternalTx(ctx, tx, communityID, typ, actor, channelID, payload, now, true, nil)
}

func (s *Service) appendEventInternalTx(ctx context.Context, tx *sql.Tx, communityID, typ, actor string, channelID *string, payload any, now string, allowFrozen bool, actorSig *event.ActorSignature) (*event.Event, error) {
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("core: marshal payload: %w", err)
	}
	payloadHash, err := event.PayloadHash(payloadBytes)
	if err != nil {
		return nil, err
	}

	var epoch string
	var nextSeq uint64
	if err := tx.QueryRowContext(ctx, `SELECT epoch, next_seq FROM origin_state WHERE id = 1`).Scan(&epoch, &nextSeq); err != nil {
		return nil, fmt.Errorf("core: read origin state: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE origin_state SET next_seq = ? WHERE id = 1`, nextSeq+1); err != nil {
		return nil, fmt.Errorf("core: advance origin seq: %w", err)
	}

	var authHost string
	var latest uint64
	var frozen int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(authority_host, ''), latest_seq, frozen FROM communities WHERE community_id = ?`, communityID).Scan(&authHost, &latest, &frozen); err != nil {
		return nil, fmt.Errorf("core: read community seq: %w", err)
	}
	if authHost != "" && authHost != s.serverName {
		return nil, fmt.Errorf("%w: cannot mutate a remote community directly", ErrForbidden)
	}
	if frozen != 0 && !allowFrozen {
		return nil, ErrFrozen
	}
	seq := latest + 1

	ev := &event.Event{
		EventID:        ulid.New("evt"),
		CommunityID:    communityID,
		Seq:            seq,
		Type:           typ,
		Actor:          actor,
		OriginServer:   s.serverName,
		OriginEpoch:    epoch,
		OriginSeq:      nextSeq,
		ChannelID:      channelID,
		CreatedAt:      now,
		Payload:        payloadBytes,
		PayloadSHA256:  payloadHash,
		ActorSignature: actorSig,
	}
	if err := event.SignOrigin(ev, s.keyID, s.priv); err != nil {
		return nil, err
	}
	if err := event.SignAuthority(ev, s.serverName, s.keyID, s.priv); err != nil {
		return nil, err
	}

	originSigJSON, err := json.Marshal(ev.OriginSignature)
	if err != nil {
		return nil, err
	}
	var actorSigJSON any
	if ev.ActorSignature != nil {
		b, err := json.Marshal(ev.ActorSignature)
		if err != nil {
			return nil, err
		}
		actorSigJSON = string(b)
	}
	sigsJSON, err := json.Marshal(ev.Signatures)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (event_id, community_id, seq, type, actor, origin_server, origin_epoch, origin_seq, channel_id, created_at, payload_json, payload_sha256, origin_signature_json, actor_signature_json, signatures_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.EventID, ev.CommunityID, ev.Seq, ev.Type, ev.Actor, ev.OriginServer, ev.OriginEpoch, ev.OriginSeq,
		nullableStr(ev.ChannelID), ev.CreatedAt, string(ev.Payload), ev.PayloadSHA256, string(originSigJSON), actorSigJSON, string(sigsJSON),
	); err != nil {
		return nil, fmt.Errorf("core: insert event: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE communities SET latest_seq = ? WHERE community_id = ?`, seq, communityID); err != nil {
		return nil, fmt.Errorf("core: update latest_seq: %w", err)
	}
	if err := s.enqueueDeliveriesTx(ctx, tx, communityID, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// redactTargetTx replaces the payload of the target message.created event and
// all of its message.edited events with the redaction marker.
func (s *Service) redactTargetTx(ctx context.Context, tx *sql.Tx, communityID, targetEventID string) error {
	ids := []string{targetEventID}
	rows, err := tx.QueryContext(ctx, `SELECT event_id, payload_json FROM events WHERE community_id = ? AND type = 'message.edited'`, communityID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			rows.Close()
			return err
		}
		var p struct {
			TargetEventID string `json:"target_event_id"`
		}
		if err := json.Unmarshal([]byte(payload), &p); err == nil && p.TargetEventID == targetEventID {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE events SET payload_json = ? WHERE event_id = ? AND community_id = ?`,
			event.RedactedMarkerJSON, id, communityID,
		); err != nil {
			return err
		}
	}
	return nil
}
