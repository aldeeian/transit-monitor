package planner

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	gtfs "github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"
	"google.golang.org/protobuf/proto"

	"transit-monitor/internal/calgary"
	"transit-monitor/internal/store"
)

// A small town: home (H1, and H2 a short walk away) to work (W1, W2).
//
//	Route 7  H1 -> M -> W1   every 20 min, 15 min ride
//	Route 9  H2 -> W2        every 30 min, 25 min ride
var town = map[string]string{
	"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\n" +
		"WK,1,1,1,1,1,0,0,20261201,20270101\nSU,0,0,0,0,0,0,1,20261201,20270101\n",
	"calendar_dates.txt": "service_id,date,exception_type\nWK,20261225,2\nSU,20261225,1\n",
	"routes.txt":         "route_id,route_short_name,route_long_name,route_type\n7-1,7,Seven,3\n9-1,9,Nine,3\n",
	"stops.txt": "stop_id,stop_code,stop_name,stop_desc,stop_lat,stop_lon\n" +
		"1001,,\"NB Home ST @ 1 AV N\",,51.0000,-114.0000\n" +
		"1002,,\"SB Home ST @ 2 AV N\",,51.0030,-114.0000\n" +
		"1003,,\"EB Middle RD @ 5 AV N\",,51.0300,-114.0000\n" +
		"1004,,\"WB Work DR @ 9 AV N\",,51.0600,-114.0000\n" +
		"1005,,\"EB Work DR @ 9 AV N\",,51.0605,-114.0000\n",
}

