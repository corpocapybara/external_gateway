package admintoken

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestEnsureCreatesOnceAndReadReturnsIt(t *testing.T) {
	defer UseForTest(filepath.Join(t.TempDir(), "sub", "admin-token"))()
	if tok, err := Read(); tok != "" || err != nil {
		t.Fatalf("missing file: %q %v", tok, err)
	}
	if err := Ensure(); err != nil {
		t.Fatal(err)
	}
	first, err := Read()
	if err != nil || len(first) != 64 {
		t.Fatalf("token %q err %v", first, err)
	}
	if err := Ensure(); err != nil {
		t.Fatal(err)
	}
	if again, _ := Read(); again != first {
		t.Fatal("Ensure replaced a valid token")
	}
}

// A malformed or empty file (crash, planted junk) is ignored by Read and replaced by Ensure.
func TestEnsureRepairsMalformedFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "admin-token")
	defer UseForTest(p)()
	for _, junk := range []string{"", "  \n", "attacker-chosen", "ABCDEF"} {
		os.WriteFile(p, []byte(junk), 0o600)
		if tok, _ := Read(); tok != "" {
			t.Fatalf("%q accepted as %q", junk, tok)
		}
		if err := Ensure(); err != nil {
			t.Fatal(err)
		}
		if tok, _ := Read(); len(tok) != 64 {
			t.Fatalf("after repair of %q: %q", junk, tok)
		}
	}
}

// Concurrent gateway starts all end with one valid token and no temp files.
func TestEnsureConcurrent(t *testing.T) {
	dir := t.TempDir()
	defer UseForTest(filepath.Join(dir, "admin-token"))()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); Ensure() }()
	}
	wg.Wait()
	if tok, _ := Read(); len(tok) != 64 {
		t.Fatalf("token %q", tok)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("leftover files: %v", ents)
	}
}
