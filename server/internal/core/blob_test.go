package core

import (
	"bytes"
	"crypto/rand"
	"os"
	"strings"
	"testing"
)

func TestBlobCompressionRoundTrip(t *testing.T) {
	s := &Service{mediaDir: t.TempDir()}

	compressible := []byte(strings.Repeat("linoa federation attachment compression test\n", 200))
	if err := s.writeBlob("att_compress", compressible); err != nil {
		t.Fatal(err)
	}
	rawFile, err := os.ReadFile(s.blobPath("att_compress"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(rawFile, blobMagic) || rawFile[len(blobMagic)] != blobEncodingGzip {
		t.Fatalf("expected gzip encoding, header=%q", rawFile[:5])
	}
	if len(rawFile) >= len(compressible) {
		t.Fatalf("compressed file (%d bytes) is not smaller than original (%d bytes)", len(rawFile), len(compressible))
	}
	got, err := s.readBlob("att_compress")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, compressible) {
		t.Fatal("decompressed bytes differ from original")
	}

	// Small and incompressible data stays raw.
	incompressible := make([]byte, 1024)
	if _, err := rand.Read(incompressible); err != nil {
		t.Fatal(err)
	}
	if err := s.writeBlob("att_raw", incompressible); err != nil {
		t.Fatal(err)
	}
	rawFile, _ = os.ReadFile(s.blobPath("att_raw"))
	if !bytes.HasPrefix(rawFile, blobMagic) || rawFile[len(blobMagic)] != blobEncodingRaw {
		t.Fatalf("expected raw encoding, header=%q", rawFile[:5])
	}
	got, err = s.readBlob("att_raw")
	if err != nil || !bytes.Equal(got, incompressible) {
		t.Fatalf("raw round-trip failed: err=%v", err)
	}

	// Legacy files without header are still readable as raw bytes.
	legacy := []byte("legacy raw blob")
	if err := os.WriteFile(s.blobPath("att_legacy"), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = s.readBlob("att_legacy")
	if err != nil || !bytes.Equal(got, legacy) {
		t.Fatalf("legacy round-trip failed: err=%v", err)
	}
}
