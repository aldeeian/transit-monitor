package planner

import (
	"maps"
	"slices"
	"sort"
	"time"
)

const (
	maxRides       = 4
	accessMeters   = 1000.0
	transferMeters = 400.0
	changeSec      = 60     // to step off one vehicle and onto the next
	bufferSec      = 2 * 60 // to be at the first stop early
	transferCost   = 5 * 60 // a change must save this much to be worth it
	horizonSec     = 4 * 3600
	never          = int32(1 << 30)
)

// view is a day's schedule with or without what is known live.
type view struct {
	n    *Network
	d    *day
	o    *overlay        // nil = the plain timetable
	skip map[string]bool // routes to leave out
}

func (v *view) lr(l, r int32) *liveRun {
	if v.o == nil || v.o.runs[l] == nil {
		return nil
	}
	return v.o.runs[l][r]
}

func (v *view) dep(l, r int32, pos int) int32 {
	if x := v.lr(l, r); x != nil {
		return x.dep[pos]
	}
	return v.n.schedDep(v.d.lanes[l].runs[r], pos)
}

func (v *view) arr(l, r int32, pos int) int32 {
	if x := v.lr(l, r); x != nil {
		return x.arr[pos]
	}
	return v.n.schedArr(v.d.lanes[l].runs[r], pos)
}

func (v *view) closedAt(l int32, pos int, t int32) *window {
	if v.o == nil || v.o.closed[l] == nil {
		return nil
	}
	return covers(v.o.closed[l][int32(pos)], t)
}

func (v *view) usable(l int32, t int32) bool {
	route := v.n.patterns[v.d.lanes[l].pattern].route
	return !v.skip[route] && (v.o == nil || covers(v.o.noRoute[route], t) == nil)
}

// next finds the earliest run that can be boarded at pos from time t on.
func (v *view) next(l int32, pos int, t int32) (int32, int32) {
	runs := v.d.lanes[l].runs
	var late, early int32
	if v.o != nil {
		late, early = v.o.late[l], v.o.early[l]
	}
	i := sort.Search(len(runs), func(i int) bool { return v.n.schedDep(runs[i], pos) >= t-late })
	best, at := int32(-1), never
	for ; i < len(runs); i++ {
		if v.n.schedDep(runs[i], pos)-early >= at {
			break
		}
		if dep := v.dep(l, int32(i), pos); dep >= t && dep < at && v.closedAt(l, pos, dep) == nil {
			best, at = int32(i), dep
		}
	}
	return best, at
}

// ride is one vehicle: which run, and where to get on and off.
type ride struct {
	lane, run  int32
	board, off int
}

type point struct{ lat, lon float64 }

