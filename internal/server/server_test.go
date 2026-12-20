package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"doodle-together/internal/room"
)

func TestHealthAndIndex(t *testing.T) {
	ts := httptest.NewServer(NewHandler(room.NewHub(room.Config{})))
	defer ts.Close()

	for path, want := range map[string]string{"/healthz": "ok", "/": "Doodle Together", "/js/app.js": "WebSocket"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("GET %s: status %d, body %q; want 200 containing %q", path, resp.StatusCode, body, want)
		}
	}
}
