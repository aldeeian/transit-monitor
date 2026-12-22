// Package calgary holds the city's clock. Alberta stopped changing clocks in
// 2026 and stays at UTC-6 all year. Time zone databases older than that still
// fall back an hour in November, so the offset is fixed here instead of being
// looked up in whatever database a server happens to have.
package calgary

import "time"

var Zone = time.FixedZone("ABT", -6*60*60)

// Midnight returns the start of t's calendar day in Calgary.
func Midnight(t time.Time) time.Time {
	y, m, d := t.In(Zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, Zone)
}