func network(t *testing.T) *Network {
	t.Helper()
	var trips, times strings.Builder
	trips.WriteString("route_id,service_id,trip_id,trip_headsign\n")
	times.WriteString("trip_id,arrival_time,departure_time,stop_id,stop_sequence\n")
	clock := func(m int) string {
		return time.Date(2000, 1, 1, 0, m%60, 0, 0, time.UTC).Format("04:05")[:2] + ":00"
	}
	hm := func(m int) string { return string(rune('0'+m/600)) + string(rune('0'+m/60%10)) + ":" + clock(m) }
	add := func(id, route, svc string, start int, stops []string, offsets []int) {
		trips.WriteString(route + "," + svc + "," + id + ",Downtown\n")
		for i, s := range stops {
			at := hm(start + offsets[i])
			times.WriteString(id + "," + at + "," + at + "," + s + "," + string(rune('1'+i)) + "\n")
		}
	}
	for m := 7 * 60; m <= 25*60; m += 20 {
		add("s"+hm(m)[:5], "7-1", "WK", m, []string{"1001", "1003", "1004"}, []int{0, 8, 15})
	}
	for m := 7*60 + 5; m <= 25*60; m += 30 {
		add("n"+hm(m)[:5], "9-1", "WK", m, []string{"1002", "1005"}, []int{0, 25})
	}
	add("sunday", "7-1", "SU", 10*60, []string{"1001", "1003", "1004"}, []int{0, 8, 15})

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range town {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	for name, body := range map[string]string{"trips.txt": trips.String(), "stop_times.txt": times.String()} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	n, err := Load(buf.Bytes(), at(21, 12, 0))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// at is a December 2026 time in Calgary. The 21st is a Monday.
func at(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, calgary.Zone) }

func service_(t *testing.T, now time.Time) *Service {
	t.Helper()
	s := &Service{Now: func() time.Time { return now }}
	s.Use(network(t))
	return s
}

var homeToWork = Request{FromLat: 51.0000, FromLon: -114.0000, ToLat: 51.0600, ToLon: -114.0000}

func plan(t *testing.T, s *Service, q Request) *Plan {
	t.Helper()
	p, err := s.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func route(j *Journey) string {
	if j == nil {
		return "none"
	}
	return j.Rides[0].Route + " " + j.Rides[0].Depart.In(calgary.Zone).Format("15:04")
}

func feed(now time.Time, updates ...*gtfs.TripUpdate) *gtfs.FeedMessage {
	m := &gtfs.FeedMessage{Header: &gtfs.FeedHeader{GtfsRealtimeVersion: proto.String("0.1"), Timestamp: proto.Uint64(uint64(now.Unix()))}}
	for _, u := range updates {
		m.Entity = append(m.Entity, &gtfs.FeedEntity{Id: u.Trip.TripId, TripUpdate: u})
	}
	return m
}

func update(trip string, stops []string, times ...time.Time) *gtfs.TripUpdate {
	u := &gtfs.TripUpdate{Trip: &gtfs.TripDescriptor{TripId: proto.String(trip)}}
	for i, x := range times {
		ev := &gtfs.TripUpdate_StopTimeEvent{Time: proto.Int64(x.Unix())}
		u.StopTimeUpdate = append(u.StopTimeUpdate, &gtfs.TripUpdate_StopTimeUpdate{
			StopId: proto.String(stops[i]), Arrival: ev, Departure: ev})
	}
	return u
}

var seven = []string{"1001", "1003", "1004"}

func TestPlanGivesTripBackupAndLater(t *testing.T) {
	p := plan(t, service_(t, at(21, 8, 10)), homeToWork)
	if route(p.Best) != "7 08:20" || route(p.Backup) != "9 08:35" || route(p.Later) != "7 08:40" {
		t.Fatalf("best %s, backup %s, later %s", route(p.Best), route(p.Backup), route(p.Later))
	}
	if got := p.Best.LeaveAt; !got.Equal(at(21, 8, 18)) {
		t.Errorf("leave at %s, want 08:18 (two minutes early at the stop)", got.In(calgary.Zone))
	}
	if p.Problem != nil || p.Best.Rides[0].Live {
		t.Errorf("nothing is known live: %+v", p)
	}
	// Walking to the stop counts.
	q := homeToWork
	q.ExtraWalkMin = 10
	if p := plan(t, service_(t, at(21, 8, 10)), q); route(p.Best) != "7 08:40" {
		t.Errorf("with a 10 minute walk: %s, want 7 08:40", route(p.Best))
	}
}

func TestArriveByPicksTheLastTripInTime(t *testing.T) {
	q := homeToWork
	q.ArriveBy = at(22, 9, 0)
	p := plan(t, service_(t, at(21, 20, 0)), q)
	if route(p.Best) != "7 08:40" || p.Best.ArriveAt.After(q.ArriveBy) {
		t.Fatalf("best %s arriving %s", route(p.Best), p.Best.ArriveAt.In(calgary.Zone))
	}
	if route(p.Backup) != "9 08:05" {
		t.Errorf("backup %s, want the 9 that still arrives in time", route(p.Backup))
	}
}

func TestLateBusIsNamedAndReplaced(t *testing.T) {
	now := at(21, 8, 10)
	s := service_(t, now)
	s.SetLive(feed(now,
		update("s08:20", seven, at(21, 8, 50), at(21, 8, 58), at(21, 9, 5)),
		update("s08:40", seven, at(21, 9, 0), at(21, 9, 8), at(21, 9, 15)),
	), nil)
	p := plan(t, s, homeToWork)
	if route(p.Best) != "9 08:35" {
		t.Fatalf("best %s, want the 9 because the 7 is 30 minutes late", route(p.Best))
	}
	if p.Problem == nil || p.Problem.Route != "7" || p.Problem.Kind != "late" || p.Problem.Min != 30 {
		t.Errorf("problem = %+v", p.Problem)
	}
}

// In the evening Calgary's feed stamps every prediction one day too late.
func TestEveningPredictionsDatedTomorrow(t *testing.T) {
	now := at(21, 21, 10)
	s := service_(t, now)
	s.SetLive(feed(now, update("s21:20", seven, at(22, 21, 27), at(22, 21, 35), at(22, 21, 42))), nil)
	r := plan(t, s, homeToWork).Best.Rides[0]
	if !r.Live || r.LateMin != 7 || !r.Depart.Equal(at(21, 21, 27)) {
		t.Fatalf("ride = %+v, want live, 7 minutes late, tonight", r)
	}
	// A prediction that fits no run is ignored rather than trusted.
	s.SetLive(feed(now, update("s21:20", seven, at(22, 3, 0), at(22, 3, 8), at(22, 3, 15))), nil)
	if r := plan(t, s, homeToWork).Best.Rides[0]; r.Live {
		t.Errorf("implausible prediction used: %+v", r)
	}
}

func TestPassedAndCancelledBusesAreNotOffered(t *testing.T) {
	now := at(21, 8, 10)
	s := service_(t, now)
	cancelled := &gtfs.TripUpdate{Trip: &gtfs.TripDescriptor{TripId: proto.String("s08:20"),
		ScheduleRelationship: gtfs.TripDescriptor_CANCELED.Enum()}}
	s.SetLive(feed(now, cancelled), nil)
	p := plan(t, s, homeToWork)
	if route(p.Best) != "7 08:40" || p.Problem == nil || p.Problem.Kind != "cancelled" {
		t.Fatalf("best %s, problem %+v", route(p.Best), p.Problem)
	}
	// The 08:00 left on time and is past the first stop.
	s.SetLive(feed(now, update("s08:00", seven[1:], at(21, 8, 11), at(21, 8, 18))), nil)
	if p := plan(t, s, homeToWork); route(p.Best) != "7 08:20" {
		t.Errorf("best %s, want 7 08:20", route(p.Best))
	}
}

func TestClosedStopReroutes(t *testing.T) {
	s := service_(t, at(21, 8, 10))
	start, end := at(21, 3, 0), at(22, 3, 0)
	closed := store.Alert{Header: "Snow detour", Effect: "significant delays", Routes: []string{"7"}, StartsAt: &start, EndsAt: &end,
		Description: "Stops temporarily closed:\nNorthbound: #1001 and #1003\nStops serviced on the other side of the road:\n#1004"}
	s.SetLive(nil, []store.Alert{closed})
	p := plan(t, s, homeToWork)
	if route(p.Best) != "9 08:35" || p.Problem == nil || p.Problem.Kind != "closed" || p.Problem.Alert != "Snow detour" {
		t.Fatalf("best %s, problem %+v", route(p.Best), p.Problem)
	}
	// It is over by the next morning.
	q := homeToWork
	q.ArriveBy = at(22, 9, 0)
	if p := plan(t, s, q); route(p.Best) != "7 08:40" || p.Problem != nil {
		t.Errorf("after it ends: best %s, problem %+v", route(p.Best), p.Problem)
	}
}

func TestHolidayAndNightService(t *testing.T) {
	// Christmas runs the Sunday schedule: a single bus at 10:00.
	if p := plan(t, service_(t, at(25, 8, 0)), homeToWork); route(p.Best) != "7 10:00" {
		t.Errorf("Christmas: %s", route(p.Best))
	}
	// 24:20 on Monday's schedule is 00:20 on Tuesday.
	if p := plan(t, service_(t, at(22, 0, 5)), homeToWork); route(p.Best) != "7 00:20" {
		t.Errorf("after midnight: %s", route(p.Best))
	}
}

func TestNoRouteAndNotReady(t *testing.T) {
	q := homeToWork
	q.ToLat = 52
	if _, err := service_(t, at(21, 8, 0)).Plan(context.Background(), q); !errors.Is(err, ErrNoRoute) {
		t.Errorf("err = %v, want ErrNoRoute", err)
	}
	if _, err := (&Service{}).Plan(context.Background(), homeToWork); !errors.Is(err, ErrLoading) {
		t.Errorf("err = %v, want ErrLoading", err)
	}
}

func TestSearchMergesDirections(t *testing.T) {
	n := network(t)
	got := n.Search("work drive", 5)
	if len(got) != 1 || got[0].Label != "Work Dr & 9 Ave N" || strings.Join(got[0].Routes, ",") != "7,9" {
		t.Fatalf("got %+v", got)
	}
	if got := n.Search("1003", 5); len(got) != 1 {
		t.Errorf("stop number search: %+v", got)
	}
	if got := n.Search("  ", 5); len(got) != 0 {
		t.Errorf("blank search: %+v", got)
	}
}
