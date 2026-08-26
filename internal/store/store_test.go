package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "oneshare.db")
	target := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	entry, err := st.Create("tok1", target)
	if err != nil {
		t.Fatal(err)
	}

	// fresh token is valid now
	if _, err := st.Lookup("tok1", time.Now().UTC()); err != nil {
		t.Fatalf("expected valid lookup, got %v", err)
	}

	// once past expiry, lookup must report not-found
	if _, err := st.Lookup("tok1", time.Unix(entry.ExpiresAt+1, 0).UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound past expiry, got %v", err)
	}

	// unknown token
	if _, err := st.Lookup("nope", time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown token, got %v", err)
	}

	// cleanup only removes the expired row, never the underlying file
	n, err := st.DeleteExpired(time.Unix(entry.ExpiresAt+1, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 row deleted, got %d", n)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("underlying file must survive cleanup, stat error: %v", err)
	}
	if _, err := st.Lookup("tok1", time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected token gone after cleanup, got %v", err)
	}
}
