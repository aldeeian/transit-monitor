// Package api serves the read-only REST API over the store.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"transit-monitor/internal/email"
	"transit-monitor/internal/planner"
	"transit-monitor/internal/store"
)

const defaultHistoryDays = 14

type Server struct {
	store      *store.Store
	health     *Health
	staleAfter time.Duration
	sender     email.Sender
	publicURL  string
	limiter    *rateLimiter
	cache      *responseCache
	requests   *quota
	planning   chan struct{} // one slot per plan being worked out
	dashboard  string        // only this origin may subscribe from a browser ("" = any)
	trustProxy bool
	planner    *planner.Service
}

func NewServer(st *store.Store, h *Health, staleAfter time.Duration) *Server {
	return &Server{store: st, health: h, staleAfter: staleAfter, limiter: newRateLimiter(), cache: newResponseCache(),
		requests: newQuota(3000, time.Minute), planning: make(chan struct{}, 4)}
}

// EnableSubscriptions turns on the subscribe/verify/unsubscribe endpoints.
// publicURL is the externally reachable base URL for email links.
func (s *Server) EnableSubscriptions(sender email.Sender, publicURL string) {
	s.sender = sender
	s.publicURL = strings.TrimRight(publicURL, "/")
}

// RestrictSubscribeOrigin limits browser sign-ups to the dashboard, so another
// site can't make its visitors trigger confirmation emails.
func (s *Server) RestrictSubscribeOrigin(origin string) {
	s.dashboard = strings.TrimRight(origin, "/")
}

// TrustProxy says a reverse proxy sits in front, so its client-IP headers can
// be used for rate limiting.
func (s *Server) TrustProxy(v bool) { s.trustProxy = v }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/disruptions", s.handleDisruptions)
	mux.HandleFunc("GET /api/routes", s.handleRoutes)
	mux.HandleFunc("GET /api/routes/{route}/history", s.handleRouteHistory)
	mux.HandleFunc("GET /api/places", s.handlePlaces)
	mux.HandleFunc("POST /api/plan", s.handlePlan)
	mux.HandleFunc("POST /api/subscribe", s.handleSubscribe)
	mux.HandleFunc("GET /api/verify", s.handleVerify)
	mux.HandleFunc("POST /api/verify", s.handleVerify)
	mux.HandleFunc("GET /api/unsubscribe", s.handleUnsubscribe)
	mux.HandleFunc("POST /api/unsubscribe", s.handleUnsubscribe)
	return secureHeaders(withCORS(s.limitRequests(mux)))
}

// withCORS allows the browser dashboard on another origin to read the API.
// Public data and no credentials, so permissive is fine; handleSubscribe
// checks the origin itself.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "7200")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	v := s.health.View(s.staleAfter)
	code := http.StatusOK
	if !v.OK {
		code = http.StatusServiceUnavailable
	}
	var st *planner.Status
	if s.planner != nil {
		x := s.planner.Status()
		st = &x
	}
	// The planner is reported but doesn't decide health: alerts work without it.
	writeJSON(w, code, struct {
		HealthView
		Planner *planner.Status `json:"planner,omitempty"`
	}{v, st})
}

// routeRe matches a route number as the feed writes it. Anything else can't
// match a row, so it is refused before it reaches the cache or the database.
var routeRe = regexp.MustCompile(`^[0-9A-Za-z-]{1,10}$`)

func (s *Server) handleDisruptions(w http.ResponseWriter, r *http.Request) {
	route := r.URL.Query().Get("route")
	if route != "" && !routeRe.MatchString(route) {
		badRoute(w)
		return
	}
	s.cache.serve(w, r, "disruptions/"+route, func() (any, error) {
		alerts, err := s.store.ActiveDisruptions(context.WithoutCancel(r.Context()), route)
		return map[string]any{"disruptions": alerts, "count": len(alerts)}, err
	})
}

func (s *Server) handleRoutes(w http.ResponseWriter, r *http.Request) {
	days, ok := queryDays(w, r)
	if !ok {
		return
	}
	s.cache.serve(w, r, fmt.Sprintf("routes/%d", days), func() (any, error) {
		summary, err := s.store.RoutesSummary(context.WithoutCancel(r.Context()), days)
		return map[string]any{"routes": summary, "days": days}, err
	})
}

func (s *Server) handleRouteHistory(w http.ResponseWriter, r *http.Request) {
	route := r.PathValue("route")
	if !routeRe.MatchString(route) {
		badRoute(w)
		return
	}
	days, ok := queryDays(w, r)
	if !ok {
		return
	}
	s.cache.serve(w, r, fmt.Sprintf("history/%s/%d", route, days), func() (any, error) {
		daily, events, err := s.store.RouteHistory(context.WithoutCancel(r.Context()), route, days)
		return map[string]any{"route": route, "days": days, "daily": daily, "events": events}, err
	})
}

func badRoute(w http.ResponseWriter) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that doesn't look like a route number"})
}

// queryDays parses ?days=N, clamped to [1, 90], default 14 when absent. A
// non-numeric value is a client mistake, so it gets a 400 rather than
// silently returning a window the caller never asked for; ok reports
// whether the caller should keep handling the request.
func queryDays(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("days")
	if raw == "" {
		return defaultHistoryDays, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "days must be an integer"})
		return 0, false
	}
	if n < 1 {
		return defaultHistoryDays, true
	}
	if n > 90 {
		return 90, true
	}
	return n, true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	// Explicit charset: clients like Windows PowerShell 5.1 mis-decode
	// UTF-8 as Latin-1 when the charset is omitted.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("ERROR encode response: %v", err)
	}
}

func serverError(w http.ResponseWriter, what string, err error) {
	log.Printf("ERROR api %s: %v", what, err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}

// Run serves until ctx is cancelled, then shuts down gracefully.
func (s *Server) Run(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	go func() {
		// Keep the rate-limit map bounded under scanner traffic.
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.limiter.prune(24 * time.Hour)
			}
		}
	}()
	log.Printf("api listening on http://%s", addr)

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutCtx)
	}
}
