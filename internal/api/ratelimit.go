package api

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a small in-memory sliding-window limiter. Good enough for
// a single-instance deployment; swap for something shared if we ever run
// multiple replicas.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: map[string][]time.Time{}}
}

// allow records an attempt for key and reports whether it is within limit
// per window. Old entries are pruned lazily on access.
func (rl *rateLimiter) allow(key string, limit int, window time.Duration) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := time.Now().Add(-window)
	kept := rl.buckets[key][:0]
	for _, t := range rl.buckets[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		rl.buckets[key] = kept
		return false
	}
	rl.buckets[key] = append(kept, time.Now())
	return true
}

// prune drops keys whose entries have all expired; called periodically so
// the map doesn't grow forever under scanning traffic.
func (rl *rateLimiter) prune(window time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	cutoff := time.Now().Add(-window)
	for k, ts := range rl.buckets {
		alive := false
		for _, t := range ts {
			if t.After(cutoff) {
				alive = true
				break
			}
		}
		if !alive {
			delete(rl.buckets, k)
		}
	}
}

// clientIP identifies the caller for rate limiting. Behind a proxy it prefers
// CF-Connecting-IP: Render sits behind Cloudflare, which overwrites that header,
// while Render only appends to X-Forwarded-For. So there the first
// X-Forwarded-For entry can be forged, and the last is a proxy address shared
// by every visitor. The first entry is a fallback for other hosts; the global
// cap in handleSubscribe covers the case where it is forged.
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if ip := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); ip != "" {
			return ip
		}
		first, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ",")
		if first = strings.TrimSpace(first); first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
