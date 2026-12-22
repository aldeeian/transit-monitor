package planner

import (
	"slices"
	"time"
)

// day is every trip that could matter around one calendar date: that date's
// own trips, the ones still running from the night before, and the next
// morning's. Times are seconds from the date's midnight.
type day struct {
	base  time.Time
	lanes []lane
	at    [][]laneStop // by stop: where each lane calls
	index map[runKey]runRef
}

type laneStop struct{ lane, pos int32 }

// lane is a pattern's trips in order, none overtaking another by schedule,
// so the next departure can be found by binary search.
type lane struct {
	pattern int32
	runs    []run
}

type run struct {
	trip  int32
	shift int32 // seconds from base to the trip's own service day
}

type runKey struct {
	trip  int32
	shift int32
}

type runRef struct{ lane, run int32 }

func (n *Network) buildDay(base time.Time) *day {
	d := &day{base: base, at: make([][]laneStop, len(n.Stops)), index: map[runKey]runRef{}}
	byPattern := make([][]run, len(n.patterns))
	for off := -1; off <= 1; off++ {
		date := base.AddDate(0, 0, off)
		runs := make([]bool, len(n.services))
		for i := range n.services {
			runs[i] = n.services[i].runsOn(date)
		}
		for i, t := range n.trips {
			if runs[t.service] {
				byPattern[t.pattern] = append(byPattern[t.pattern], run{int32(i), int32(off * 86400)})
			}
		}
	}
	for p, runs := range byPattern {
		slices.SortFunc(runs, func(a, b run) int { return int(n.schedDep(a, 0)) - int(n.schedDep(b, 0)) })
		first := len(d.lanes)
		stops := len(n.patterns[p].stops)
	next:
		for _, r := range runs {
			for l := first; l < len(d.lanes); l++ {
				prev := d.lanes[l].runs[len(d.lanes[l].runs)-1]
				if n.neverEarlier(prev, r, stops) {
					d.lanes[l].runs = append(d.lanes[l].runs, r)
					continue next
				}
			}
			d.lanes = append(d.lanes, lane{pattern: int32(p), runs: []run{r}})
		}
	}
	for l, ln := range d.lanes {
		for pos, s := range n.patterns[ln.pattern].stops {
			d.at[s] = append(d.at[s], laneStop{int32(l), int32(pos)})
		}
		for i, r := range ln.runs {
			d.index[runKey{r.trip, r.shift}] = runRef{int32(l), int32(i)}
		}
	}
	return d
}

func (n *Network) neverEarlier(a, b run, stops int) bool {
	for i := range stops {
		if n.schedDep(b, i) < n.schedDep(a, i) || n.schedArr(b, i) < n.schedArr(a, i) {
			return false
		}
	}
	return true
}

func (n *Network) schedDep(r run, pos int) int32 {
	return r.shift + int32(n.dep[int(n.trips[r.trip].offset)+pos])*60
}

func (n *Network) schedArr(r run, pos int) int32 {
	return r.shift + int32(n.arr[int(n.trips[r.trip].offset)+pos])*60
}
