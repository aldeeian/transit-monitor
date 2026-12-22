// Package planner answers "when should I leave, and what if my bus is out?"
// from the city's published schedule, its live trip updates and its service
// alerts. Everything is held in memory; no per-rider data is kept.
package planner

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"transit-monitor/internal/calgary"
)

// Network is one version of the schedule. It is immutable once loaded.
type Network struct {
	Stops    []Stop
	stopByID map[string]int32
	patterns []pattern
	trips    []trip
	tripByID map[string]int32
	services []service
	grid     map[[2]int32][]int32
	places   []Place
	changes  [][]change // by stop: other stops close enough to change at
	Until    time.Time  // last day the schedule covers

	// Stop times are flat minute counts from the service day's midnight; a
	// trip owns the pattern's length of them starting at its offset.
	arr, dep []uint16
}

type change struct{ stop, walk int32 }

type Stop struct {
	ID, Name string
	Lat, Lon float64
}

// pattern is a route's exact list of stops; trips that skip or add a stop
// belong to a different pattern.
type pattern struct {
	route string
	rail  bool
	stops []int32
}

type trip struct {
	id       string
	headsign string
	pattern  int32
	service  int32
	offset   int32
}

type service struct {
	days       [7]bool // indexed by time.Weekday
	start, end string  // YYYYMMDD
	added      map[string]bool
	removed    map[string]bool
}

func (s *service) runsOn(day time.Time) bool {
	key := day.Format("20060102")
	if s.added[key] {
		return true
	}
	return !s.removed[key] && s.days[day.Weekday()] && s.start <= key && key <= s.end
}

