// Package ulid implements the prefixed ULID identifiers used by Linoa Protocol.
package ulid

import (
	"crypto/rand"
	"crypto/sha256"
	"math/big"
	"strings"
	"time"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var radix = big.NewInt(32)

// New returns "<prefix>_<ULID>" using the current time and cryptographic randomness.
func New(prefix string) string {
	return prefix + "_" + NewULID()
}

// NewULID returns a bare 26-character Crockford Base32 ULID.
func NewULID() string {
	return encode(newBytes())
}

func newBytes() [16]byte {
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	if _, err := rand.Read(b[6:]); err != nil {
		panic("linoa/ulid: crypto/rand failed: " + err.Error())
	}
	return b
}

func encode(b [16]byte) string {
	x := new(big.Int).SetBytes(b[:])
	mod := new(big.Int)
	var out [26]byte
	for i := 25; i >= 0; i-- {
		x.DivMod(x, radix, mod)
		out[i] = alphabet[mod.Int64()]
	}
	return string(out[:])
}

// Deterministic returns "<prefix>_<ULID>" derived from seed. Used where a
// retry must reuse the same identifier (e.g., idempotent envelope submission).
func Deterministic(prefix, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	var b [16]byte
	copy(b[:], sum[:16])
	return prefix + "_" + encode(b)
}

// Validate reports whether s is a well-formed 26-character ULID.
func Validate(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < 26; i++ {
		if strings.IndexByte(alphabet, s[i]) < 0 {
			return false
		}
	}
	// 128 bits do not fit in 26*5=130 bits; the two leading bits must be zero.
	return s[0] <= '7'
}

// ValidID reports whether id has the form "<prefix>_<ULID>".
func ValidID(prefix, id string) bool {
	p, rest, ok := strings.Cut(id, "_")
	return ok && p == prefix && Validate(rest)
}
