package jcs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCanonicalizePayload(t *testing.T) {
	raw := []byte(`{
		"content": "Hello from Server B!",
		"reply_to": null,
		"attachments": [],
		"mentions": [],
		"mention_roles": [],
		"mention_everyone": false
	}`)
	got, err := CanonicalizeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"attachments":[],"content":"Hello from Server B!","mention_everyone":false,"mention_roles":[],"mentions":[],"reply_to":null}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestKeyOrderingAndEscapes(t *testing.T) {
	v := map[string]any{
		"b": true,
		"a": "line\nbreak\t\"quoted\"\\backslash",
		"c": "\x01\u00e9",
		"d": []any{nil, jsonNumber("1"), jsonNumber("2.5")},
	}
	got, err := Canonicalize(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":"line\nbreak\t\"quoted\"\\backslash","b":true,"c":"\u0001é","d":[null,1,2.5]}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestNumbers(t *testing.T) {
	cases := map[string]string{
		"-0":      "0",
		"1e3":     "1000",
		"100000":  "100000",
		"1e21":    "1e+21",
		"1e-7":    "1e-7",
		"1.5e-7":  "1.5e-7",
		"123.450": "123.45",
	}
	for in, want := range cases {
		got, err := CanonicalizeJSON([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if string(got) != want {
			t.Errorf("%s => %s, want %s", in, got, want)
		}
	}
}

func TestTrailingDataRejected(t *testing.T) {
	if _, err := CanonicalizeJSON([]byte(`{} {}`)); err == nil {
		t.Fatal("expected error for trailing data")
	}
}

func jsonNumber(s string) any {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		panic(err)
	}
	return v
}
