package planner

import (
	"regexp"
	"strings"
	"time"

	gtfs "github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"

	"transit-monitor/internal/calgary"
	"transit-monitor/internal/store"
)

// gone marks a stop a vehicle has passed or will not serve.
const gone int32 = -1 << 30

// liveRun holds predicted times for one trip, in seconds from the day's base.
type liveRun struct {
	arr, dep []int32
	seen     time.Time
}

// overlay is what is known right now on top of one day's schedule.
type overlay struct {
	runs    [][]*liveRun // by lane then run; nil lane = nothing live
	late    []int32      // by lane: the worst delay, to widen the search
	early   []int32
	closed  []map[int32][]window // by lane then stop position
	noRoute map[string][]window
	tracked int
}

type window struct {
	from, to int32
	why      string
}

func covers(ws []window, t int32) *window {
	for i := range ws {
		if ws[i].from <= t && t <= ws[i].to {
			return &ws[i]
		}
	}
	return nil
}

// overlayFor matches predictions and alerts to a day's trips.
func (n *Network) overlayFor(d *day, feed *gtfs.FeedMessage, alerts []store.Alert, now time.Time) *overlay {
	o := &overlay{
		runs: make([][]*liveRun, len(d.lanes)), late: make([]int32, len(d.lanes)), early: make([]int32, len(d.lanes)),
		closed: make([]map[int32][]window, len(d.lanes)), noRoute: map[string][]window{},
	}
	for _, e := range feed.GetEntity() {
		if tu := e.GetTripUpdate(); tu != nil {
			n.applyTrip(d, o, tu, now)
		}
	}
	n.applyAlerts(d, o, alerts)
	return o
}

const daySec = 86400

// applyTrip files one trip update under the run it describes.
//
// Calgary quirk: updates carry no service date, and in the evening every
// predicted time is exactly one day too late (the feed pairs the local time
// with the UTC date). So each candidate service day is tried with the times
// as given and one day earlier, and the match has to be plausible: close to
// that run's schedule and close to now.
func (n *Network) applyTrip(d *day, o *overlay, tu *gtfs.TripUpdate, now time.Time) {
	ti, ok := n.tripByID[tu.GetTrip().GetTripId()]
	if !ok {
		return
	}
	t := n.trips[ti]
	p := n.patterns[t.pattern]
	nowSec := int32(now.Sub(d.base) / time.Second)

	if tu.GetTrip().GetScheduleRelationship() == gtfs.TripDescriptor_CANCELED {
		// No date is given either, so cancel the run nearest to now.
		best, ref := int32(6*3600), runRef{-1, 0}
		for shift := int32(-daySec); shift <= daySec; shift += daySec {
			if r, ok := d.index[runKey{ti, shift}]; ok {
				if gap := abs(n.schedDep(run{ti, shift}, 0) - nowSec); gap < best {
					best, ref = gap, r
				}
			}
		}
		if ref.lane >= 0 {
			lr := &liveRun{arr: make([]int32, len(p.stops)), dep: make([]int32, len(p.stops)), seen: now}
			for i := range lr.arr {
				lr.arr[i], lr.dep[i] = gone, gone
			}
			o.set(d, ref, lr, 0)
		}
		return
	}

	// A loop route can call at the same stop twice, so the position comes from
	// the sequence number when it agrees with the stop, and otherwise from
	// scanning forward.
	type pred struct {
		pos      int
		arr, dep int32
		skipped  bool
	}
	var preds []pred
	pos := 0
	for _, u := range tu.GetStopTimeUpdate() {
		si, ok := n.stopByID[u.GetStopId()]
		if !ok {
			continue
		}
		if q := int(u.GetStopSequence()) - 1; q >= pos && q < len(p.stops) && p.stops[q] == si {
			pos = q
		}
		for pos < len(p.stops) && p.stops[pos] != si {
			pos++
		}
		if pos == len(p.stops) {
			return // the update doesn't fit the published pattern
		}
		if u.GetScheduleRelationship() == gtfs.TripUpdate_StopTimeUpdate_SKIPPED {
			preds = append(preds, pred{pos: pos, skipped: true})
			pos++
			continue
		}
		a, dp := u.GetArrival().GetTime(), u.GetDeparture().GetTime()
		if a == 0 {
			a = dp
		}
		if dp == 0 {
			dp = a
		}
		since := a - d.base.Unix()
		if since < -2*daySec || since > 4*daySec { // the feed has a few zeroed times
			pos++
			continue
		}
		preds = append(preds, pred{pos: pos, arr: int32(since), dep: int32(dp - d.base.Unix())})
		pos++
	}
	first := -1
	for i, pr := range preds {
		if !pr.skipped {
			first = i
			break
		}
	}
	if first < 0 {
		return
	}
	for shift := int32(-daySec); shift <= daySec; shift += daySec {
		r := run{ti, shift}
		ref, ok := d.index[runKey{ti, shift}]
		if !ok {
			continue
		}
		for back := int32(0); back <= daySec; back += daySec {
			at := preds[first].dep - back
			delay := at - n.schedDep(r, preds[first].pos)
			if delay < -20*60 || delay > 3*3600 || at < nowSec-10*60 || at > nowSec+5*3600 {
				continue
			}
			lr := &liveRun{arr: make([]int32, len(p.stops)), dep: make([]int32, len(p.stops)), seen: now}
			for i := range p.stops {
				lr.arr[i], lr.dep[i] = n.schedArr(r, i)+delay, n.schedDep(r, i)+delay
				if i < preds[first].pos && lr.dep[i] < nowSec {
					lr.arr[i], lr.dep[i] = gone, gone // already passed
				}
			}
			lastDelay, k := delay, first
			for i := preds[first].pos; i < len(p.stops); i++ {
				lr.arr[i], lr.dep[i] = n.schedArr(r, i)+lastDelay, n.schedDep(r, i)+lastDelay
				for k < len(preds) && preds[k].pos < i {
					k++
				}
				if k < len(preds) && preds[k].pos == i {
					if preds[k].skipped {
						lr.arr[i], lr.dep[i] = gone, gone
						continue
					}
					lr.arr[i], lr.dep[i] = preds[k].arr-back, preds[k].dep-back
					lastDelay = lr.dep[i] - n.schedDep(r, i)
				}
			}
			for _, pr := range preds[:first] { // skips listed before the first time
				lr.arr[pr.pos], lr.dep[pr.pos] = gone, gone
			}
			// Predictions are not always consistent with each other; time only
			// moves forward along a trip.
			clock := gone
			for i := range p.stops {
				if lr.dep[i] == gone {
					continue
				}
				lr.arr[i] = max(lr.arr[i], clock)
				lr.dep[i] = max(lr.dep[i], lr.arr[i])
				clock = lr.dep[i]
			}
			for i := range p.stops {
				if lr.dep[i] != gone {
					o.widen(ref.lane, lr.dep[i]-n.schedDep(r, i))
				}
			}
			o.set(d, ref, lr, 1)
			return
		}
	}
}

