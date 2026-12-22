package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"transit-monitor/internal/calgary"
	"transit-monitor/internal/planner"
)

// EnablePlanner turns on place search and trip planning.
func (s *Server) EnablePlanner(p *planner.Service) { s.planner = p }

func (s *Server) handlePlaces(w http.ResponseWriter, r *http.Request) {
	if s.planner == nil {
		plannerError(w, planner.ErrLoading)
		return
	}
	q := r.URL.Query().Get("q")
	if len(q) > 80 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that search is too long"})
		return
	}
	places, err := s.planner.Search(q, 8)
	if err != nil {
		plannerError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, map[string]any{"places": places})
}

type planRequest struct {
	From     struct{ Lat, Lon float64 } `json:"from"`
	To       struct{ Lat, Lon float64 } `json:"to"`
	WalkMin  int                        `json:"walk_min"`
	ArriveBy string                     `json:"arrive_by"` // HH:MM in Calgary, "" = leave now
}

// handlePlan is a POST so a rider's location stays out of URLs and logs.
func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	if s.planner == nil {
		plannerError(w, planner.ErrLoading)
		return
	}
	var q planRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	inCalgary := func(lat, lon float64) bool { return lat > 50.5 && lat < 51.5 && lon > -114.7 && lon < -113.5 }
	if !inCalgary(q.From.Lat, q.From.Lon) || !inCalgary(q.To.Lat, q.To.Lon) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "both ends of the trip need to be in Calgary"})
		return
	}
	if q.WalkMin < 0 || q.WalkMin > 60 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "walking time must be 0 to 60 minutes"})
		return
	}
	req := planner.Request{FromLat: q.From.Lat, FromLon: q.From.Lon, ToLat: q.To.Lat, ToLon: q.To.Lon, ExtraWalkMin: q.WalkMin}
	if q.ArriveBy != "" {
		at, err := time.Parse("15:04", q.ArriveBy)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "arrive_by must look like 08:30"})
			return
		}
		now := time.Now()
		req.ArriveBy = calgary.Midnight(now).Add(time.Duration(at.Hour())*time.Hour + time.Duration(at.Minute())*time.Minute)
		if req.ArriveBy.Before(now) {
			req.ArriveBy = req.ArriveBy.Add(24 * time.Hour)
		}
	}
	// Planning is the one expensive thing here, so only a few run at once and
	// the rest queue briefly instead of slowing everything down.
	select {
	case s.planning <- struct{}{}:
		defer func() { <-s.planning }()
	case <-time.After(15 * time.Second):
		w.Header().Set("Retry-After", "10")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "busy right now, trying again shortly"})
		return
	case <-r.Context().Done():
		return
	}
	plan, err := s.planner.Plan(r.Context(), req)
	if errors.Is(err, planner.ErrNoRoute) && q.ArriveBy != "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "nothing gets you there by then, try a later time"})
		return
	}
	if err != nil {
		plannerError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, plan)
}

func plannerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, planner.ErrLoading):
		w.Header().Set("Retry-After", "10")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "loading the bus schedule"})
	case errors.Is(err, planner.ErrNoRoute):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no bus or train makes that trip at this time"})
	default:
		serverError(w, "plan", err)
	}
}
