package planner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	gtfs "github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"

	"transit-monitor/internal/gtfsrt"
	"transit-monitor/internal/store"
)

// DefaultScheduleURL is the city's GTFS schedule download on Open Calgary.
const DefaultScheduleURL = "https://data.calgary.ca/download/npk7-z3bj/application%2Fzip"

var (
	ErrLoading = errors.New("schedule is still loading")
	ErrNoRoute = errors.New("no way to make this trip was found")
)

const (
	liveEvery = 30 * time.Second
	liveStale = 5 * time.Minute // older predictions are worse than the timetable
)

// Service keeps the schedule and live data fresh and answers plan requests.
type Service struct {
	ScheduleURL string
	Trips       *gtfsrt.Fetcher
	Alerts      func(context.Context) ([]store.Alert, error)
	Now         func() time.Time

	mu       sync.Mutex
	net      *Network
	days     map[int64]*day
	feed     *gtfs.FeedMessage
	feedAt   time.Time // the feed's own timestamp
	alerts   []store.Alert
	tried    time.Time // last live refresh attempt
	overlays map[int64]*overlay

	refreshing sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Run loads the schedule, then reloads it daily. The old one stays in use if
// a reload fails.
func (s *Service) Run(ctx context.Context) {
	wait := time.Duration(0)
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		started := time.Now()
		err := s.loadSchedule(ctx)
		if err != nil {
			fails++
			wait = min(time.Hour, time.Minute<<min(fails-1, 6))
			log.Printf("ERROR schedule load failed (retry in %s): %v", wait, err)
			continue
		}
		fails, wait = 0, 24*time.Hour
		st := s.Status()
		log.Printf("schedule loaded in %s: %d stops, %d trips, valid to %s",
			time.Since(started).Round(time.Millisecond), st.Stops, st.Trips, st.ValidUntil)
	}
}

func (s *Service) loadSchedule(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.ScheduleURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "transit-monitor/0.2 (Calgary Transit monitor)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("schedule download returned HTTP %d", resp.StatusCode)
	}
	const limit = 100 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("schedule download is unreasonably large")
	}
	n, err := Load(data, s.now())
	if err != nil {
		return err
	}
	s.Use(n)
	return nil
}

// Use swaps in a schedule.
func (s *Service) Use(n *Network) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.net, s.days, s.overlays = n, map[int64]*day{}, map[int64]*overlay{}
}

// SetLive swaps in live data.
func (s *Service) SetLive(feed *gtfs.FeedMessage, alerts []store.Alert) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if feed != nil {
		s.feed, s.feedAt = feed, gtfsrt.FeedTimestamp(feed)
	}
	if alerts != nil {
		s.alerts = alerts
	}
	s.overlays = map[int64]*overlay{}
}

// refresh updates live data when it is old. It runs on demand, so an idle app
// doesn't download the 1 MB feed around the clock; whoever asks while a
// refresh is under way waits for it.
func (s *Service) refresh(ctx context.Context) {
	s.refreshing.Lock()
	defer s.refreshing.Unlock()
	s.mu.Lock()
	fresh := s.now().Sub(s.tried) < liveEvery
	s.mu.Unlock()
	if fresh || s.Trips == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	feed, err := s.Trips.Fetch(ctx)
	if err != nil {
		log.Printf("ERROR trip updates (using what we have): %v", err)
	}
	var alerts []store.Alert
	if s.Alerts != nil {
		if alerts, err = s.Alerts(ctx); err != nil {
			log.Printf("ERROR planner alerts (using what we have): %v", err)
		}
	}
	s.SetLive(feed, alerts)
	s.mu.Lock()
	s.tried = s.now()
	s.mu.Unlock()
}

