package server

import (
	"encoding/json"
	"net"
	"net/http"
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

// clientIP is the connection's remote address (port removed). Proxy
// headers such as X-Forwarded-For are deliberately ignored: a client can
// set them to any value, so trusting them would let anyone dodge the
// limit. The cost is that behind a reverse proxy all clients share one
// limit.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ipLimiter is a token bucket per client IP, safe for concurrent use.
// Buckets idle long enough to have refilled are pruned, so memory stays
// bounded by the number of recently active clients.
type ipLimiter struct {
	rate, burst float64

	mu        sync.Mutex
	buckets   map[string]*ipBucket
	lastPrune time.Time
}

type ipBucket struct {
	tokens float64
	last   time.Time
}

func newIPLimiter(rate, burst float64) *ipLimiter {
	return &ipLimiter{rate: rate, burst: burst, buckets: map[string]*ipBucket{}}
}

// allow spends one of ip's tokens and reports true, or reports false if
// the bucket is empty. Each new IP starts with a full bucket.
func (l *ipLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	full := time.Duration(l.burst / l.rate * float64(time.Second)) // time to refill completely
	if now.Sub(l.lastPrune) > full {
		for k, b := range l.buckets {
			if now.Sub(b.last) > full {
				delete(l.buckets, k)
			}
		}
		l.lastPrune = now
	}
	b, ok := l.buckets[ip]
	if !ok {
		b = &ipBucket{tokens: l.burst, last: now}
		l.buckets[ip] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
