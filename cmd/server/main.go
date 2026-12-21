// Command server runs the Doodle Together game server.
//
//	server [-addr :8080] [-history-file data/history.jsonl] [-round 90s] [-intermission 6s]
//
// Finished rounds are appended to -history-file, so each room's history
// survives restarts; pass -history-file "" to keep history in memory only.
//
// -round and -intermission exist mainly so browser tests can play short
// rounds; leave them at their defaults for real games.
//
// On SIGINT/SIGTERM it stops accepting connections, tells every connected
// player the server is going away (their browsers reconnect when it's back),
// and exits.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"doodle-together/internal/history"
	"doodle-together/internal/room"
	"doodle-together/internal/server"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	historyFile := flag.String("history-file", "data/history.jsonl", `where finished rounds are recorded ("" = memory only)`)
	roundDur := flag.Duration("round", 0, "round length (0 = default 90s)")
	intermission := flag.Duration("intermission", 0, "pause between rounds (0 = default 6s)")
	flag.Parse()
	for name, d := range map[string]time.Duration{"-round": *roundDur, "-intermission": *intermission} {
		if d != 0 && d < time.Second {
			log.Fatalf("%s must be 0 (default) or at least 1s", name)
		}
	}

	store, err := openHistory(*historyFile)
	if err != nil {
		log.Fatal(err)
	}

	cfg := room.DefaultConfig()
	cfg.RoundDuration = *roundDur
	cfg.Intermission = *intermission
	cfg.History = store
	hub := room.NewHub(cfg)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.NewHandler(hub),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() {
		log.Printf("doodle-together listening on %s", *addr)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			if cerr := store.Close(); cerr != nil {
				log.Printf("history: %v", cerr)
			}
			log.Fatal(err)
		}
		return
	case <-ctx.Done():
	}
	stop() // a second Ctrl-C now kills the process immediately

	log.Print("shutting down…")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Stop accepting new HTTP requests first, then close the WebSockets
	// (http.Server.Shutdown doesn't track hijacked connections).
	if err := srv.Shutdown(sctx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
	if err := hub.Shutdown(sctx); err != nil {
		// Some rooms are still running, so a round could still end; its
		// record would then stay in memory only and be lost.
		log.Printf("room shutdown: %v (rounds ending from now on may be missing from history)", err)
	}
	// Normally every room has closed by now, so no more rounds can
	// finish: flush history.
	if err := store.Close(); err != nil {
		log.Printf("history: %v", err)
	}
	log.Print("bye")
}

// openHistory opens the round-history file, creating its directory
// (private to this user) if needed. An empty path keeps history in memory.
func openHistory(path string) (history.Store, error) {
	if path == "" {
		log.Print("round history kept in memory only")
		return history.NewMemory(history.Options{}), nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	s, err := history.OpenFile(path, history.Options{})
	if err != nil {
		return nil, err
	}
	log.Printf("round history in %s", path)
	return s, nil
}
