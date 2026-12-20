// Command server runs the Doodle Together game server.
//
//	server [-addr :8080] [-round 90s] [-intermission 6s]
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
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"doodle-together/internal/room"
	"doodle-together/internal/server"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	roundDur := flag.Duration("round", 0, "round length (0 = default 90s)")
	intermission := flag.Duration("intermission", 0, "pause between rounds (0 = default 6s)")
	flag.Parse()
	for name, d := range map[string]time.Duration{"-round": *roundDur, "-intermission": *intermission} {
		if d != 0 && d < time.Second {
			log.Fatalf("%s must be 0 (default) or at least 1s", name)
		}
	}

	cfg := room.DefaultConfig()
	cfg.RoundDuration = *roundDur
	cfg.Intermission = *intermission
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
		log.Printf("room shutdown: %v", err)
	}
	log.Print("bye")
}