// Status is reported by the health endpoint.
type Status struct {
	Ready      bool       `json:"ready"`
	Stops      int        `json:"stops"`
	Trips      int        `json:"trips"`
	ValidUntil string     `json:"valid_until"`
	LiveAt     *time.Time `json:"live_at"`
	Tracked    int        `json:"tracked_trips"`
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.net == nil {
		return Status{}
	}
	st := Status{Ready: true, Stops: len(s.net.Stops), Trips: len(s.net.trips), ValidUntil: s.net.Until.Format("2006-01-02")}
	if !s.feedAt.IsZero() {
		t := s.feedAt
		st.LiveAt = &t
	}
	if o := s.overlays[midnight(s.now()).Unix()]; o != nil {
		st.Tracked = o.tracked
	}
	return st
}

// Search finds places by name.
func (s *Service) Search(q string, limit int) ([]Place, error) {
	s.mu.Lock()
	n := s.net
	s.mu.Unlock()
	if n == nil {
		return nil, ErrLoading
	}
	return n.Search(q, limit), nil
}

// snapshot returns a consistent view of the schedule and live data for a date.
func (s *Service) snapshot(t time.Time) (*Network, *day, *overlay, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.net == nil {
		return nil, nil, nil, false, ErrLoading
	}
	base := midnight(t)
	key := base.Unix()
	d := s.days[key]
	if d == nil {
		if len(s.days) >= 3 {
			clear(s.days)
			clear(s.overlays)
		}
		d = s.net.buildDay(base)
		s.days[key] = d
	}
	now := s.now()
	live := s.feed != nil && now.Sub(s.feedAt) < liveStale
	o := s.overlays[key]
	if o == nil {
		feed := s.feed
		if !live {
			feed = nil
		}
		o = s.net.overlayFor(d, feed, s.alerts, now)
		s.overlays[key] = o
	}
	return s.net, d, o, live, nil
}

// Request is a trip to plan. Exactly one of leaving now or ArriveBy applies.
type Request struct {
	FromLat, FromLon float64
	ToLat, ToLon     float64
	ExtraWalkMin     int       // from the rider's door to the From point
	ArriveBy         time.Time // zero = leave as soon as makes sense
}

// Plan is the answer: what to do, and what to do if that goes wrong.
type Plan struct {
	Now     time.Time `json:"now"`
	Live    bool      `json:"live"` // live positions were available
	Best    *Journey  `json:"best"`
	Backup  *Journey  `json:"backup"` // avoids every route Best uses
	Later   *Journey  `json:"later"`  // for missing Best
	Problem *Problem  `json:"problem"`
	WalkMin int       `json:"walk_min"` // walking the whole way; 0 = too far
}

// Problem explains why Best isn't the rider's normal trip.
type Problem struct {
	Route string `json:"route"`
	Kind  string `json:"kind"` // closed | no_service | cancelled | late
	Stop  string `json:"stop,omitempty"`
	Min   int    `json:"min,omitempty"`
	Alert string `json:"alert,omitempty"`
}

