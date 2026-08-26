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

	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS tokens (
			token      TEXT PRIMARY KEY,
			filepath   TEXT NOT NULL,
			filename   TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)
	`); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

// Create issues a new token entry expiring TokenTTL from now.
func (s *Store) Create(token, absFilePath string) (Entry, error) {
	now := time.Now().UTC()
	e := Entry{
		Token:     token,
		FilePath:  absFilePath,
		FileName:  filepath.Base(absFilePath),
		CreatedAt: now.Unix(),
		ExpiresAt: now.Add(TokenTTL).Unix(),
	}
	_, err := s.db.Exec(
		`INSERT INTO tokens (token, filepath, filename, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		e.Token, e.FilePath, e.FileName, e.CreatedAt, e.ExpiresAt,
	)
	if err != nil {
		return Entry{}, fmt.Errorf("insert token: %w", err)
	}
	return e, nil
}

// Lookup returns the entry for token if it exists and has not expired.
// Expiry is compared using the caller-supplied "now" (always Go's time.Now().UTC()
// in practice) rather than SQLite's own CURRENT_TIMESTAMP, since mixing the two
// clocks/formats is a known source of off-by-timezone bugs.
func (s *Store) Lookup(token string, now time.Time) (Entry, error) {
	row := s.db.QueryRow(
		`SELECT token, filepath, filename, created_at, expires_at FROM tokens WHERE token = ?`,
		token,
	)
	var e Entry
	if err := row.Scan(&e.Token, &e.FilePath, &e.FileName, &e.CreatedAt, &e.ExpiresAt); err != nil {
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

// DeleteExpired removes token records (never the underlying files) whose
// expiry is at or before now. It returns the number of rows removed.
func (s *Store) DeleteExpired(now time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM tokens WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, fmt.Errorf("delete expired: %w", err)
	}
	return res.RowsAffected()
}
