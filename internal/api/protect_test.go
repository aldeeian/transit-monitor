package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	h := NewServer(nil, &Health{}, time.Minute).Handler()
	for _, path := range []string{"/api/health", "/api/disruptions?route=!", "/nope"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		for _, name := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Strict-Transport-Security"} {
			if rec.Header().Get(name) == "" {
				t.Errorf("%s: missing %s", path, name)
			}
		}
	}
}

func TestRequestQuotaIsPerCallerAndSparesHealth(t *testing.T) {
	srv := NewServer(nil, &Health{}, time.Minute)
	srv.TrustProxy(true)
	srv.requests = newQuota(2, time.Minute)
	h := srv.Handler()
	call := func(ip, path string) int {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("CF-Connecting-IP", ip)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	const path = "/api/places?q=x"
	call("1.1.1.1", path)
	call("1.1.1.1", path)
	if got := call("1.1.1.1", path); got != http.StatusTooManyRequests {
		t.Errorf("third request: %d, want 429", got)
	}
	if got := call("2.2.2.2", path); got == http.StatusTooManyRequests {
		t.Error("another caller must not be affected")
	}
	if got := call("1.1.1.1", "/api/health"); got == http.StatusTooManyRequests {
		t.Error("uptime checks must never be limited")
	}
}

func TestQuotaResetsAfterWindow(t *testing.T) {
	q := newQuota(1, 20*time.Millisecond)
	if !q.allow("a") || q.allow("a") {
		t.Fatal("limit of one not applied")
	}
	time.Sleep(25 * time.Millisecond)
	if !q.allow("a") {
		t.Error("a new window should start fresh")
	}
}
