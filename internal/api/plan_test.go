package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"transit-monitor/internal/planner"
)

func TestPlanRequestChecks(t *testing.T) {
	srv := NewServer(nil, &Health{}, time.Minute)
	srv.EnablePlanner(&planner.Service{})
	h := srv.Handler()
	post := func(body string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/plan", strings.NewReader(body)))
		return rec.Code
	}
	const ends = `"from":{"lat":51.04,"lon":-114.07},"to":{"lat":51.08,"lon":-114.13}`
	for body, want := range map[string]int{
		`{` + ends + `}`:                                                     http.StatusServiceUnavailable, // valid, but no schedule yet
		`{` + ends + `,"arrive_by":"08:30"}`:                                 http.StatusServiceUnavailable,
		`{` + ends + `,"arrive_by":"8h30"}`:                                  http.StatusBadRequest,
		`{` + ends + `,"walk_min":500}`:                                      http.StatusBadRequest,
		`{"from":{"lat":43.6,"lon":-79.4},"to":{"lat":51.08,"lon":-114.13}}`: http.StatusBadRequest,
		`nope`: http.StatusBadRequest,
	} {
		if got := post(body); got != want {
			t.Errorf("%s: %d, want %d", body, got, want)
		}
	}
	if code, _ := get(t, h, "/api/places?q=chinook"); code != http.StatusServiceUnavailable {
		t.Errorf("places before load: %d", code)
	}
}
