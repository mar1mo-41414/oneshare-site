// oneshare-server serves files registered by the "share" CLI at /dl/<token>
// and periodically deletes expired token records. It never touches the
// underlying files on disk — cleanup only ever removes DB rows.
package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/mar1mo-41414/oneshare-site/internal/store"
)

const cleanupInterval = 10 * time.Minute

func main() {
	addr := envOr("ONESHARE_ADDR", "127.0.0.1:8787")
	dbPath := os.Getenv("ONESHARE_DB")
	if dbPath == "" {
		p, err := store.DefaultPath()
		if err != nil {
			log.Fatalf("resolve default db path: %v", err)
		}
		dbPath = p
	}

	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	go cleanupLoop(st)

	mux := http.NewServeMux()
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) {
		handleDownload(w, r, st)
	})

	log.Printf("oneshare-server listening on %s (db: %s)", addr, dbPath)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

func handleDownload(w http.ResponseWriter, r *http.Request, st *store.Store) {
	// Accept both /dl/<token> and /dl/<token>/<filename>. The optional
	// trailing filename is purely cosmetic: plain `wget`/`curl -O` (no
	// special flags, no Content-Disposition support) name the saved file
	// after the last URL path segment, so embedding the real filename there
	// makes those simple clients save it correctly without any options.
	// The actual filename served always comes from the DB record below.
	token, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/dl/"), "/")
	if token == "" {
		http.NotFound(w, r)
		return
	}

	entry, err := st.Lookup(token, time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Printf("lookup error: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Stat before Open: os.Open on a FIFO blocks until a writer connects
	// (tying up this goroutine forever), and device files like /dev/urandom
	// never hit EOF once opened. A plain stat() never blocks, so checking
	// Mode().IsRegular() here catches a path that got replaced by a
	// FIFO/socket/device file since being shared, before Open can hang on it.
	if fi, err := os.Stat(entry.FilePath); err != nil || !fi.Mode().IsRegular() {
		log.Printf("stat file for token %s: not usable as a regular file (err=%v)", entry.Token, err)
		http.NotFound(w, r)
		return
	}

	f, err := os.Open(entry.FilePath)
	if err != nil {
		log.Printf("open file for token %s: %v", entry.Token, err)
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	// Re-check after Open in case the path was swapped for a directory in
	// the narrow window between the Stat above and this Open (unlike a
	// FIFO, os.Open never blocks on a directory, so it wouldn't be caught
	// by the pre-Open stat's absence alone).
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		log.Printf("file for token %s is no longer a regular file: %v", entry.Token, err)
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Disposition", `attachment; filename="`+entry.FileName+`"`)
	http.ServeContent(w, r, entry.FileName, time.Unix(entry.CreatedAt, 0), f)
}

func cleanupLoop(st *store.Store) {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for range ticker.C {
		n, err := st.DeleteExpired(time.Now().UTC())
		if err != nil {
			log.Printf("cleanup error: %v", err)
			continue
		}
		if n > 0 {
			log.Printf("cleanup: removed %d expired token(s)", n)
		}
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