func (o *overlay) set(d *day, ref runRef, lr *liveRun, tracked int) {
	if o.runs[ref.lane] == nil {
		o.runs[ref.lane] = make([]*liveRun, len(d.lanes[ref.lane].runs))
	}
	o.runs[ref.lane][ref.run] = lr
	o.tracked += tracked
}

func (o *overlay) widen(lane, delay int32) {
	o.late[lane] = max(o.late[lane], delay)
	o.early[lane] = max(o.early[lane], -delay)
}

func abs(x int32) int32 { return max(x, -x) }

var (
	closedListRe = regexp.MustCompile(`(?is)closed\s*:(.*?)(?:in lieu|other side of the road|buses|route \d+ will|$)`)
	stopNumberRe = regexp.MustCompile(`#(\d{3,6})\b`)
)

// closedStops lists the stops an alert says are out of use. The feed usually
// attaches them, but some alerts only name them in the text.
func closedStops(a store.Alert) []string {
	ids := append([]string(nil), a.Stops...)
	if len(ids) == 0 {
		for _, m := range closedListRe.FindAllStringSubmatch(a.Description, -1) {
			for _, id := range stopNumberRe.FindAllStringSubmatch(m[1], -1) {
				ids = append(ids, id[1])
			}
		}
	}
	return ids
}

func (n *Network) applyAlerts(d *day, o *overlay, alerts []store.Alert) {
	lanesOf := map[string][]int32{}
	for l, ln := range d.lanes {
		r := n.patterns[ln.pattern].route
		lanesOf[r] = append(lanesOf[r], int32(l))
	}
	for _, a := range alerts {
		w := window{from: -2 * daySec, to: 4 * daySec, why: a.Header}
		if a.StartsAt != nil {
			w.from = clampSec(a.StartsAt.Sub(d.base))
		}
		if a.EndsAt != nil {
			w.to = clampSec(a.EndsAt.Sub(d.base))
		}
		if w.to < 0 || w.from > 2*daySec {
			continue
		}
		stops := map[int32]bool{}
		for _, id := range closedStops(a) {
			if s, ok := n.stopByID[id]; ok {
				stops[s] = true
			}
		}
		for _, route := range a.Routes {
			if len(stops) == 0 {
				if strings.Contains(a.Effect, "no service") {
					o.noRoute[route] = append(o.noRoute[route], w)
				}
				continue
			}
			for _, l := range lanesOf[route] {
				for pos, s := range n.patterns[d.lanes[l].pattern].stops {
					if stops[s] {
						if o.closed[l] == nil {
							o.closed[l] = map[int32][]window{}
						}
						o.closed[l][int32(pos)] = append(o.closed[l][int32(pos)], w)
					}
				}
			}
		}
	}
}

func clampSec(x time.Duration) int32 {
	return int32(min(max(x, -48*time.Hour), 96*time.Hour) / time.Second)
}

func midnight(t time.Time) time.Time { return calgary.Midnight(t) }
