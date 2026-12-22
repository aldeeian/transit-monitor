package gtfsrt

import (
	"testing"

	gtfs "github.com/MobilityData/gtfs-realtime-bindings/golang/gtfs"
	"google.golang.org/protobuf/proto"
)

func TestHeadlineSaysWhatIsHappening(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"p.m. is not a sentence end",
			"Starting Friday, October 2 at 7 p.m. to Monday, October 5 at 5 a.m., Route 24 will be detoured due to construction. Use nearby stops.",
			"Route 24 will be detoured due to construction."},
		{"date range before subject",
			"Starting Monday, February 23 through Thursday, December 31, route 40 will have a stop closure.",
			"Route 40 will have a stop closure."},
		{"month abbreviation",
			"The 17 Ave SE Transitway bridge is open for single lane alternating bus traffic starting Sept. 23. Expect delays.",
			"The 17 Ave SE Transitway bridge is open for single lane alternating bus traffic starting Sept. 23."},
		{"until further notice",
			"Until further notice, routes 743 and 744 morning service will be detoured at Barlow Trail and 16 Avenue.",
			"Routes 743 and 744 morning service will be detoured at Barlow Trail and 16 Avenue."},
		{"what is in the second sentence",
			"Starting at 7 a.m. Crews are working on Centre Street. Expect delays.",
			"Crews are working on Centre Street."},
		{"what is on the second line",
			"Starting Friday, October 2 at 7 p.m.\nThe stop at 4 Street and 17 Avenue is closed.",
			"The stop at 4 Street and 17 Avenue is closed."},
		{"dates only falls back to the dates", "Starting Friday, October 2.", "Starting Friday, October 2."},
		{"street abbreviation with quadrant",
			"Buses detour via 17 Ave. S.E. until noon. Thanks.", "Buses detour via 17 Ave. S.E. until noon."},
		{"never loses a no",
			"Starting Sunday, December 20 at 8 p.m. through Tuesday, December 22 at 4 a.m., there will be no Blue Line service between Marlborough and Saddletowne.",
			"There will be no Blue Line service between Marlborough and Saddletowne."},
		{"no comma, no cut",
			"Starting Monday there will be no Blue Line service at Rundle Station.",
			"Starting Monday there will be no Blue Line service at Rundle Station."},
		{"keeps the place",
			"On Monday at Rundle Station, elevators will be closed.",
			"On Monday at Rundle Station, elevators will be closed."},
		{"year in the date",
			"From January 4, 2027 to March 1, 2027, stops on 4 Street will not be served.",
			"Stops on 4 Street will not be served."},
		{"street number after the dates",
			"Starting on Monday, December 21, and continuing daily from 7 a.m. - 7 p.m. through Tuesday, December 20, 26 Avenue N.E. will be closed from 52 Street - 56 Street N.E. Route 48 will be affected.",
			"26 Avenue N.E. will be closed from 52 Street - 56 Street N.E."},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := headline(tt.in); got != tt.want {
				t.Errorf("headline = %q\n     want %q", got, tt.want)
			}
		})
	}
}

// Pins a hash computed before the headline rules changed: if this moves, every
// active alert will be logged as "updated" on the next deploy.
func TestSynthesizedHeadlineDoesNotChangeFingerprint(t *testing.T) {
	desc := "Starting Friday, October 2 at 7 p.m. to Monday, October 5, Route 24 will be detoured."
	ev := NormalizeAlerts(feedWith(alertEntity("a1", func(a *gtfs.Alert) {
		a.HeaderText = nil
		a.DescriptionText = &gtfs.TranslatedString{Translation: []*gtfs.TranslatedString_Translation{{Text: proto.String(desc)}}}
	})))[0]
	if ev.Header != "Route 24 will be detoured." {
		t.Fatalf("Header = %q", ev.Header)
	}
	old := ev
	old.Header = "Starting Friday, October 2 at 7 p.m."
	if ev.Fingerprint != fingerprint(old) {
		t.Error("fingerprint no longer matches the one stored by earlier versions")
	}
}

func TestDropGuard(t *testing.T) {
	g := DropGuard{MaxHolds: 2}
	if g.Hold(40, 38) || g.Hold(3, 0) {
		t.Error("normal changes must pass straight through")
	}
	if !g.Hold(40, 0) || !g.Hold(40, 0) {
		t.Error("a sudden mass disappearance should be held")
	}
	if g.Hold(40, 0) {
		t.Error("a lasting clear-out must be accepted")
	}
	g.Hold(40, 0)
	g.Hold(40, 40)
	if !g.Hold(40, 0) || !g.Hold(40, 0) {
		t.Error("a recovery should reset the hold count")
	}
}