// Load parses a GTFS zip. Trips whose service has already ended are dropped.
func Load(data []byte, now time.Time) (*Network, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open schedule zip: %w", err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	n := &Network{stopByID: map[string]int32{}, tripByID: map[string]int32{}, grid: map[[2]int32][]int32{}}

	serviceByID := map[string]int32{}
	if err := readCSV(files["calendar.txt"], func(get func(string) string) error {
		s := service{start: get("start_date"), end: get("end_date"), added: map[string]bool{}, removed: map[string]bool{}}
		for i, d := range []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"} {
			s.days[i] = get(d) == "1"
		}
		serviceByID[get("service_id")] = int32(len(n.services))
		n.services = append(n.services, s)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := readCSV(files["calendar_dates.txt"], func(get func(string) string) error {
		id := get("service_id")
		i, ok := serviceByID[id]
		if !ok { // a service defined only by its dates
			i = int32(len(n.services))
			serviceByID[id] = i
			n.services = append(n.services, service{added: map[string]bool{}, removed: map[string]bool{}})
		}
		if get("exception_type") == "1" {
			n.services[i].added[get("date")] = true
		} else {
			n.services[i].removed[get("date")] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}
	yesterday := now.In(calgary.Zone).AddDate(0, 0, -1).Format("20060102")
	last := ""
	live := make([]bool, len(n.services))
	for i, s := range n.services {
		end := s.end
		for d := range s.added {
			end = max(end, d)
		}
		live[i] = end >= yesterday
		last = max(last, end)
	}
	n.Until, _ = time.ParseInLocation("20060102", last, calgary.Zone)

	if err := readCSV(files["stops.txt"], func(get func(string) string) error {
		lat, err1 := strconv.ParseFloat(strings.TrimSpace(get("stop_lat")), 64)
		lon, err2 := strconv.ParseFloat(strings.TrimSpace(get("stop_lon")), 64)
		if err := errors.Join(err1, err2); err != nil {
			return fmt.Errorf("stop %s: %w", get("stop_id"), err)
		}
		i := int32(len(n.Stops))
		n.stopByID[get("stop_id")] = i
		n.Stops = append(n.Stops, Stop{ID: get("stop_id"), Name: strings.TrimSpace(get("stop_name")), Lat: lat, Lon: lon})
		c := cell(lat, lon)
		n.grid[c] = append(n.grid[c], i)
		return nil
	}); err != nil {
		return nil, err
	}

	rail := map[string]bool{}
	if err := readCSV(files["routes.txt"], func(get func(string) string) error {
		rail[get("route_id")] = get("route_type") == "0"
		return nil
	}); err != nil {
		return nil, err
	}
	type tripInfo struct {
		route, headsign string
		service         int32
	}
	info := map[string]tripInfo{}
	if err := readCSV(files["trips.txt"], func(get func(string) string) error {
		if s, ok := serviceByID[get("service_id")]; ok && live[s] {
			info[strings.Clone(get("trip_id"))] = tripInfo{strings.Clone(get("route_id")), strings.Clone(get("trip_headsign")), s}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// stop_times.txt is over 100 MB, so it is streamed. A trip's rows are
	// contiguous; each finished trip is filed under its pattern.
	patternByKey := map[string]int32{}
	type row struct {
		seq      int
		stop     int32
		arr, dep uint16
	}
	var rows []row
	current := ""
	flush := func() error {
		in, ok := info[current]
		if !ok || len(rows) < 2 {
			return nil
		}
		slices.SortFunc(rows, func(a, b row) int { return a.seq - b.seq })
		var key strings.Builder
		key.WriteString(in.route)
		for _, r := range rows {
			fmt.Fprintf(&key, ",%d", r.stop)
		}
		p, ok := patternByKey[key.String()]
		if !ok {
			p = int32(len(n.patterns))
			patternByKey[key.String()] = p
			stops := make([]int32, len(rows))
			for i, r := range rows {
				stops[i] = r.stop
			}
			// Route IDs carry a schedule version ("7-20803"); alerts and live
			// updates use only the number in front.
			number, _, _ := strings.Cut(in.route, "-")
			n.patterns = append(n.patterns, pattern{route: number, rail: rail[in.route], stops: stops})
		}
		n.tripByID[current] = int32(len(n.trips))
		n.trips = append(n.trips, trip{id: current, headsign: in.headsign, pattern: p, service: in.service, offset: int32(len(n.dep))})
		for _, r := range rows {
			n.arr = append(n.arr, r.arr)
			n.dep = append(n.dep, r.dep)
		}
		return nil
	}
	if err := readCSV(files["stop_times.txt"], func(get func(string) string) error {
		if id := get("trip_id"); id != current {
			if err := flush(); err != nil {
				return err
			}
			current, rows = strings.Clone(id), rows[:0]
		}
		if _, ok := info[current]; !ok {
			return nil
		}
		stop, ok := n.stopByID[get("stop_id")]
		if !ok {
			return fmt.Errorf("trip %s uses unknown stop %q", current, get("stop_id"))
		}
		seq, err := strconv.Atoi(get("stop_sequence"))
		if err != nil {
			return fmt.Errorf("trip %s: %w", current, err)
		}
		a, err1 := minutes(get("arrival_time"))
		d, err2 := minutes(get("departure_time"))
		if err := errors.Join(err1, err2); err != nil {
			return fmt.Errorf("trip %s: %w", current, err)
		}
		rows = append(rows, row{seq, stop, a, d})
		return nil
	}); err != nil {
		return nil, err
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(n.trips) == 0 {
		return nil, errors.New("schedule has no current trips")
	}
	n.arr, n.dep = slices.Clip(n.arr), slices.Clip(n.dep)
	n.changes = make([][]change, len(n.Stops))
	for i, s := range n.Stops {
		for _, nb := range n.near(s.Lat, s.Lon, transferMeters) {
			if nb.stop != int32(i) {
				n.changes[i] = append(n.changes[i], change{nb.stop, walkSeconds(nb.meters)})
			}
		}
	}
	n.buildPlaces()
	return n, nil
}

// minutes parses HH:MM:SS, where HH runs past 24 for trips after midnight.
func minutes(s string) (uint16, error) {
	h, rest, ok := strings.Cut(strings.TrimSpace(s), ":")
	m, _, ok2 := strings.Cut(rest, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || !ok2 || err1 != nil || err2 != nil || hh < 0 || hh > 60 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	return uint16(hh*60 + mm), nil
}

// readCSV calls fn for each row. Values passed to fn are only valid during
// the call unless cloned: the reader reuses its buffer.
func readCSV(f *zip.File, fn func(get func(string) string) error) error {
	if f == nil {
		return errors.New("schedule zip is missing a file")
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	defer rc.Close()
	r := csv.NewReader(rc)
	r.ReuseRecord = true
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	head, err := r.Read()
	if err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))] = i
	}
	var rec []string
	get := func(name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return rec[i]
		}
		return ""
	}
	for {
		rec, err = r.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		if err := fn(get); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
}

const cellDeg = 0.005 // about 550 m north-south, 350 m east-west

func cell(lat, lon float64) [2]int32 {
	return [2]int32{int32(math.Floor(lat / cellDeg)), int32(math.Floor(lon / cellDeg))}
}

type nearby struct {
	stop   int32
	meters float64
}

// near lists stops within meters of a point, closest first.
func (n *Network) near(lat, lon, meters float64) []nearby {
	var out []nearby
	c := cell(lat, lon)
	dy := int32(meters/550) + 1
	dx := int32(meters/345) + 1
	for y := c[0] - dy; y <= c[0]+dy; y++ {
		for x := c[1] - dx; x <= c[1]+dx; x++ {
			for _, s := range n.grid[[2]int32{y, x}] {
				if d := distance(lat, lon, n.Stops[s].Lat, n.Stops[s].Lon); d <= meters {
					out = append(out, nearby{s, d})
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b nearby) int { return int(math.Copysign(1, a.meters-b.meters)) })
	return out
}

// distance in meters; flat-earth is within a few centimeters at city scale.
func distance(lat1, lon1, lat2, lon2 float64) float64 {
	const perDeg = 111_195
	dy := (lat2 - lat1) * perDeg
	dx := (lon2 - lon1) * perDeg * math.Cos((lat1+lat2)/2*math.Pi/180)
	return math.Hypot(dx, dy)
}

// walkSeconds turns a straight line into walking time: streets add about 30%,
// and 1.25 m/s is an unhurried pace.
func walkSeconds(meters float64) int32 { return int32(math.Ceil(meters * 1.3 / 1.25)) }
