// Package event implements the Linoa v0.2 canonical event model: payload-hash
// commitments, origin/actor/authority signatures, verification, and verifiable
// redaction.
package event

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
)

const (
	KindOriginSignature  = "linoa.origin_signature.v1"
	KindActorSignature   = "linoa.actor_signature.v1"
	KindEventSignature   = "linoa.event_signature.v1"
	RoleAuthority        = "authority"
	RoleReplica          = "replica"
	RedactedMarkerJSON   = `{"redacted":true}`
	RedactedPayloadValue = true
)

// Signature is used for origin_signature (signer is a server name).
type Signature struct {
	Signer string `json:"signer"`
	KeyID  string `json:"key_id"`
	Alg    string `json:"alg"`
	Value  string `json:"value"`
}

// ActorSignature is signed by a user's identity key (key_id is an ikey_ ID).
type ActorSignature struct {
	KeyID string `json:"key_id"`
	Alg   string `json:"alg"`
	Value string `json:"value"`
}

// AuthoritySignature is an entry in Event.Signatures.
type AuthoritySignature struct {
	Role   string `json:"role"`
	Signer string `json:"signer"`
	KeyID  string `json:"key_id"`
	Alg    string `json:"alg"`
	Value  string `json:"value"`
}

// Event is the canonical event envelope.
type Event struct {
	EventID         string               `json:"event_id"`
	CommunityID     string               `json:"community_id"`
	Seq             uint64               `json:"seq"`
	Type            string               `json:"type"`
	Actor           string               `json:"actor"`
	OriginServer    string               `json:"origin_server"`
	OriginEpoch     string               `json:"origin_epoch"`
	OriginSeq       uint64               `json:"origin_seq"`
	ChannelID       *string              `json:"channel_id,omitempty"`
	CreatedAt       string               `json:"created_at"`
	Payload         json.RawMessage      `json:"payload"`
	PayloadSHA256   string               `json:"payload_sha256"`
	OriginSignature Signature            `json:"origin_signature"`
	ActorSignature  *ActorSignature      `json:"actor_signature,omitempty"`
	Signatures      []AuthoritySignature `json:"signatures"`
}

type originCore struct {
	Kind          string  `json:"kind"`
	Type          string  `json:"type"`
	Actor         string  `json:"actor"`
	OriginServer  string  `json:"origin_server"`
	OriginEpoch   string  `json:"origin_epoch"`
	OriginSeq     uint64  `json:"origin_seq"`
	ChannelID     *string `json:"channel_id"`
	CreatedAt     string  `json:"created_at"`
	PayloadSHA256 string  `json:"payload_sha256"`
}

type authorityCore struct {
	Kind            string          `json:"kind"`
	EventID         string          `json:"event_id"`
	CommunityID     string          `json:"community_id"`
	Seq             uint64          `json:"seq"`
	Type            string          `json:"type"`
	Actor           string          `json:"actor"`
	OriginServer    string          `json:"origin_server"`
	OriginEpoch     string          `json:"origin_epoch"`
	OriginSeq       uint64          `json:"origin_seq"`
	ChannelID       *string         `json:"channel_id"`
	CreatedAt       string          `json:"created_at"`
	PayloadSHA256   string          `json:"payload_sha256"`
	OriginSignature Signature       `json:"origin_signature"`
	ActorSignature  *ActorSignature `json:"actor_signature"`
}

