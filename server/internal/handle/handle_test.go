package handle

import "testing"

func TestValidateUserLocalpart(t *testing.T) {
	good := []string{"alice", "bob-1", "a.b_c", "user0"}
	for _, s := range good {
		if err := ValidateUserLocalpart(s); err != nil {
			t.Errorf("%q rejected: %v", s, err)
		}
	}
	bad := []string{"", "Alice", "-alice", "alice!", "this-localpart-is-way-too-long-to-be-valid", "admin", "me", "system"}
	for _, s := range bad {
		if err := ValidateUserLocalpart(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestValidateCommunityLocalpart(t *testing.T) {
	if err := ValidateCommunityLocalpart("gaming"); err != nil {
		t.Fatal(err)
	}
	// "admin" is reserved for users but allowed for communities per spec.
	if err := ValidateCommunityLocalpart("admin"); err != nil {
		t.Fatalf("admin community rejected: %v", err)
	}
	if err := ValidateCommunityLocalpart("linoa"); err == nil {
		t.Fatal("reserved community localpart accepted")
	}
}

func TestNormalizeAndSplit(t *testing.T) {
	if got := NormalizeLocalpart("  Alice "); got != "alice" {
		t.Fatalf("got %q", got)
	}
	lp, srv, ok := Split("bob@server-b.example")
	if !ok || lp != "bob" || srv != "server-b.example" {
		t.Fatalf("split failed: %q %q %v", lp, srv, ok)
	}
	if _, _, ok := Split("nope"); ok {
		t.Fatal("invalid handle accepted")
	}
	if Format("bob", "s.example") != "bob@s.example" {
		t.Fatal("format mismatch")
	}
}
