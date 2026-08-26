package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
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

	entry, err := st.Create("tok1", target, TokenTTL)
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

func TestCreateCustomTTL(t *testing.T) {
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

	ttl := 5 * time.Minute
	entry, err := st.Create("tokTTL", target, ttl)
	if err != nil {
		t.Fatal(err)
	}
	if got := entry.ExpiresAt - entry.CreatedAt; got != int64(ttl.Seconds()) {
		t.Fatalf("expected expiry %d seconds after creation, got %d", int64(ttl.Seconds()), got)
	}

	// valid just before the custom ttl elapses
	if _, err := st.Lookup("tokTTL", time.Unix(entry.ExpiresAt-1, 0).UTC()); err != nil {
		t.Fatalf("expected valid lookup just before custom ttl expiry, got %v", err)
	}
	// gone once past it, well short of the default 24h
	if _, err := st.Lookup("tokTTL", time.Unix(entry.ExpiresAt+1, 0).UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound past custom ttl expiry, got %v", err)
	}
}

func TestGetByID(t *testing.T) {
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

	entry, err := st.Create("tokShow", target, TokenTTL)
	if err != nil {
		t.Fatal(err)
	}

	got, err := st.GetByID(entry.ID, time.Now().UTC())
	if err != nil {
		t.Fatalf("expected valid GetByID, got %v", err)
	}
	if got.Token != entry.Token {
		t.Fatalf("expected token %q, got %q", entry.Token, got.Token)
	}

	// past expiry, GetByID must report not-found just like Lookup does
	if _, err := st.GetByID(entry.ID, time.Unix(entry.ExpiresAt+1, 0).UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound past expiry, got %v", err)
	}

	// unknown id
	if _, err := st.GetByID(entry.ID+999, time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown id, got %v", err)
	}
}

func TestListActiveAndRevoke(t *testing.T) {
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

	a, err := st.Create("tokA", target, TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Create("tokB", target, TokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == 0 || b.ID == 0 || a.ID == b.ID {
		t.Fatalf("expected distinct nonzero ids, got %d and %d", a.ID, b.ID)
	}

	active, err := st.ListActive(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 {
		t.Fatalf("expected 2 active entries, got %d", len(active))
	}

	// revoke ahead of natural expiry, by id
	found, err := st.Delete(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("expected Delete to report the row existed")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("underlying file must survive revoke, stat error: %v", err)
	}
	if _, err := st.Lookup("tokA", time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected revoked token gone, got %v", err)
	}

	// revoking again (or an id that never existed) reports not-found
	found, err = st.Delete(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("expected Delete on an already-revoked id to report not found")
	}

	active, err = st.ListActive(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != b.ID {
		t.Fatalf("expected only id %d to remain active, got %+v", b.ID, active)
	}
}

func TestMigrateFromLegacySchema(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "oneshare.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE tokens (
			token      TEXT PRIMARY KEY,
			filepath   TEXT NOT NULL,
			filename   TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)
	`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Unix()
	if _, err := db.Exec(
		`INSERT INTO tokens (token, filepath, filename, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		"legacy-tok", "/tmp/legacy.bin", "legacy.bin", now, now+86400,
	); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("expected legacy db to migrate cleanly, got %v", err)
	}
	defer st.Close()

	e, err := st.Lookup("legacy-tok", time.Now().UTC())
	if err != nil {
		t.Fatalf("expected migrated row to remain lookupable, got %v", err)
	}
	if e.ID == 0 {
		t.Fatal("expected migrated row to have a nonzero id assigned")
	}
}
