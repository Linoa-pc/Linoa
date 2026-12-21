package auth

import (
	"strings"
	"testing"
	"time"
)

func TestTOTPCodeVectors(t *testing.T) {
	// RFC 6238 test secret: ASCII "12345678901234567890"
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	code, err := TOTPCode(secret, time.Unix(59, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Fatalf("code at t=59 = %s, want 287082", code)
	}
	code, err = TOTPCode(secret, time.Unix(1111111109, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if code != "081804" {
		t.Fatalf("code at t=1111111109 = %s, want 081804", code)
	}
}

func TestVerifyTOTPWindow(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, _ := TOTPCode(secret, now)
	if !VerifyTOTP(secret, code, now) {
		t.Fatal("current code rejected")
	}
	if !VerifyTOTP(secret, code, now.Add(25*time.Second)) {
		t.Fatal("previous-step code should be accepted within skew")
	}
	bad, _ := TOTPCode(secret, now.Add(90*time.Second))
	if VerifyTOTP(secret, bad, now) {
		t.Fatal("far-future code accepted")
	}
	if VerifyTOTP(secret, "abcdef", now) {
		t.Fatal("non-numeric code accepted")
	}
}

func TestRecoveryCodeNormalization(t *testing.T) {
	code, err := RecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	norm := NormalizeRecoveryCode(strings.ToLower(strings.ReplaceAll(code, "-", " ")))
	if len(norm) != 20 {
		t.Fatalf("normalized code length = %d (%q)", len(norm), norm)
	}
	if norm != NormalizeRecoveryCode(code) {
		t.Fatal("normalization not stable")
	}
}

func TestTOTPURI(t *testing.T) {
	uri := TOTPURI("Linoa", "alice@server-a.example", "ABCDEF")
	if !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "secret=ABCDEF") || !strings.Contains(uri, "issuer=Linoa") {
		t.Fatalf("unexpected uri: %s", uri)
	}
}
