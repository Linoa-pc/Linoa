// Package descriptor implements the Linoa server descriptor
// (/.well-known/linoa) and its signing/verification rules.
package descriptor

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
)

type Software struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Repository string `json:"repository,omitempty"`
}

type Protocol struct {
	Name     string   `json:"name"`
	Versions []string `json:"versions"`
	Features []string `json:"features"`
}

type Endpoints struct {
	API        string `json:"api"`
	Federation string `json:"federation"`
	Gateway    string `json:"gateway"`
}

type Registration struct {
	Mode                      string `json:"mode"`
	EmailVerificationRequired bool   `json:"email_verification_required,omitempty"`
	CaptchaRequired           bool   `json:"captcha_required,omitempty"`
	ProofOfWorkRequired       bool   `json:"proof_of_work_required,omitempty"`
	ProofOfWorkDifficulty     int    `json:"proof_of_work_difficulty,omitempty"`
}

type E2EE struct {
	Protocol     string   `json:"protocol"`
	CipherSuites []string `json:"cipher_suites"`
}

type RotationProof struct {
	PreviousKeyID string `json:"previous_key_id"`
	Alg           string `json:"alg"`
	Value         string `json:"value"`
}

type KeyRecord struct {
	KeyID         string         `json:"key_id"`
	Alg           string         `json:"alg"`
	PublicKey     string         `json:"public_key"`
	Status        string         `json:"status"`
	CreatedAt     string         `json:"created_at,omitempty"`
	ValidFrom     string         `json:"valid_from,omitempty"`
	ValidUntil    *string        `json:"valid_until"`
	RevokedAt     *string        `json:"revoked_at"`
	RotationProof *RotationProof `json:"rotation_proof"`
}

type Limits struct {
	MaxEventBytes            int `json:"max_event_bytes,omitempty"`
	MaxMessageChars          int `json:"max_message_chars,omitempty"`
	MaxAttachmentsPerMessage int `json:"max_attachments_per_message,omitempty"`
	MaxAttachmentBytes       int `json:"max_attachment_bytes,omitempty"`
	EventsPageMax            int `json:"events_page_max,omitempty"`
	GatewayReplayMax         int `json:"gateway_replay_max,omitempty"`
}

type Signature struct {
	KeyID string `json:"key_id"`
	Alg   string `json:"alg"`
	Value string `json:"value"`
}

type Descriptor struct {
	Server        string        `json:"server"`
	DisplayName   string        `json:"display_name,omitempty"`
	Description   string        `json:"description,omitempty"`
	Software      *Software     `json:"software,omitempty"`
	Protocol      Protocol      `json:"protocol"`
	Endpoints     Endpoints     `json:"endpoints"`
	Registration  *Registration `json:"registration,omitempty"`
	E2EE          *E2EE         `json:"e2ee,omitempty"`
	Keys          []KeyRecord   `json:"keys"`
	Limits        *Limits       `json:"limits,omitempty"`
	SetupRequired bool          `json:"setup_required,omitempty"`
	Signature     *Signature    `json:"signature,omitempty"`
}

const (
	KeyStatusActive  = "active"
	KeyStatusRetired = "retired"
	KeyStatusRevoked = "revoked"
)

// Sign signs d in place. The signature covers JCS(d) with the signature member removed.
func Sign(d *Descriptor, keyID string, priv ed25519.PrivateKey) error {
	d.Signature = nil
	raw, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("descriptor: marshal: %w", err)
	}
	core, err := jcs.CanonicalizeJSON(raw)
	if err != nil {
		return err
	}
	d.Signature = &Signature{
		KeyID: keyID,
		Alg:   signing.AlgEd25519,
		Value: signing.SignRaw(priv, core),
	}
	return nil
}

// Verify verifies d's signature using a key listed in d.Keys.
func Verify(d *Descriptor) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("descriptor: marshal: %w", err)
	}
	return VerifyRaw(raw)
}

// VerifyRaw verifies a raw descriptor JSON document. Unknown fields are preserved
// for canonicalization because verification happens on the raw map.
func VerifyRaw(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return fmt.Errorf("descriptor: decode: %w", err)
	}
	sigObj, ok := m["signature"].(map[string]any)
	if !ok {
		return errors.New("descriptor: missing signature")
	}
	keyID, _ := sigObj["key_id"].(string)
	alg, _ := sigObj["alg"].(string)
	value, _ := sigObj["value"].(string)
	if keyID == "" || alg != signing.AlgEd25519 || value == "" {
		return errors.New("descriptor: malformed signature")
	}

	var d Descriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		return fmt.Errorf("descriptor: decode: %w", err)
	}
	var key *KeyRecord
	for i := range d.Keys {
		if d.Keys[i].KeyID == keyID {
			key = &d.Keys[i]
			break
		}
	}
	if key == nil {
		return fmt.Errorf("descriptor: signing key %q not listed in keys", keyID)
	}
	if key.Status == KeyStatusRevoked {
		return fmt.Errorf("descriptor: signing key %q is revoked", keyID)
	}
	if key.Alg != signing.AlgEd25519 {
		return fmt.Errorf("descriptor: unsupported key algorithm %q", key.Alg)
	}
	pub, err := signing.PublicKeyFromBase64(key.PublicKey)
	if err != nil {
		return err
	}

	delete(m, "signature")
	core, err := jcs.Canonicalize(m)
	if err != nil {
		return err
	}
	return signing.VerifyRaw(pub, core, value)
}

// KeyValidAt checks whether k may verify a request signature at time at:
// active or retired keys within [valid_from, valid_until]; revoked keys never.
func KeyValidAt(k KeyRecord, at time.Time) error {
	if k.Status == KeyStatusRevoked {
		return errors.New("descriptor: key is revoked")
	}
	if k.ValidFrom != "" {
		vf, err := time.Parse(time.RFC3339Nano, k.ValidFrom)
		if err != nil {
			return fmt.Errorf("descriptor: invalid valid_from: %w", err)
		}
		if at.Before(vf.Add(-300 * time.Second)) {
			return errors.New("descriptor: key not yet valid")
		}
	}
	if k.ValidUntil != nil && *k.ValidUntil != "" {
		vu, err := time.Parse(time.RFC3339Nano, *k.ValidUntil)
		if err != nil {
			return fmt.Errorf("descriptor: invalid valid_until: %w", err)
		}
		if at.After(vu.Add(300 * time.Second)) {
			return errors.New("descriptor: key expired")
		}
	}
	return nil
}

// KeyValidForEvent checks a key against an event signing time. Revoked keys are
// accepted only for signatures made at or before revoked_at.
func KeyValidForEvent(k KeyRecord, at time.Time) error {
	if k.Status == KeyStatusRevoked {
		if k.RevokedAt == nil || *k.RevokedAt == "" {
			return errors.New("descriptor: revoked key has no revoked_at")
		}
		ra, err := time.Parse(time.RFC3339Nano, *k.RevokedAt)
		if err != nil {
			return fmt.Errorf("descriptor: invalid revoked_at: %w", err)
		}
		if at.After(ra.Add(300 * time.Second)) {
			return errors.New("descriptor: event signed after key revocation")
		}
		return nil
	}
	return KeyValidAt(k, at)
}
