package api

import (
	"net/http"
	"sync"
	"time"
)

// secureHeaders tells browsers how little an API response may do: it can't be
// framed, run scripts, be guessed into another type, or leak its address (an
// email link holds a token) to the next site.
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

// quota counts requests per caller in fixed windows. It uses a few bytes per
// caller, unlike rateLimiter, so it can sit in front of everything.
type quota struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	start  time.Time
	counts map[string]int
}

const quotaCallers = 50_000 // bounds memory if someone cycles addresses

func newQuota(limit int, window time.Duration) *quota {
	return &quota{limit: limit, window: window, counts: map[string]int{}}
}

func (q *quota) allow(key string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if now := time.Now(); now.Sub(q.start) >= q.window || len(q.counts) >= quotaCallers {
		q.start = now
		clear(q.counts)
	}
	q.counts[key]++
	return q.counts[key] <= q.limit
}

// limitRequests caps each address across the whole API. The limits are high
// because a campus or an office can put hundreds of riders behind one address.
func (s *Server) limitRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" && !s.requests.allow(clientIP(r, s.trustProxy)) {
			w.Header().Set("Retry-After", "60")
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, try again in a minute"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
