package auth

import (
	"strings"
	"testing"
)

func TestPasswordHashAndVerify(t *testing.T) {
	const pw = "correct horse battery staple"
	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "argon2id$v=19$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	if ok, err := VerifyPassword(hash, pw); err != nil || !ok {
		t.Fatalf("verify failed: ok=%v err=%v", ok, err)
	}
	if ok, err := VerifyPassword(hash, pw+"x"); err != nil || ok {
		t.Fatalf("wrong password accepted: ok=%v err=%v", ok, err)
	}
	// Different salts produce different hashes.
	hash2, _ := HashPassword(pw)
	if hash == hash2 {
		t.Fatal("hashes must differ due to random salts")
	}
}

func TestValidatePassword(t *testing.T) {
	if err := ValidatePassword("12345"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := ValidatePassword(strings.Repeat("a", 6)); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePassword(strings.Repeat("a", 257)); err == nil {
		t.Fatal("too-long password accepted")
	}
}

func TestTokens(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewToken()
	if a == b {
		t.Fatal("tokens must be random")
	}
	if len(a) != 43 { // 32 bytes base64url
		t.Fatalf("unexpected token length: %d", len(a))
	}
	if HashToken(a) == a || len(HashToken(a)) != 64 {
		t.Fatalf("bad token hash: %q", HashToken(a))
	}
	code, err := RecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 24 || strings.Count(code, "-") != 4 {
		t.Fatalf("bad recovery code format: %q", code)
	}
}
