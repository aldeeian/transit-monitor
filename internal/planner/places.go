package planner

import (
	"regexp"
	"slices"
	"strings"
)

// Place is somewhere a rider can search for: a station, or an intersection
// with its stops in every direction merged into one entry.
type Place struct {
	Label  string   `json:"label"`
	Lat    float64  `json:"lat"`
	Lon    float64  `json:"lon"`
	Routes []string `json:"routes"`

	words []string
	rail  bool
	trips int
}

var (
	directionRe = regexp.MustCompile(`(?i)^(?:NB|SB|EB|WB)\b\s*|\s*\(?\b(?:NB|SB|EB|WB)\b[^)]*\)?$|\s*\(Free Fare Zone\)`)
	wordRe      = regexp.MustCompile(`[a-z0-9]+`)
	spaceRe     = regexp.MustCompile(`\s+`)
	lowerCodes  = map[string]string{
		"AV": "Ave", "ST": "St", "DR": "Dr", "RD": "Rd", "TR": "Trail", "BV": "Blvd", "WY": "Way", "GA": "Gate",
		"CR": "Cres", "PL": "Pl", "PK": "Park", "PW": "Pkwy", "CI": "Circle", "LI": "Link", "GR": "Green", "HL": "Hill",
	}
	// How people type a word -> how stop names write it.
	synonyms = map[string]string{
		"avenue": "ave", "av": "ave", "street": "st", "drive": "dr", "road": "rd", "tr": "trail", "boulevard": "blvd",
		"bv": "blvd", "crescent": "cres", "place": "pl", "lrt": "ctrain", "train": "ctrain", "stn": "station",
		"mt": "mount", "north": "n", "south": "s", "uofc": "university", "ucalgary": "university", "mru": "royal",
		"center": "centre", "calgary": "", "and": "", "at": "", "of": "", "the": "",
	}
)

func (n *Network) buildPlaces() {
	routes := make([]map[string]bool, len(n.Stops))
	trips := make([]int, len(n.Stops))
	rail := make([]bool, len(n.Stops))
	perPattern := make([]int, len(n.patterns))
	for _, t := range n.trips {
		perPattern[t.pattern]++
	}
	for i, p := range n.patterns {
		for _, s := range p.stops {
			if routes[s] == nil {
				routes[s] = map[string]bool{}
			}
			routes[s][p.route] = true
			trips[s] += perPattern[i]
			rail[s] = rail[s] || p.rail
		}
	}

	type group struct {
		place  Place
		routes map[string]bool
		n      float64
	}
	groups := map[string][]*group{}
	var order []*group
	for i, s := range n.Stops {
		if routes[i] == nil {
			continue // nothing stops here in this schedule
		}
		label, key := placeName(s.Name, rail[i])
		var g *group
		for _, c := range groups[key] {
			if distance(c.place.Lat, c.place.Lon, s.Lat, s.Lon) < 350 {
				g = c
				break
			}
		}
		if g == nil {
			g = &group{place: Place{Label: label, Lat: s.Lat, Lon: s.Lon}, routes: map[string]bool{}}
			groups[key] = append(groups[key], g)
			order = append(order, g)
		}
		g.place.Lat = (g.place.Lat*g.n + s.Lat) / (g.n + 1)
		g.place.Lon = (g.place.Lon*g.n + s.Lon) / (g.n + 1)
		g.n++
		g.place.trips += trips[i]
		g.place.rail = g.place.rail || rail[i]
		if strings.Contains(s.Name, "Free Fare Zone") {
			g.place.words = append(g.place.words, "downtown")
		}
		g.place.words = append(g.place.words, strings.ToLower(s.ID))
		for r := range routes[i] {
			g.routes[r] = true
		}
	}
	for _, g := range order {
		for r := range g.routes {
			g.place.Routes = append(g.place.Routes, r)
		}
		slices.SortFunc(g.place.Routes, func(a, b string) int {
			if len(a) != len(b) {
				return len(a) - len(b)
			}
			return strings.Compare(a, b)
		})
		g.place.words = append(g.place.words, queryWords(g.place.Label)...)
		n.places = append(n.places, g.place)
	}
}

// placeName turns "NB Centre ST N @ 16 AV N" into "Centre St N & 16 Ave N",
// plus a key that is the same for every direction and either street order.
func placeName(raw string, rail bool) (label, key string) {
	s := strings.TrimSpace(directionRe.ReplaceAllString(raw, ""))
	s = strings.NewReplacer("Staion", "Station", "Stn", "Station", " / ", "/", "@", " @ ").Replace(s)
	fields := strings.Fields(s)
	for i, f := range fields {
		if long, ok := lowerCodes[strings.ToUpper(f)]; ok && f == strings.ToUpper(f) {
			fields[i] = long
		}
	}
	s = strings.Join(fields, " ")
	if rail && !strings.Contains(s, "CTrain") {
		s = strings.TrimSuffix(s, " Station") + " CTrain Station"
	}
	parts := strings.Split(s, " @ ")
	sorted := slices.Clone(parts)
	slices.Sort(sorted)
	return spaceRe.ReplaceAllString(strings.Trim(strings.Join(parts, " & "), " &"), " "), strings.ToLower(strings.Join(sorted, "|"))
}

func queryWords(q string) []string {
	var out []string
	for _, w := range wordRe.FindAllString(strings.ToLower(q), -1) {
		if s, ok := synonyms[w]; ok {
			w = s
		}
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// Search finds places whose name contains a word starting with every word
// typed. Stations come first, then the busiest stops.
func (n *Network) Search(q string, limit int) []Place {
	words := queryWords(q)
	if len(words) == 0 {
		return []Place{}
	}
	type hit struct {
		p     *Place
		exact int
	}
	var hits []hit
	for i := range n.places {
		p := &n.places[i]
		exact, ok := 0, true
		for _, w := range words {
			found := false
			for _, pw := range p.words {
				if pw == w {
					exact++
					found = true
					break
				}
				found = found || strings.HasPrefix(pw, w)
			}
			if !found {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, hit{p, exact})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.exact != b.exact {
			return b.exact - a.exact
		}
		if a.p.rail != b.p.rail {
			if a.p.rail {
				return -1
			}
			return 1
		}
		return b.p.trips - a.p.trips
	})
	out := []Place{}
	for _, h := range hits[:min(limit, len(hits))] {
		out = append(out, *h.p)
	}
	return out
}
