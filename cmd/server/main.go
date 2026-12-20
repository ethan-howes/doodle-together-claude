// Command server runs the Doodle Together game server.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"doodle-together/internal/room"
	"doodle-together/internal/server"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	flag.Parse()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.NewHandler(room.NewHub(room.DefaultConfig())),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("doodle-together listening on %s", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
