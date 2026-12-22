package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	cacheTTL     = 10 * time.Second // the feed is polled every 30s
	cacheEntries = 1000
)

// responseCache keeps encoded JSON responses for a few seconds so the number
// of open dashboards doesn't decide how hard the database works.
type responseCache struct {
	mu      sync.Mutex
	entries map[string]*cacheEntry
}

type cacheEntry struct {
	mu      sync.Mutex // held while loading, so concurrent misses share one query
	expires time.Time
	plain   []byte
	gzipped []byte
	etag    string
}

func newResponseCache() *responseCache {
	return &responseCache{entries: map[string]*cacheEntry{}}
}

func (c *responseCache) entry(key string) *cacheEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		if len(c.entries) >= cacheEntries {
			clear(c.entries) // cheap bound against made-up route numbers
		}
		e = &cacheEntry{}
		c.entries[key] = e
	}
	return e
}

// serve writes the cached response for key, calling load on a miss. Errors
// are never cached.
func (c *responseCache) serve(w http.ResponseWriter, r *http.Request, key string, load func() (any, error)) {
	e := c.entry(key)
	e.mu.Lock()
	if time.Now().After(e.expires) {
		v, err := load()
		if err == nil {
			err = e.fill(v)
		}
		if err != nil {
			e.mu.Unlock()
			serverError(w, key, err)
			return
		}
	}
	plain, gzipped, etag := e.plain, e.gzipped, e.etag
	e.mu.Unlock()

	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=10")
	h.Set("ETag", etag)
	h.Add("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := plain
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		body = gzipped
	}
	w.Write(body)
}

func (e *cacheEntry) fill(v any) error {
	plain, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(plain)
	if err := zw.Close(); err != nil {
		return err
	}
	sum := sha256.Sum256(plain)
	e.plain, e.gzipped = plain, buf.Bytes()
	// Weak: the same tag covers the plain and gzipped bodies.
	e.etag = `W/"` + hex.EncodeToString(sum[:8]) + `"`
	e.expires = time.Now().Add(cacheTTL)
	return nil
}