// PayloadHash returns the lowercase hex SHA-256 of JCS(payload).
func PayloadHash(payload json.RawMessage) (string, error) {
	if len(payload) == 0 {
		return "", errors.New("event: empty payload")
	}
	canon, err := jcs.CanonicalizeJSON(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// IsRedacted reports whether payload is exactly {"redacted": true}.
func IsRedacted(payload json.RawMessage) bool {
	canon, err := jcs.CanonicalizeJSON(payload)
	return err == nil && string(canon) == RedactedMarkerJSON
}

// SetPayloadHash computes and stores ev.PayloadSHA256.
func SetPayloadHash(ev *Event) error {
	h, err := PayloadHash(ev.Payload)
	if err != nil {
		return err
	}
	ev.PayloadSHA256 = h
	return nil
}

// ValidatePayload checks that the payload either matches payload_sha256 or is
// the canonical redaction marker.
func ValidatePayload(ev *Event) error {
	if ev.PayloadSHA256 == "" || len(ev.PayloadSHA256) != 64 {
		return errors.New("event: missing or malformed payload_sha256")
	}
	h, err := PayloadHash(ev.Payload)
	if err == nil && h == ev.PayloadSHA256 {
		return nil
	}
	if IsRedacted(ev.Payload) {
		return nil
	}
	return errors.New("event: payload does not match payload_sha256 and is not a redaction marker")
}

// Redact replaces the payload with the redaction marker while preserving
// payload_sha256 and all signatures.
func (ev *Event) Redact() {
	ev.Payload = json.RawMessage(RedactedMarkerJSON)
}

func originCoreFor(ev *Event, kind string) originCore {
	return originCore{
		Kind:          kind,
		Type:          ev.Type,
		Actor:         ev.Actor,
		OriginServer:  ev.OriginServer,
		OriginEpoch:   ev.OriginEpoch,
		OriginSeq:     ev.OriginSeq,
		ChannelID:     ev.ChannelID,
		CreatedAt:     ev.CreatedAt,
		PayloadSHA256: ev.PayloadSHA256,
	}
}

// actorCore binds the user's identity-key signature to the content event
// intent the client can compute before submitting. Server-assigned origin
// fields (epoch, origin_seq, created_at, event_id, community seq) are
// deliberately excluded.
type actorCore struct {
	Kind          string  `json:"kind"`
	Type          string  `json:"type"`
	Actor         string  `json:"actor"`
	ChannelID     *string `json:"channel_id"`
	PayloadSHA256 string  `json:"payload_sha256"`
}

func actorCoreFor(ev *Event) actorCore {
	return actorCore{
		Kind:          KindActorSignature,
		Type:          ev.Type,
		Actor:         ev.Actor,
		ChannelID:     ev.ChannelID,
		PayloadSHA256: ev.PayloadSHA256,
	}
}

func authorityCoreFor(ev *Event) authorityCore {
	return authorityCore{
		Kind:            KindEventSignature,
		EventID:         ev.EventID,
		CommunityID:     ev.CommunityID,
		Seq:             ev.Seq,
		Type:            ev.Type,
		Actor:           ev.Actor,
		OriginServer:    ev.OriginServer,
		OriginEpoch:     ev.OriginEpoch,
		OriginSeq:       ev.OriginSeq,
		ChannelID:       ev.ChannelID,
		CreatedAt:       ev.CreatedAt,
		PayloadSHA256:   ev.PayloadSHA256,
		OriginSignature: ev.OriginSignature,
		ActorSignature:  ev.ActorSignature,
	}
}

// SignOrigin signs the candidate core with the origin server's key.
func SignOrigin(ev *Event, keyID string, priv ed25519.PrivateKey) error {
	core, err := jcs.Canonicalize(originCoreFor(ev, KindOriginSignature))
	if err != nil {
		return err
	}
	ev.OriginSignature = Signature{
		Signer: ev.OriginServer,
		KeyID:  keyID,
		Alg:    signing.AlgEd25519,
		Value:  signing.SignRaw(priv, core),
	}
	return nil
}

// VerifyOrigin verifies ev.OriginSignature against pub.
func VerifyOrigin(ev *Event, pub ed25519.PublicKey) error {
	if ev.OriginSignature.Signer != ev.OriginServer {
		return errors.New("event: origin_signature signer does not match origin_server")
	}
	if ev.OriginSignature.Alg != signing.AlgEd25519 {
		return errors.New("event: unsupported origin signature algorithm")
	}
	core, err := jcs.Canonicalize(originCoreFor(ev, KindOriginSignature))
	if err != nil {
		return err
	}
	return signing.VerifyRaw(pub, core, ev.OriginSignature.Value)
}

// SignActor signs the content event intent with the user's identity key.
func SignActor(ev *Event, keyID string, priv ed25519.PrivateKey) error {
	core, err := jcs.Canonicalize(actorCoreFor(ev))
	if err != nil {
		return err
	}
	ev.ActorSignature = &ActorSignature{
		KeyID: keyID,
		Alg:   signing.AlgEd25519,
		Value: signing.SignRaw(priv, core),
	}
	return nil
}

// VerifyActor verifies ev.ActorSignature against the actor's identity key.
func VerifyActor(ev *Event, pub ed25519.PublicKey) error {
	if ev.ActorSignature == nil {
		return errors.New("event: actor_signature missing")
	}
	if ev.ActorSignature.Alg != signing.AlgEd25519 {
		return errors.New("event: unsupported actor signature algorithm")
	}
	core, err := jcs.Canonicalize(actorCoreFor(ev))
	if err != nil {
		return err
	}
	return signing.VerifyRaw(pub, core, ev.ActorSignature.Value)
}

// SignAuthority sets the host authority signature. In v0.2 host mode the
// signatures array contains exactly this one entry.
func SignAuthority(ev *Event, signer, keyID string, priv ed25519.PrivateKey) error {
	core, err := jcs.Canonicalize(authorityCoreFor(ev))
	if err != nil {
		return err
	}
	ev.Signatures = []AuthoritySignature{{
		Role:   RoleAuthority,
		Signer: signer,
		KeyID:  keyID,
		Alg:    signing.AlgEd25519,
		Value:  signing.SignRaw(priv, core),
	}}
	return nil
}

// VerifyAuthority verifies the single authority signature against pub.
// If signer is non-empty, the signature's signer must equal it.
func VerifyAuthority(ev *Event, signer string, pub ed25519.PublicKey) error {
	var found *AuthoritySignature
	count := 0
	for i := range ev.Signatures {
		if ev.Signatures[i].Role == RoleAuthority {
			count++
			found = &ev.Signatures[i]
		}
	}
	if count != 1 {
		return fmt.Errorf("event: expected exactly one authority signature, found %d", count)
	}
	if signer != "" && found.Signer != signer {
		return errors.New("event: authority signer does not match expected authority host")
	}
	if found.Alg != signing.AlgEd25519 {
		return errors.New("event: unsupported authority signature algorithm")
	}
	core, err := jcs.Canonicalize(authorityCoreFor(ev))
	if err != nil {
		return err
	}
	return signing.VerifyRaw(pub, core, found.Value)
}

// Verify checks payload integrity/redaction, the authority signature, and the
// origin signature. Actor signatures are verified separately via VerifyActor.
func Verify(ev *Event, authorityHost string, authorityPub, originPub ed25519.PublicKey) error {
	if err := ValidatePayload(ev); err != nil {
		return err
	}
	if err := VerifyAuthority(ev, authorityHost, authorityPub); err != nil {
		return err
	}
	if err := VerifyOrigin(ev, originPub); err != nil {
		return err
	}
	return nil
}
