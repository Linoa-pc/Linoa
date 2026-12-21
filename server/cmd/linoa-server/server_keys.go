package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/studio-nosa/linoa/server/internal/descriptor"
	"github.com/studio-nosa/linoa/server/internal/jcs"
	"github.com/studio-nosa/linoa/server/internal/signing"
	"github.com/studio-nosa/linoa/server/internal/ulid"
)

const keyTimeLayout = "2006-01-02T15:04:05.000Z"

type storedKey struct {
	KeyID         string                    `json:"key_id"`
	PublicKey     string                    `json:"public_key"`
	PrivateKey    string                    `json:"private_key,omitempty"`
	CreatedAt     string                    `json:"created_at"`
	Status        string                    `json:"status"`
	ValidFrom     string                    `json:"valid_from,omitempty"`
	ValidUntil    *string                   `json:"valid_until,omitempty"`
	RevokedAt     *string                   `json:"revoked_at,omitempty"`
	RotationProof *descriptor.RotationProof `json:"rotation_proof,omitempty"`
}

type legacyStoredKey struct {
	KeyID      string `json:"key_id"`
	PublicKey  string `json:"public_key"`
	PrivateKey string `json:"private_key"`
	CreatedAt  string `json:"created_at"`
}

type keyRing struct {
	Keys []*storedKey `json:"keys"`
}

func (k *storedKey) privateKey() (ed25519.PrivateKey, error) {
	b, err := signing.Decode(k.PrivateKey)
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid private key length")
	}
	priv := ed25519.PrivateKey(b)
	if got := signing.PublicKeyToBase64(priv.Public().(ed25519.PublicKey)); got != k.PublicKey {
		return nil, errors.New("public/private key mismatch")
	}
	return priv, nil
}

func saveKeyRing(dir string, ring *keyRing) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	raw, err := json.MarshalIndent(ring, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "server-keys.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	return os.Rename(tmp, path)
}

