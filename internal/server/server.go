// Package server wires the HTTP routes: the embedded frontend, a health
// check, the WebSocket endpoint and the round-history API.
package server

import (
	"net/http"

	"doodle-together/internal/room"
	"doodle-together/web"
)

// History API rate limit per client IP. A player's page fetches once when
// the panel opens and once per finished round, so this leaves room for a
// whole household (or a test suite) behind one address, while making it
// slow to probe room codes: all 24^4 generated 4-letter codes would take
// one client (an IPv4 address or IPv6 /64) about 9 hours.
const (
	historyRate  = 10 // requests per second
	historyBurst = 50 // requests
)

// NewHandler builds the application's HTTP handler, serving game rooms
// from hub at /ws and their round history at /api/rooms/{code}/history.
func NewHandler(hub *room.Hub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /ws", hub.ServeWS)
	mux.HandleFunc("GET /api/rooms/{code}/history", historyHandler(hub.History(), newIPLimiter(historyRate, historyBurst)))
	mux.Handle("GET /", http.FileServerFS(web.Static()))
	return mux
}