// find returns the rides that reach the destination soonest when leaving at
// start, using round-based search (RAPTOR): round k holds the earliest
// arrival at every stop with k rides.
func (v *view) find(from, to point, start int32) []ride {
	n := v.n
	access := n.near(from.lat, from.lon, accessMeters)
	egress := map[int32]int32{}
	for _, e := range n.near(to.lat, to.lon, accessMeters) {
		egress[e.stop] = walkSeconds(e.meters)
	}
	if len(access) == 0 || len(egress) == 0 {
		return nil
	}

	type label struct {
		at   int32
		via  ride
		from int32 // stop walked from after the ride; -1 = got off right here
	}
	best := make([]int32, len(n.Stops))
	for i := range best {
		best[i] = never
	}
	rides := make([]map[int32]label, maxRides+1) // by round: arrivals by vehicle
	ready := make([]map[int32]label, maxRides+1) // by round: vehicle, then maybe a walk
	ready[0] = map[int32]label{}
	for _, a := range access {
		ready[0][a.stop] = label{at: start + walkSeconds(a.meters), from: -1}
	}
	target, bestCost := never, never
	bestRound, bestStop := 0, int32(-1)

	for k := 1; k <= maxRides; k++ {
		rides[k], ready[k] = map[int32]label{}, map[int32]label{}
		// Each lane through a reachable stop, from its first such stop.
		queue := map[int32]int32{}
		for s := range ready[k-1] {
			for _, ls := range v.d.at[s] {
				if p, ok := queue[ls.lane]; !ok || ls.pos < p {
					queue[ls.lane] = ls.pos
				}
			}
		}
		// In a fixed order, so equally good answers don't flicker on refresh.
		for _, l := range slices.Sorted(maps.Keys(queue)) {
			startPos := queue[l]
			stops := n.patterns[v.d.lanes[l].pattern].stops
			cur, board := int32(-1), 0
			for pos := int(startPos); pos < len(stops); pos++ {
				s := stops[pos]
				if cur >= 0 {
					at := v.arr(l, cur, pos)
					if at != gone && at < min(best[s], target) && v.closedAt(l, pos, at) == nil {
						best[s] = at
						rides[k][s] = label{at: at, via: ride{l, cur, board, pos}, from: -1}
						if walk, ok := egress[s]; ok {
							arrive := at + walk
							if cost := arrive + int32(k-1)*transferCost; cost < bestCost {
								bestCost, bestRound, bestStop = cost, k, s
								target = min(target, arrive+transferCost)
							}
						}
					}
				}
				if from, ok := ready[k-1][s]; ok && pos < len(stops)-1 {
					t := from.at
					if k > 1 {
						t += changeSec
					}
					if t > start+horizonSec {
						continue
					}
					if cur < 0 || v.dep(l, cur, pos) == gone || t <= v.dep(l, cur, pos) {
						if r, at := v.next(l, pos, t); r >= 0 && v.usable(l, at) &&
							(cur < 0 || v.dep(l, cur, pos) == gone || at < v.dep(l, cur, pos)) {
							cur, board = r, pos
						}
					}
				}
			}
		}
		if k == maxRides {
			break
		}
		for _, s := range slices.Sorted(maps.Keys(rides[k])) {
			lb := rides[k][s]
			if old, ok := ready[k][s]; !ok || lb.at < old.at {
				ready[k][s] = lb
			}
			for _, nb := range n.changes[s] {
				at := lb.at + nb.walk
				if old, ok := ready[k][nb.stop]; at < best[nb.stop] && (!ok || at < old.at) {
					ready[k][nb.stop] = label{at: at, from: s}
				}
			}
		}
	}
	if bestStop < 0 {
		return nil
	}
	var out []ride
	s := bestStop
	for k := bestRound; k >= 1; k-- {
		via := rides[k][s].via
		out = append(out, via)
		s = n.patterns[v.d.lanes[via.lane].pattern].stops[via.board]
		if k > 1 {
			if f := ready[k-1][s].from; f >= 0 {
				s = f
			}
		}
	}
	slices.Reverse(out)
	v.tighten(out)
	v.nearestBoard(&out[0], from, start)
	return out
}

// nearestBoard keeps the first vehicle but gets on wherever that lets the
// rider leave home last; the search only cares that it was caught.
func (v *view) nearestBoard(r *ride, from point, start int32) {
	stops := v.n.patterns[v.d.lanes[r.lane].pattern].stops
	latest := -never
	board := r.board
	for pos := range r.off {
		s := v.n.Stops[stops[pos]]
		m := distance(from.lat, from.lon, s.Lat, s.Lon)
		dep := v.dep(r.lane, r.run, pos)
		if m > accessMeters || dep == gone || v.closedAt(r.lane, pos, dep) != nil {
			continue
		}
		if leave := dep - walkSeconds(m); leave >= start && leave > latest {
			latest, board = leave, pos
		}
	}
	r.board = board
}

