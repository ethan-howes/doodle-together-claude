// Package server wires the HTTP routes: the embedded frontend, a health
// check, and (from M1 on) the WebSocket endpoint.
package server

import (
	"net/http"

	"doodle-together/internal/room"
	"doodle-together/web"
)

// NewHandler builds the application's HTTP handler, serving game rooms
// from hub at /ws.
func NewHandler(hub *room.Hub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /ws", hub.ServeWS)
	mux.Handle("GET /", http.FileServerFS(web.Static()))
	return mux
}
