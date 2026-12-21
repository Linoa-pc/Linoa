package servername

import "testing"

func TestNormalize(t *testing.T) {
	good := map[string]string{
		"linoa-test.studio-nosa.live":  "linoa-test.studio-nosa.live",
		"LINOA-TEST.Studio-NOSA.live.": "linoa-test.studio-nosa.live",
		"localhost:8081":               "localhost:8081",
		"example.com:443":              "example.com",
		"example.com:80":               "example.com",
		"127.0.0.1:8080":               "127.0.0.1:8080",
		"  Example.COM  ":              "example.com",
	}
	for in, want := range good {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Fatalf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{"", "http://example.com", "example.com/path", "user@example.com", "exa mple.com", "-bad.com", "example..com", "localhost:99999", "example.com:0", "a:b:c"}
	for _, in := range bad {
		if got, err := Normalize(in); err == nil {
			t.Fatalf("Normalize(%q) succeeded = %q; want error", in, got)
		}
	}
}
