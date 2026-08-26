// Package store provides shared access to the SQLite token database
// used by both the "share" CLI (writer) and the oneshare-server (reader/cleaner).
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// TokenTTL is how long a freshly issued share link stays valid.
const TokenTTL = 24 * time.Hour

var ErrNotFound = errors.New("token not found or expired")

type Entry struct {
	ID        int64 // short, stable per-row id used for `share revoke <id>`
	Token     string
	FilePath  string
	FileName  string
	CreatedAt int64 // unix seconds, UTC
	ExpiresAt int64 // unix seconds, UTC
}

type Store struct {
	db *sql.DB
}

// DefaultPath returns the default per-user database location:
// $XDG_DATA_HOME/oneshare/oneshare.db, falling back to ~/.local/share/oneshare/oneshare.db.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "oneshare", "oneshare.db"), nil
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	// Token issuance (CLI) and the server read/cleanup loop can run
	// as separate processes hitting the same file concurrently.
	db.SetMaxOpenConns(1)

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}

	return &Store{db: db}, nil
}

// migrate brings an existing db up to the current schema, which adds a
// short autoincrement id (used by `share revoke <id>`) on top of the
// original token-keyed table. It is a no-op for a fresh or already-current db.
func migrate(db *sql.DB) error {
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS tokens (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			token      TEXT NOT NULL UNIQUE,
			filepath   TEXT NOT NULL,
			filename   TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)
	`); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}

	rows, err := db.Query(`PRAGMA table_info(tokens)`)
	if err != nil {
		return fmt.Errorf("inspect schema: %w", err)
	}
	hasID := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("inspect schema: %w", err)
		}
		if name == "id" {
			hasID = true
		}
	}
	rows.Close()
	if hasID {
		return nil
	}

	// Pre-existing db from before the id column: migrate in place, oldest first.
	stmts := []string{
		`ALTER TABLE tokens RENAME TO tokens_old`,
		`CREATE TABLE tokens (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			token      TEXT NOT NULL UNIQUE,
			filepath   TEXT NOT NULL,
			filename   TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
		`INSERT INTO tokens (token, filepath, filename, created_at, expires_at)
			SELECT token, filepath, filename, created_at, expires_at FROM tokens_old ORDER BY created_at`,
		`DROP TABLE tokens_old`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate old schema: %w", err)
		}
	}
	return nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

// Create issues a new token entry expiring ttl from now (TokenTTL for the
// default 24h link lifetime; callers may pass a shorter or longer ttl, e.g.
// from `share --expire`).
func (s *Store) Create(token, absFilePath string, ttl time.Duration) (Entry, error) {
	now := time.Now().UTC()
	e := Entry{
		Token:     token,
		FilePath:  absFilePath,
		FileName:  filepath.Base(absFilePath),
		CreatedAt: now.Unix(),
		ExpiresAt: now.Add(ttl).Unix(),
	}
	res, err := s.db.Exec(
		`INSERT INTO tokens (token, filepath, filename, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		e.Token, e.FilePath, e.FileName, e.CreatedAt, e.ExpiresAt,
	)
	if err != nil {
		return Entry{}, fmt.Errorf("insert token: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Entry{}, fmt.Errorf("insert token: %w", err)
	}
	e.ID = id
	return e, nil
}

// Lookup returns the entry for token if it exists and has not expired.
// Expiry is compared using the caller-supplied "now" (always Go's time.Now().UTC()
// in practice) rather than SQLite's own CURRENT_TIMESTAMP, since mixing the two
// clocks/formats is a known source of off-by-timezone bugs.
func (s *Store) Lookup(token string, now time.Time) (Entry, error) {
	row := s.db.QueryRow(
		`SELECT id, token, filepath, filename, created_at, expires_at FROM tokens WHERE token = ?`,
		token,
	)
	var e Entry
	if err := row.Scan(&e.ID, &e.Token, &e.FilePath, &e.FileName, &e.CreatedAt, &e.ExpiresAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Entry{}, ErrNotFound
		}
		return Entry{}, fmt.Errorf("lookup token: %w", err)
	}
	if now.Unix() >= e.ExpiresAt {
		return Entry{}, ErrNotFound
	}
	return e, nil
}

// GetByID returns the entry for id if it exists and has not expired, for
// `share show <id>` to reprint a previously issued link.
func (s *Store) GetByID(id int64, now time.Time) (Entry, error) {
	row := s.db.QueryRow(
		`SELECT id, token, filepath, filename, created_at, expires_at FROM tokens WHERE id = ?`,
		id,
	)
	var e Entry
	if err := row.Scan(&e.ID, &e.Token, &e.FilePath, &e.FileName, &e.CreatedAt, &e.ExpiresAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Entry{}, ErrNotFound
		}
		return Entry{}, fmt.Errorf("get by id: %w", err)
	}
	if now.Unix() >= e.ExpiresAt {
		return Entry{}, ErrNotFound
	}
	return e, nil
}

// ListActive returns all not-yet-expired entries, oldest first.
func (s *Store) ListActive(now time.Time) ([]Entry, error) {
	rows, err := s.db.Query(
		`SELECT id, token, filepath, filename, created_at, expires_at FROM tokens WHERE expires_at > ? ORDER BY id`,
		now.Unix(),
	)
	if err != nil {
		return nil, fmt.Errorf("list active: %w", err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.Token, &e.FilePath, &e.FileName, &e.CreatedAt, &e.ExpiresAt); err != nil {
			return nil, fmt.Errorf("list active: %w", err)
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// Delete revokes a single token record by its short id, ahead of its natural
// expiry. It never touches the underlying file. Reports whether a row existed.
func (s *Store) Delete(id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM tokens WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete token: %w", err)
	}
	return n > 0, nil
}

// DeleteExpired removes token records (never the underlying files) whose
// expiry is at or before now. It returns the number of rows removed.
func (s *Store) DeleteExpired(now time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM tokens WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, fmt.Errorf("delete expired: %w", err)
	}
	return res.RowsAffected()
}
