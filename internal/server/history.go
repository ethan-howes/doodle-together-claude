package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"doodle-together/internal/history"
	"doodle-together/internal/room"
)

// MaxHistoryLimit is the largest limit a history request may ask for, and
// so the most rounds one request can return: all a room retains by default.
const MaxHistoryLimit = history.DefaultPerRoom

// historyResponse is the body of GET /api/rooms/{code}/history.
type historyResponse struct {
	Room   string           `json:"room"`
	Rounds []history.Record `json:"rounds"` // newest first; never null
}

// historyHandler serves a room's finished rounds as JSON, newest first.
// The optional ?limit= query must be a whole number from 1 to
// MaxHistoryLimit; anything else is a 400 rather than being clamped.
// Replies are 400 for a bad room code, 429 when rate-limited, and 200
// otherwise (an unknown room is 200 with an empty list).
//
// Anyone who knows a room code can read its history (as anyone can join
// it), so requests are rate-limited per client IP to make guessing codes
// slow.
func historyHandler(store history.Store, limiter *ipLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")

		if !limiter.allow(clientIP(r), time.Now()) {
			h.Set("Retry-After", "1")
			writeJSONError(w, http.StatusTooManyRequests, "too many requests, slow down")
			return
		}
		code, err := room.NormalizeCode(r.PathValue("code"))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		limit := MaxHistoryLimit
		if q := r.URL.Query(); q.Has("limit") {
			n, err := strconv.Atoi(q.Get("limit"))
			if err != nil || n < 1 || n > MaxHistoryLimit {
				writeJSONError(w, http.StatusBadRequest, "limit must be a whole number from 1 to "+strconv.Itoa(MaxHistoryLimit))
				return
			}
			limit = n
		}
		rounds := store.List(code, limit)
		if rounds == nil {
			rounds = []history.Record{}
		}
		_ = json.NewEncoder(w).Encode(historyResponse{Room: code, Rounds: rounds})
	}
}

// writeJSONError replies with status and {"error": msg}. Headers set by the
// caller before it are kept.
func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// clientIP returns the rate-limit key for the connection's remote address:
// the IPv4 address, or the /64 network of an IPv6 address (one host
// typically controls a whole /64, so per-address limits would be trivial
// to dodge by rotating addresses).
//
// Proxy headers such as X-Forwarded-For are deliberately ignored: a client
// can set them to any value, so trusting them would let anyone dodge the
// limit. The cost is that behind a reverse proxy all clients share one
// limit (see README).
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		p, _ := addr.Prefix(64)
		return p.String()
	}
	return addr.String()
}

// maxLimiterKeys caps how many clients the limiter tracks at once. Past it
// (after pruning), new clients are refused until old buckets expire: under
// a flood of distinct addresses, failing closed keeps memory bounded.
const maxLimiterKeys = 100_000

// ipLimiter is a token bucket per client key (see clientIP), safe for
// concurrent use. Buckets idle long enough to have refilled are pruned, and
// at most maxKeys are kept.
type ipLimiter struct {
	rate, burst float64
	maxKeys     int

	mu        sync.Mutex
	buckets   map[string]*ipBucket
	lastPrune time.Time
}

type ipBucket struct {
	tokens float64
	last   time.Time
}

func newIPLimiter(rate, burst float64) *ipLimiter {
	return &ipLimiter{rate: rate, burst: burst, maxKeys: maxLimiterKeys, buckets: map[string]*ipBucket{}}
}

// allow spends one of key's tokens and reports true, or reports false if
// the bucket is empty. Each new key starts with a full bucket; when the
// limiter is full, new keys are refused.
func (l *ipLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	full := time.Duration(l.burst / l.rate * float64(time.Second)) // time to refill completely
	b, ok := l.buckets[key]
	if !ok && (now.Sub(l.lastPrune) > full || len(l.buckets) >= l.maxKeys) {
		l.prune(now, full)
	}
	if !ok {
		if len(l.buckets) >= l.maxKeys {
			return false
		}
		b = &ipBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// prune forgets buckets idle for longer than full (they would have
// refilled anyway). It runs at most once per full interval, so a flood of
// new keys can't make every request sweep the map.
func (l *ipLimiter) prune(now time.Time, full time.Duration) {
	if now.Sub(l.lastPrune) <= full && !l.lastPrune.IsZero() {
		return
	}
	for k, b := range l.buckets {
		if now.Sub(b.last) > full {
			delete(l.buckets, k)
		}
	}
	l.lastPrune = now
}
