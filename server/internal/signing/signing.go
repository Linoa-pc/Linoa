// Package signing implements Ed25519 signing primitives, Linoa S2S request
// signatures, and helpers shared by descriptors and events.
package signing

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	AlgEd25519 = "ed25519"

	HeaderServer    = "Linoa-Server"
	HeaderKeyID     = "Linoa-Key-Id"
	HeaderTimestamp = "Linoa-Timestamp"
	HeaderSignature = "Linoa-Signature"
	HeaderVersion   = "Linoa-Version"

	S2SSignatureVersion = "linoa-s2s-v1"
)

// Encode encodes bytes as unpadded base64url.
func Encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Decode decodes unpadded base64url.
func Decode(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

// GenerateKey generates an Ed25519 key pair.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// SignRaw signs msg and returns an unpadded base64url signature.
func SignRaw(priv ed25519.PrivateKey, msg []byte) string {
	return Encode(ed25519.Sign(priv, msg))
}

// VerifyRaw verifies an unpadded base64url signature over msg.
func VerifyRaw(pub ed25519.PublicKey, msg []byte, sig string) error {
	b, err := Decode(sig)
	if err != nil {
		return fmt.Errorf("signing: invalid base64url signature: %w", err)
	}
	if len(b) != ed25519.SignatureSize {
		return errors.New("signing: invalid signature length")
	}
	if !ed25519.Verify(pub, msg, b) {
		return errors.New("signing: signature verification failed")
	}
	return nil
}

// PublicKeyToBase64 returns the raw public key as unpadded base64url.
func PublicKeyToBase64(pub ed25519.PublicKey) string { return Encode(pub) }

// PublicKeyFromBase64 parses a raw 32-byte Ed25519 public key.
func PublicKeyFromBase64(s string) (ed25519.PublicKey, error) {
	b, err := Decode(s)
	if err != nil {
		return nil, fmt.Errorf("signing: invalid base64url public key: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, errors.New("signing: invalid public key length")
	}
	return ed25519.PublicKey(b), nil
}

// BodySHA256 returns the lowercase hex SHA-256 of body, or "-" for an empty body.
func BodySHA256(body []byte) string {
	if len(body) == 0 {
		return "-"
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// RequestSigningString builds the linoa-s2s-v1 signing string.
func RequestSigningString(method, pathAndQuery, server, keyID, timestamp string, body []byte) string {
	return strings.Join([]string{
		S2SSignatureVersion,
		strings.ToUpper(method),
		pathAndQuery,
		server,
		keyID,
		timestamp,
		BodySHA256(body),
	}, "\n")
}

// SignRequest returns an unpadded base64url signature for a federation request.
func SignRequest(priv ed25519.PrivateKey, method, pathAndQuery, server, keyID, timestamp string, body []byte) string {
	return SignRaw(priv, []byte(RequestSigningString(method, pathAndQuery, server, keyID, timestamp, body)))
}

// VerifyRequest verifies a federation request signature.
func VerifyRequest(pub ed25519.PublicKey, sig, method, pathAndQuery, server, keyID, timestamp string, body []byte) error {
	return VerifyRaw(pub, []byte(RequestSigningString(method, pathAndQuery, server, keyID, timestamp, body)), sig)
}
