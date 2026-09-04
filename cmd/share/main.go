// share issues, lists, and revokes time-limited public download links for
// already-existing local files. It only ever writes token records — it
// never copies, moves, or deletes the files themselves.
package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/mar1mo-41414/oneshare-site/internal/store"
)

// shortTokenAlphabet and shortTokenLen back `--short`: a shorter alternative
// to the default UUID v4 token. 10 base62 characters is ~59.5 bits of
// entropy (62^10 possibilities) — far more than enough to resist guessing
// for a link that expires within a day or so, while being much shorter to
// read/type/paste than a 36-character UUID.
const (
	shortTokenAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	shortTokenLen      = 10
)

// shortToken generates a cryptographically random token of n characters
// from shortTokenAlphabet, using rejection sampling so every character is
// uniformly distributed (a plain `b % len(alphabet)` would be slightly
// biased toward the low end of the alphabet since 256 isn't a multiple of 62).
func shortToken(n int) (string, error) {
	alphabetLen := len(shortTokenAlphabet)
	cutoff := 256 - (256 % alphabetLen)
	out := make([]byte, n)
	buf := make([]byte, 1)
	for i := 0; i < n; {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate short token: %w", err)
		}
		if int(buf[0]) >= cutoff {
			continue // reject to avoid modulo bias, try again
		}
		out[i] = shortTokenAlphabet[int(buf[0])%alphabetLen]
		i++
	}
	return string(out), nil
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "list":
		cmdList(os.Args[2:])
	case "revoke":
		cmdRevoke(os.Args[2:])
	case "show":
		cmdShow(os.Args[2:])
	case "-h", "--help":
		usage()
	default:
		cmdCreate(os.Args[1:])
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  share <file> [--base-url URL] [--expire DUR] [--short] [--db PATH]   issue a share link for <file> (DUR e.g. 1h, 10m, 90s; default 24h; --short for a 10-char token instead of a UUID)
  share list [--db PATH]                      list currently active shares (absolute paths)
  share show <id> [--base-url URL] [--db PATH] reprint the URL for an id from "share list"
  share revoke <id> [--db PATH]                revoke a share immediately, by id from "share list"`)
}

// dlPath builds the /dl/<token>/<filename> path for an entry. The trailing
// filename is display-only (see cmdCreate for why); the token alone authorizes.
func dlPath(e store.Entry) string {
	return fmt.Sprintf("/dl/%s/%s", e.Token, url.PathEscape(e.FileName))
}

// reorder moves any --flag / --flag=value / --flag value pairs matching a
// name in flagNames to the front, leaving the rest as trailing positional
// args. This lets `flag.FlagSet.Parse` handle flags regardless of whether
// the user wrote them before or after positional args (e.g. both
// `revoke --db x 3` and `revoke 3 --db x` work), since flag.Parse itself
// stops recognizing flags after the first positional argument.
//
// flagNames maps each recognized flag name to whether it takes a following
// value (true, e.g. --db PATH) or is a standalone boolean (false, e.g.
// --short) — a boolean flag must not swallow the next argument as its value,
// since flag.Parse would otherwise misread `--short file.txt` as --short
// having the value "file.txt" and leave no positional argument at all.
func reorder(argv []string, flagNames map[string]bool) []string {
	var flags, positional []string
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, hasEq, isFlagShaped := cutFlagName(a)
		takesValue, known := flagNames[name]
		if !isFlagShaped || !known {
			positional = append(positional, a)
			continue
		}
		flags = append(flags, a)
		if hasEq || !takesValue {
			continue
		}
		if i+1 < len(argv) {
			flags = append(flags, argv[i+1])
			i++
		}
	}
	return append(flags, positional...)
}

// cutFlagName extracts the flag name (without leading dashes) from a token
// like "--db", "-db", or "--db=path", along with whether it used "=" form.
func cutFlagName(a string) (name string, hasEq bool, ok bool) {
	if len(a) < 2 || a[0] != '-' {
		return "", false, false
	}
	a = a[1:]
	if len(a) > 0 && a[0] == '-' {
		a = a[1:]
	}
	for i, c := range a {
		if c == '=' {
			return a[:i], true, true
		}
	}
	return a, false, true
}

func openStore(dbPath string) *store.Store {
	path := dbPath
	if path == "" {
		p, err := store.DefaultPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		path = p
	}
	st, err := store.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	return st
}

func cmdCreate(argv []string) {
	fs := flag.NewFlagSet("share", flag.ExitOnError)
	dbPath := fs.String("db", "", "path to the oneshare sqlite db (default: $XDG_DATA_HOME/oneshare/oneshare.db)")
	baseURL := fs.String("base-url", os.Getenv("ONESHARE_BASE_URL"), "public base URL the server is reachable at (e.g. https://share.example.com); can also be set via ONESHARE_BASE_URL")
	expire := fs.Duration("expire", store.TokenTTL, "how long the link stays valid, e.g. 1h, 10m, 90s (default 24h)")
	short := fs.Bool("short", false, "issue a shorter token (10 random base62 chars, ~59.5 bits) instead of a full UUID v4")
	fs.Parse(reorder(argv, map[string]bool{"db": true, "base-url": true, "expire": true, "short": false}))

	args := fs.Args()
	if len(args) != 1 {
		usage()
		os.Exit(1)
	}
	if *expire <= 0 {
		fmt.Fprintf(os.Stderr, "error: --expire must be positive, got %s\n", expire)
		os.Exit(1)
	}

	absPath, err := filepath.Abs(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// Resolve any symlinks (in the final component or any parent directory)
	// to the real underlying path before storing it. Without this, the DB
	// would keep the symlink path itself, so retargeting the symlink after
	// sharing (or a symlink that simply points somewhere the sharer didn't
	// mean to expose) would silently change what the existing link serves.
	// Resolving pins the share to the file that was actually intended, and
	// os.Stat below then reports that file's own info, not the symlink's.
	absPath, err = filepath.EvalSymlinks(absPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if info.IsDir() {
		fmt.Fprintf(os.Stderr, "error: %s is a directory, not a file\n", absPath)
		os.Exit(1)
	}
	// Reject FIFOs, sockets, and device files: os.Open on a FIFO blocks until
	// a writer connects (hanging the server's request goroutine forever),
	// and device files like /dev/urandom never hit EOF.
	if !info.Mode().IsRegular() {
		fmt.Fprintf(os.Stderr, "error: %s is not a regular file (mode %s)\n", absPath, info.Mode())
		os.Exit(1)
	}

	token := uuid.NewString()
	if *short {
		t, err := shortToken(shortTokenLen)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		token = t
	}

	st := openStore(*dbPath)
	defer st.Close()

	entry, err := st.Create(token, absPath, *expire)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	printLink(entry, *baseURL)
	fmt.Fprintf(os.Stderr, "id: %d\n", entry.ID)
	fmt.Fprintf(os.Stderr, "expires: %s\n", unixToRFC3339(entry.ExpiresAt))
}

// printLink prints the share URL (or bare /dl/ path if no base URL is known)
// for entry to stdout, matching cmdCreate's output so `share show` reprints
// exactly what `share <file>` originally printed.
func printLink(e store.Entry, baseURL string) {
	if baseURL != "" {
		fmt.Printf("%s%s\n", trimSlash(baseURL), dlPath(e))
	} else {
		fmt.Println(dlPath(e))
		fmt.Fprintln(os.Stderr, "note: no base URL configured; pass --base-url or set ONESHARE_BASE_URL to print the full public link")
	}
}

func cmdShow(argv []string) {
	fs := flag.NewFlagSet("share show", flag.ExitOnError)
	dbPath := fs.String("db", "", "path to the oneshare sqlite db (default: $XDG_DATA_HOME/oneshare/oneshare.db)")
	baseURL := fs.String("base-url", os.Getenv("ONESHARE_BASE_URL"), "public base URL the server is reachable at (e.g. https://share.example.com); can also be set via ONESHARE_BASE_URL")
	fs.Parse(reorder(argv, map[string]bool{"db": true, "base-url": true}))

	args := fs.Args()
	if len(args) != 1 {
		usage()
		os.Exit(1)
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: invalid id %q (see `share list` for valid ids)\n", args[0])
		os.Exit(1)
	}

	st := openStore(*dbPath)
	defer st.Close()

	entry, err := st.GetByID(id, time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(os.Stderr, "error: id %d not found (expired, revoked, or invalid)\n", id)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	printLink(entry, *baseURL)
}

func cmdList(argv []string) {
	fs := flag.NewFlagSet("share list", flag.ExitOnError)
	dbPath := fs.String("db", "", "path to the oneshare sqlite db (default: $XDG_DATA_HOME/oneshare/oneshare.db)")
	fs.Parse(reorder(argv, map[string]bool{"db": true}))

	st := openStore(*dbPath)
	defer st.Close()

	entries, err := st.ListActive(time.Now().UTC())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if len(entries) == 0 {
		fmt.Println("no active shares")
		return
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tEXPIRES\tPATH\tTOKEN")
	for _, e := range entries {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", e.ID, unixToLocal(e.ExpiresAt), e.FilePath, e.Token)
	}
	tw.Flush()
}

func cmdRevoke(argv []string) {
	fs := flag.NewFlagSet("share revoke", flag.ExitOnError)
	dbPath := fs.String("db", "", "path to the oneshare sqlite db (default: $XDG_DATA_HOME/oneshare/oneshare.db)")
	fs.Parse(reorder(argv, map[string]bool{"db": true}))

	args := fs.Args()
	if len(args) != 1 {
		usage()
		os.Exit(1)
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: invalid id %q (see `share list` for valid ids)\n", args[0])
		os.Exit(1)
	}

	st := openStore(*dbPath)
	defer st.Close()

	found, err := st.Delete(id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if !found {
		fmt.Fprintf(os.Stderr, "error: id %d not found (already expired/revoked, or invalid)\n", id)
		os.Exit(1)
	}
	fmt.Printf("revoked id %d\n", id)
}

func trimSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func unixToRFC3339(sec int64) string {
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func unixToLocal(sec int64) string {
	return time.Unix(sec, 0).Local().Format("2006-01-02 15:04:05 MST")
}
