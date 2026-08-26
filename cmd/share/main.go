// share issues a time-limited public download link for an already-existing
// local file. It only ever writes a token record — it never copies, moves,
// or deletes the file itself.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"git.markun.f5.si/markun/oneshare-site/internal/store"
)

func main() {
	dbPath := flag.String("db", "", "path to the oneshare sqlite db (default: $XDG_DATA_HOME/oneshare/oneshare.db)")
	baseURL := flag.String("base-url", os.Getenv("ONESHARE_BASE_URL"), "public base URL the server is reachable at (e.g. https://share.example.com); can also be set via ONESHARE_BASE_URL")
	flag.Parse()

	args := flag.Args()
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: share <file>")
		os.Exit(1)
	}

	absPath, err := filepath.Abs(args[0])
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

	path := *dbPath
	if path == "" {
		path, err = store.DefaultPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	}

	st, err := store.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer st.Close()

	token := uuid.NewString()
	entry, err := st.Create(token, absPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	if *baseURL != "" {
		fmt.Printf("%s/dl/%s\n", trimSlash(*baseURL), entry.Token)
	} else {
		fmt.Printf("/dl/%s\n", entry.Token)
		fmt.Fprintln(os.Stderr, "note: no base URL configured; pass --base-url or set ONESHARE_BASE_URL to print the full public link")
	}
	fmt.Fprintf(os.Stderr, "expires: %s\n", unixToRFC3339(entry.ExpiresAt))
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