// tighten moves each earlier ride to the latest run that still makes the next
// one, so the wait happens at home and not at a cold stop.
func (v *view) tighten(rs []ride) {
	for i := len(rs) - 2; i >= 0; i-- {
		r, next := &rs[i], rs[i+1]
		limit := v.dep(next.lane, next.run, next.board) - v.changeTime(*r, next)
		for c := r.run + 1; c < int32(len(v.d.lanes[r.lane].runs)); c++ {
			dep, arr := v.dep(r.lane, c, r.board), v.arr(r.lane, c, r.off)
			if v.n.schedDep(v.d.lanes[r.lane].runs[c], r.board) > limit {
				break
			}
			if dep != gone && arr != gone && dep >= v.dep(r.lane, r.run, r.board) && arr <= limit &&
				v.closedAt(r.lane, r.board, dep) == nil && v.closedAt(r.lane, r.off, arr) == nil {
				r.run = c
			}
		}
	}
}

func (v *view) stopAt(l int32, pos int) int32 { return v.n.patterns[v.d.lanes[l].pattern].stops[pos] }

func (v *view) changeTime(a, b ride) int32 {
	s, t := v.stopAt(a.lane, a.off), v.stopAt(b.lane, b.board)
	if s == t {
		return changeSec
	}
	return changeSec + walkSeconds(distance(v.n.Stops[s].Lat, v.n.Stops[s].Lon, v.n.Stops[t].Lat, v.n.Stops[t].Lon))
}

// Journey is one way to make the trip.
type Journey struct {
	LeaveAt  time.Time `json:"leave_at"`
	ArriveAt time.Time `json:"arrive_at"`
	WalkMin  int       `json:"walk_min"`     // to the first stop, from the door
	EndMin   int       `json:"end_walk_min"` // from the last stop
	Rides    []Ride    `json:"rides"`
}

// Ride is one vehicle in a journey.
type Ride struct {
	Route     string    `json:"route"`
	Headsign  string    `json:"headsign"`
	From      string    `json:"from"`
	FromID    string    `json:"from_id"`
	To        string    `json:"to"`
	Depart    time.Time `json:"depart"`
	Arrive    time.Time `json:"arrive"`
	Stops     int       `json:"stops"`
	Live      bool      `json:"live"`
	LateMin   int       `json:"late_min"`
	ChangeMin int       `json:"change_walk_min"` // walk from the previous ride
}

func (v *view) journey(from, to point, extraWalk int32, rs []ride) *Journey {
	if len(rs) == 0 {
		return nil
	}
	at := func(s int32) time.Time { return v.d.base.Add(time.Duration(s) * time.Second) }
	n := v.n
	first, last := rs[0], rs[len(rs)-1]
	b, e := n.Stops[v.stopAt(first.lane, first.board)], n.Stops[v.stopAt(last.lane, last.off)]
	walk := walkSeconds(distance(from.lat, from.lon, b.Lat, b.Lon)) + extraWalk
	end := walkSeconds(distance(e.Lat, e.Lon, to.lat, to.lon))
	j := &Journey{
		LeaveAt:  at(v.dep(first.lane, first.run, first.board) - walk - bufferSec),
		ArriveAt: at(v.arr(last.lane, last.run, last.off) + end),
		WalkMin:  roundMin(walk), EndMin: roundMin(end),
	}
	for i, r := range rs {
		run := v.d.lanes[r.lane].runs[r.run]
		t := n.trips[run.trip]
		label := func(pos int) (string, string) {
			s := n.Stops[v.stopAt(r.lane, pos)]
			name, _ := placeName(s.Name, n.patterns[t.pattern].rail)
			return name, s.ID
		}
		dep, arr := v.dep(r.lane, r.run, r.board), v.arr(r.lane, r.run, r.off)
		out := Ride{
			Route: n.patterns[t.pattern].route, Headsign: t.headsign, Stops: r.off - r.board,
			Depart: at(dep), Arrive: at(arr), Live: v.lr(r.lane, r.run) != nil,
			LateMin: int(dep-n.schedDep(run, r.board)) / 60,
		}
		out.From, out.FromID = label(r.board)
		out.To, _ = label(r.off)
		if i > 0 {
			out.ChangeMin = roundMin(v.changeTime(rs[i-1], r) - changeSec)
		}
		j.Rides = append(j.Rides, out)
	}
	return j
}

func roundMin(sec int32) int { return int(sec+30) / 60 }
