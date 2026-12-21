package ulid

import (
	"strings"
	"testing"
)

func TestEncodeVectors(t *testing.T) {
	if got := encode([16]byte{}); got != strings.Repeat("0", 26) {
		t.Fatalf("zero vector = %q", got)
	}
	var max [16]byte
	for i := range max {
		max[i] = 0xFF
	}
	want := "7" + strings.Repeat("Z", 25)
	if got := encode(max); got != want {
		t.Fatalf("max vector = %q, want %q", got, want)
	}
}

func TestNew(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		id := New("evt")
		if !ValidID("evt", id) {
			t.Fatalf("invalid id: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id: %q", id)
		}
		seen[id] = true
	}
}

func TestValidate(t *testing.T) {
	if Validate("8ZZZZZZZZZZZZZZZZZZZZZZZZZ") {
		t.Fatal("first char > 7 must be rejected")
	}
	if Validate("01JCKZ8Q4M2X9R7T3V5W6Y8BI0") {
		t.Fatal("I is not in Crockford alphabet")
	}
	if !Validate("01JCKZ8Q4M2X9R7T3V5W6Y8B6H") {
		t.Fatal("known-good ULID rejected")
	}
	if ValidID("com", "evt_01JCKZ8Q4M2X9R7T3V5W6Y8B6H") {
		t.Fatal("prefix mismatch must be rejected")
	}
}
