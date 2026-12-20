package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"doodle-together/internal/history"
	"doodle-together/internal/room"
)

func historyServer(t *testing.T, store history.Store) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(NewHandler(room.NewHub(room.Config{History: store})))
	t.Cleanup(ts.Close)
	return ts
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestHistoryAPI(t *testing.T) {
	store := history.NewMemory(history.Options{})
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 3; i++ {
		store.Append(history.Record{Room: "ABCD", Round: i, Word: "w", Outcome: history.OutcomeLoss,
			StartedAt: t0, EndedAt: t0, Artists: []history.Person{{ID: "p1", Name: "Ann"}}, Points: []history.Award{}})
	}
	ts := historyServer(t, store)

	resp, body := get(t, ts.URL+"/api/rooms/abcd/history?limit=2")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	for k, want := range map[string]string{"Content-Type": "application/json; charset=utf-8", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store"} {
		if got := resp.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	var got struct {
		Room   string            `json:"room"`
		Rounds []json.RawMessage `json:"rounds"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Room != "ABCD" || len(got.Rounds) != 2 || !strings.Contains(string(got.Rounds[0]), `"round":3`) {
		t.Fatalf("body: %s", body)
	}
	if strings.Contains(body, "winner") || !strings.Contains(body, `"points":[]`) {
		t.Fatalf("loss rounds must omit winner and have points []: %s", body)
	}

	// Empty room: an empty array, not null.
	if _, body := get(t, ts.URL+"/api/rooms/zzzz/history"); strings.TrimSpace(body) != `{"room":"ZZZZ","rounds":[]}` {
		t.Fatalf("empty room body: %s", body)
	}
}

func TestHistoryAPIRejectsBadInput(t *testing.T) {
	ts := historyServer(t, history.NewMemory(history.Options{}))
	for _, path := range []string{
		"/api/rooms/TOOLONGROOMCODE1/history",
		"/api/rooms/ab-cd/history",
		"/api/rooms/%20/history",
		"/api/rooms/%C3%A9t%C3%A9/history",
		"/api/rooms/ABCD/history?limit=0",
		"/api/rooms/ABCD/history?limit=51",
		"/api/rooms/ABCD/history?limit=-1",
		"/api/rooms/ABCD/history?limit=x",
		"/api/rooms/ABCD/history?limit=",
		"/api/rooms/ABCD/history?limit=99999999999999999999",
	} {
		resp, body := get(t, ts.URL+path)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"error"`) {
			t.Errorf("%s: %d %s, want 400 with an error", path, resp.StatusCode, body)
		}
	}
	if resp, _ := get(t, ts.URL+"/api/rooms/ABCD/history?limit=50"); resp.StatusCode != 200 {
		t.Errorf("limit=50: %d", resp.StatusCode)
	}
	resp, err := http.Post(ts.URL+"/api/rooms/ABCD/history", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d, want 405", resp.StatusCode)
	}
}

func TestHistoryAPIRateLimited(t *testing.T) {
	// A slow limiter, so the result doesn't depend on how fast requests run.
	h := historyHandler(history.NewMemory(history.Options{}), newIPLimiter(0.001, 3))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/rooms/{code}/history", h)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	for i := range 3 {
		if resp, _ := get(t, ts.URL+"/api/rooms/ABCD/history"); resp.StatusCode != 200 {
			t.Fatalf("request %d: %d", i+1, resp.StatusCode)
		}
	}
	resp, body := get(t, ts.URL+"/api/rooms/ABCD/history")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" ||
		resp.Header.Get("Content-Type") != "application/json; charset=utf-8" || !strings.Contains(body, `"error"`) {
		t.Fatalf("4th request: %d %v %s", resp.StatusCode, resp.Header, body)
	}
	// Bad requests spend tokens too (no free probing).
	if resp, _ := get(t, ts.URL+"/api/rooms/!!/history"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("bad request while limited: %d", resp.StatusCode)
	}
}

func TestClientIPKeys(t *testing.T) {
	key := func(remote string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", "1.2.3.4") // ignored
		return clientIP(r)
	}
	for remote, want := range map[string]string{
		"203.0.113.7:5555":           "203.0.113.7",
		"[::ffff:203.0.113.7]:5555":  "203.0.113.7", // IPv4-mapped
		"[2001:db8:1:2:aaaa::1]:443": "2001:db8:1:2::/64",
		"[2001:db8:1:2:ffff::9]:443": "2001:db8:1:2::/64", // same /64, same key
		"[fe80::1%eth0]:80":          "fe80::/64",
		"not-an-address":             "not-an-address",
	} {
		if got := key(remote); got != want {
			t.Errorf("clientIP(%s) = %q, want %q", remote, got, want)
		}
	}
}

func TestIPLimiterCap(t *testing.T) {
	l := newIPLimiter(1, 2)
	l.maxKeys = 3
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, k := range []string{"a", "b", "c"} {
		if !l.allow(k, now) {
			t.Fatalf("%s refused", k)
		}
	}
	if l.allow("d", now) {
		t.Fatal("new key accepted past the cap")
	}
	if !l.allow("a", now) {
		t.Fatal("known key refused at the cap")
	}
	// Once old buckets have expired, there is room again.
	if !l.allow("d", now.Add(time.Minute)) || len(l.buckets) > 3 {
		t.Fatalf("after expiry: buckets %v", l.buckets)
	}
}

func TestIPLimiter(t *testing.T) {
	l := newIPLimiter(1, 2)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if !l.allow("a", now) || !l.allow("a", now) || l.allow("a", now) {
		t.Fatal("burst of 2 not enforced")
	}
	if !l.allow("b", now) {
		t.Fatal("limits leak between IPs")
	}
	if !l.allow("a", now.Add(time.Second)) {
		t.Fatal("no refill")
	}
	// Idle buckets are pruned once they would have refilled.
	l.allow("c", now.Add(time.Hour))
	if _, ok := l.buckets["a"]; ok || len(l.buckets) != 1 {
		t.Fatalf("buckets not pruned: %v", l.buckets)
	}
}