// loadOrCreateKeyRing loads the server's full signing-key history, migrating
// the legacy single-key file if needed or generating a new root key.
func loadOrCreateKeyRing(dir string) (*keyRing, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	path := filepath.Join(dir, "server-keys.json")
	if raw, err := os.ReadFile(path); err == nil {
		var ring keyRing
		if err := json.Unmarshal(raw, &ring); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if err := ring.validate(); err != nil {
			return nil, fmt.Errorf("invalid key history in %s: %w", path, err)
		}
		return &ring, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	// Migrate the legacy single-key file when present.
	legacyPath := filepath.Join(dir, "server-key.json")
	if raw, err := os.ReadFile(legacyPath); err == nil {
		var legacy legacyStoredKey
		if err := json.Unmarshal(raw, &legacy); err != nil {
			return nil, fmt.Errorf("parse %s: %w", legacyPath, err)
		}
		created := legacy.CreatedAt
		if created == "" {
			created = time.Now().UTC().Format(keyTimeLayout)
		}
		key := &storedKey{
			KeyID:      legacy.KeyID,
			PublicKey:  legacy.PublicKey,
			PrivateKey: legacy.PrivateKey,
			CreatedAt:  created,
			Status:     descriptor.KeyStatusActive,
			ValidFrom:  created,
		}
		if _, err := key.privateKey(); err != nil {
			return nil, fmt.Errorf("invalid key in %s: %w", legacyPath, err)
		}
		ring := &keyRing{Keys: []*storedKey{key}}
		if err := saveKeyRing(dir, ring); err != nil {
			return nil, err
		}
		return ring, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", legacyPath, err)
	}

	pub, priv, err := signing.GenerateKey()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(keyTimeLayout)
	key := &storedKey{
		KeyID:      ulid.New("key"),
		PublicKey:  signing.PublicKeyToBase64(pub),
		PrivateKey: signing.Encode(priv),
		CreatedAt:  now,
		Status:     descriptor.KeyStatusActive,
		ValidFrom:  now,
	}
	ring := &keyRing{Keys: []*storedKey{key}}
	if err := saveKeyRing(dir, ring); err != nil {
		return nil, err
	}
	return ring, nil
}

func (r *keyRing) validate() error {
	if len(r.Keys) == 0 {
		return errors.New("key history is empty")
	}
	active := 0
	seen := map[string]bool{}
	for _, k := range r.Keys {
		if k == nil || k.KeyID == "" || k.PublicKey == "" {
			return errors.New("key record is missing key_id or public_key")
		}
		if seen[k.KeyID] {
			return fmt.Errorf("duplicate key_id %s", k.KeyID)
		}
		seen[k.KeyID] = true
		if k.Status == "" {
			k.Status = descriptor.KeyStatusActive
		}
		if k.ValidFrom == "" {
			k.ValidFrom = k.CreatedAt
		}
		if _, err := signing.PublicKeyFromBase64(k.PublicKey); err != nil {
			return fmt.Errorf("key %s has invalid public key: %w", k.KeyID, err)
		}
		switch k.Status {
		case descriptor.KeyStatusActive:
			active++
			if _, err := k.privateKey(); err != nil {
				return fmt.Errorf("active key %s: %w", k.KeyID, err)
			}
		case descriptor.KeyStatusRetired, descriptor.KeyStatusRevoked:
			// Historical public keys only; private material may be absent.
		default:
			return fmt.Errorf("key %s has invalid status %q", k.KeyID, k.Status)
		}
	}
	if active != 1 {
		return fmt.Errorf("expected exactly one active key, found %d", active)
	}
	return nil
}

func (r *keyRing) active() (*storedKey, error) {
	for _, k := range r.Keys {
		if k.Status == descriptor.KeyStatusActive {
			return k, nil
		}
	}
	return nil, errors.New("no active key in key history")
}

func (r *keyRing) records() []descriptor.KeyRecord {
	out := make([]descriptor.KeyRecord, 0, len(r.Keys))
	for _, k := range r.Keys {
		out = append(out, descriptor.KeyRecord{
			KeyID:         k.KeyID,
			Alg:           signing.AlgEd25519,
			PublicKey:     k.PublicKey,
			Status:        k.Status,
			CreatedAt:     k.CreatedAt,
			ValidFrom:     k.ValidFrom,
			ValidUntil:    k.ValidUntil,
			RevokedAt:     k.RevokedAt,
			RotationProof: k.RotationProof,
		})
	}
	return out
}

// rotate retires the current active key and appends a new active key with a
// rotation proof signed by the previous key. The old key remains valid for an
// overlap window of 25 hours.
func (r *keyRing) rotate(now time.Time) (*storedKey, error) {
	old, err := r.active()
	if err != nil {
		return nil, err
	}
	oldPriv, err := old.privateKey()
	if err != nil {
		return nil, fmt.Errorf("active key: %w", err)
	}
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		return nil, err
	}
	newKeyID := ulid.New("key")
	newPub := signing.PublicKeyToBase64(pub)
	createdAt := now.UTC().Format(keyTimeLayout)
	validFrom := createdAt
	coreObj := map[string]any{
		"kind":           "linoa.key_transition.v1",
		"old_key_id":     old.KeyID,
		"new_key_id":     newKeyID,
		"new_public_key": newPub,
		"created_at":     createdAt,
		"valid_from":     validFrom,
	}
	core, err := jcs.Canonicalize(coreObj)
	if err != nil {
		return nil, err
	}
	proof := &descriptor.RotationProof{
		PreviousKeyID: old.KeyID,
		Alg:           signing.AlgEd25519,
		Value:         signing.SignRaw(oldPriv, core),
	}
	validUntil := now.UTC().Add(25 * time.Hour).Format(keyTimeLayout)
	old.Status = descriptor.KeyStatusRetired
	old.ValidUntil = &validUntil
	old.PrivateKey = ""
	newKey := &storedKey{
		KeyID:         newKeyID,
		PublicKey:     newPub,
		PrivateKey:    signing.Encode(priv),
		CreatedAt:     createdAt,
		Status:        descriptor.KeyStatusActive,
		ValidFrom:     validFrom,
		RotationProof: proof,
	}
	r.Keys = append(r.Keys, newKey)
	return newKey, nil
}

// revokeActive marks the active key as compromised/lost and appends a new root
// key without a rotation proof. Peers cannot verify continuity automatically;
// they must re-trust the new root key manually (TOFU on a fresh trust store).
func (r *keyRing) revokeActive(now time.Time) (*storedKey, error) {
	old, err := r.active()
	if err != nil {
		return nil, err
	}
	pub, priv, err := signing.GenerateKey()
	if err != nil {
		return nil, err
	}
	nowStr := now.UTC().Format(keyTimeLayout)
	old.Status = descriptor.KeyStatusRevoked
	old.RevokedAt = &nowStr
	old.PrivateKey = ""
	newKey := &storedKey{
		KeyID:      ulid.New("key"),
		PublicKey:  signing.PublicKeyToBase64(pub),
		PrivateKey: signing.Encode(priv),
		CreatedAt:  nowStr,
		Status:     descriptor.KeyStatusActive,
		ValidFrom:  nowStr,
	}
	r.Keys = append(r.Keys, newKey)
	return newKey, nil
}
