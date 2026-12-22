package gtfsrt

// DropGuard holds back a poll in which most alerts vanish at once. A feed
// that briefly publishes an empty or partial file would otherwise resolve
// everything, then re-announce every alert as new on the next good poll and
// email every subscriber again. A real mass clear-out is accepted once it has
// lasted MaxHolds polls.
type DropGuard struct {
	MaxHolds int
	held     int
}

// Hold reports whether this snapshot should be ignored for now.
func (g *DropGuard) Hold(prev, curr int) bool {
	if prev < 8 || curr*4 > prev {
		g.held = 0
		return false
	}
	if g.held >= g.MaxHolds {
		g.held = 0
		return false
	}
	g.held++
	return true
}