func (s *Service) Plan(ctx context.Context, q Request) (*Plan, error) {
	s.refresh(ctx)
	now := s.now()
	when := now
	if !q.ArriveBy.IsZero() {
		when = q.ArriveBy
	}
	n, d, o, live, err := s.snapshot(when)
	if err != nil {
		return nil, err
	}
	from, to := point{q.FromLat, q.FromLon}, point{q.ToLat, q.ToLon}
	extra := int32(q.ExtraWalkMin * 60)
	sec := func(t time.Time) int32 { return int32(t.Sub(d.base) / time.Second) }

	p := &Plan{Now: now, Live: live}
	if m := distance(from.lat, from.lon, to.lat, to.lon); m < 2500 {
		p.WalkMin = max(1, roundMin(walkSeconds(m)+extra))
	}
	// search returns the soonest trip leaving from t, or the last one that
	// arrives in time.
	search := func(v *view, t int32) []ride {
		if q.ArriveBy.IsZero() {
			return v.find(from, to, t+extra+bufferSec)
		}
		deadline := sec(q.ArriveBy)
		at := func(rs []ride) (leave, arrive int32) {
			j := v.journey(from, to, extra, rs)
			return sec(j.LeaveAt), sec(j.ArriveAt)
		}
		// Guess the leaving time from how long the trip takes, then step
		// forward one departure at a time until arriving late. If even the
		// first guess is late, start further back.
		earliest := sec(now)
		probe := v.find(from, to, max(earliest, deadline-90*60)+extra+bufferSec)
		if probe == nil {
			return nil
		}
		leave, arrive := at(probe)
		took := arrive - leave
		for _, slack := range []int32{15 * 60, 45 * 60, 120 * 60} {
			var best []ride
			try := max(earliest, deadline-took-slack)
			for range 12 {
				rs := v.find(from, to, try+extra+bufferSec)
				if rs == nil {
					break
				}
				leave, arrive := at(rs)
				if arrive > deadline {
					break
				}
				best = rs
				try = leave + 60
			}
			if best != nil || try == earliest {
				return best
			}
		}
		return nil
	}

	start := sec(now)
	v := &view{n: n, d: d, o: o}
	best := search(v, start)
	usual := search(&view{n: n, d: d}, start)
	p.Problem = v.problem(usual, best)
	if best == nil {
		if p.WalkMin > 0 || p.Problem != nil {
			return p, nil
		}
		return nil, ErrNoRoute
	}
	p.Best = v.journey(from, to, extra, best)

	avoid := map[string]bool{}
	for _, r := range best {
		avoid[n.patterns[d.lanes[r.lane].pattern].route] = true
	}
	backup := search(&view{n: n, d: d, o: o, skip: avoid}, start)
	if backup == nil && len(avoid) > 1 {
		// Nothing avoids every route, so at least avoid the first.
		first := n.patterns[d.lanes[best[0].lane].pattern].route
		backup = search(&view{n: n, d: d, o: o, skip: map[string]bool{first: true}}, start)
	}
	p.Backup = v.journey(from, to, extra, backup)
	if q.ArriveBy.IsZero() {
		p.Later = v.journey(from, to, extra, v.find(from, to, sec(p.Best.LeaveAt)+60+extra+bufferSec))
	}
	return p, nil
}

// problem compares the timetable's trip with what is really happening and
// names the first thing wrong with it, if that is why Best differs.
func (v *view) problem(usual, best []ride) *Problem {
	same := len(usual) == len(best)
	for i := 0; same && i < len(usual); i++ {
		same = usual[i] == best[i]
	}
	if same {
		return nil
	}
	for _, r := range usual {
		route := v.n.patterns[v.d.lanes[r.lane].pattern].route
		run := v.d.lanes[r.lane].runs[r.run]
		dep, arr := v.n.schedDep(run, r.board), v.n.schedArr(run, r.off)
		if w := covers(v.o.noRoute[route], dep); w != nil {
			return &Problem{Route: route, Kind: "no_service", Alert: w.why}
		}
		for _, c := range []struct {
			pos int
			t   int32
		}{{r.board, dep}, {r.off, arr}} {
			if w := v.closedAt(r.lane, c.pos, c.t); w != nil {
				name, _ := placeName(v.n.Stops[v.stopAt(r.lane, c.pos)].Name, false)
				return &Problem{Route: route, Kind: "closed", Stop: name, Alert: w.why}
			}
		}
		if lr := v.lr(r.lane, r.run); lr != nil {
			if lr.dep[r.board] == gone {
				if lr.dep[len(lr.dep)-1] == gone && lr.arr[len(lr.arr)-1] == gone {
					return &Problem{Route: route, Kind: "cancelled"}
				}
				continue
			}
			if late := (lr.dep[r.board] - dep) / 60; late >= 5 {
				return &Problem{Route: route, Kind: "late", Min: int(late)}
			}
		}
	}
	return nil
}
