package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/studio-nosa/linoa/server/internal/core"
)

const powChallengeTTL = 10 * time.Minute

type powChallenge struct {
	Challenge  string
	Difficulty int
	ExpiresAt  time.Time
}

func hasLeadingZeroBits(sum []byte, bits int) bool {
	if bits < 0 {
		return false
	}
	full := bits / 8
	rem := bits % 8
	if full > len(sum) {
		return false
	}
	for i := 0; i < full; i++ {
		if sum[i] != 0 {
			return false
		}
	}
	if rem > 0 {
		if full >= len(sum) {
			return false
		}
		mask := byte(0xff << (8 - rem))
		if sum[full]&mask != 0 {
			return false
		}
	}
	return true
}

func randomPowToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) createPowChallenge() (string, powChallenge, error) {
	challenge, err := randomPowToken(32)
	if err != nil {
		return "", powChallenge{}, err
	}
	idSuffix, err := randomPowToken(16)
	if err != nil {
		return "", powChallenge{}, err
	}
	id := "pow_" + idSuffix
	ch := powChallenge{Challenge: challenge, Difficulty: core.RegistrationPowDifficulty, ExpiresAt: time.Now().Add(powChallengeTTL)}
	now := time.Now()
	s.powMu.Lock()
	if s.powChallenges == nil {
		s.powChallenges = map[string]powChallenge{}
	}
	if len(s.powChallenges) > 1000 {
		for k, v := range s.powChallenges {
			if now.After(v.ExpiresAt) {
				delete(s.powChallenges, k)
			}
		}
		if len(s.powChallenges) > 5000 {
			// Bounded memory under challenge flooding.
			s.powChallenges = map[string]powChallenge{}
		}
	}
	s.powChallenges[id] = ch
	s.powMu.Unlock()
	return id, ch, nil
}

func (s *Server) consumePowChallenge(id, nonce string) bool {
	id = strings.TrimSpace(id)
	nonce = strings.TrimSpace(nonce)
	if id == "" || nonce == "" || len(nonce) > 128 {
		return false
	}
	s.powMu.Lock()
	ch, ok := s.powChallenges[id]
	if ok {
		delete(s.powChallenges, id)
	}
	s.powMu.Unlock()
	if !ok || time.Now().After(ch.ExpiresAt) {
		return false
	}
	sum := sha256.Sum256([]byte(ch.Challenge + ":" + nonce))
	return hasLeadingZeroBits(sum[:], ch.Difficulty)
}

func (s *Server) handlePowChallenge(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetServerSettings(r.Context())
	if err != nil {
		s.writeCoreError(w, err)
		return
	}
	id, ch, err := s.createPowChallenge()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "failed to create proof-of-work challenge")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"required":     settings.PowEnabled,
		"challenge_id": id,
		"challenge":    ch.Challenge,
		"difficulty":   ch.Difficulty,
		"expires_at":   formatTime(ch.ExpiresAt),
	})
}
