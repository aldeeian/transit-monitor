package gtfsrt

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxHeadline = 160

// abbreviations that end in a period without ending the sentence. Without
// these, "Starting Friday, October 2 at 7 p.m. to Monday..., Route 24 will be
// detoured" was cut to "Starting Friday, October 2 at 7 p.m.".
var (
	timeAbbr   = map[string]bool{"a.m.": true, "p.m.": true}
	alwaysAbbr = map[string]bool{
		"jan.": true, "feb.": true, "mar.": true, "apr.": true, "jun.": true, "jul.": true,
		"aug.": true, "sep.": true, "sept.": true, "oct.": true, "nov.": true, "dec.": true,
		"mon.": true, "tue.": true, "tues.": true, "wed.": true, "thu.": true, "thur.": true,
		"thurs.": true, "fri.": true, "sat.": true, "sun.": true, "no.": true, "approx.": true,
	}
	streetAbbr = map[string]bool{
		"ave.": true, "st.": true, "dr.": true, "rd.": true, "blvd.": true, "tr.": true,
		"cres.": true, "pl.": true, "stn.": true, "n.w.": true, "n.e.": true, "s.w.": true, "s.e.": true,
	}
	quadrantRe = regexp.MustCompile(`^(?:[NS]\.?[EW]\.?|N|S|E|W|LRT|CTrain|Station)\b`)
	calendarRe = regexp.MustCompile(`^(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun|Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)`)

	// A leading "when" clause, which the app shows separately as dates.
	whenPrefixRe = regexp.MustCompile(`(?i)^(?:starting|beginning|effective|from|on|until|between|as of)\b`)
	hasDateRe    = regexp.MustCompile(`(?i)\b(?:(?:mon|tues|wednes|thurs|fri|satur|sun)day|jan|feb|mar|apr|may|june?|july?|aug|sept?|oct|nov|dec|january|february|march|april|august|september|october|november|december|further notice|[ap]\.?m)\b`)
	hasPlaceRe   = regexp.MustCompile(`(?i)\b(?:street|avenue|ave|st|road|rd|trail|tr|drive|dr|boulevard|blvd|way|bridge|station|stn|lrt|stops?|routes?|line)\b`)
	// What can follow a comma while the "when" clause is still going.
	dateGoesOnRe = regexp.MustCompile(`(?i)^(?:20\d\d\b|to\b|at\b|from\b|until\b|through\b|and\b|between\b|(?:mon|tues|wednes|thurs|fri|satur|sun)day|(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec))`)
)

// firstSentence returns text up to the first period that really ends a
// sentence.
func firstSentence(line string) string {
	for i := 0; i < len(line); i++ {
		if line[i] != '.' || i+1 >= len(line) || line[i+1] != ' ' {
			continue
		}
		word := strings.ToLower(line[strings.LastIndexByte(line[:i], ' ')+1 : i+1])
		word = strings.TrimLeft(word, "(")
		next := strings.TrimSpace(line[i+1:])
		r, _ := utf8.DecodeRuneInString(next)
		switch {
		case alwaysAbbr[word]:
			continue
		case timeAbbr[word] && (!unicode.IsUpper(r) || calendarRe.MatchString(next)):
			continue
		case streetAbbr[word] && (!unicode.IsUpper(r) || quadrantRe.MatchString(next)):
			continue
		}
		return line[:i+1]
	}
	return line
}

// dropWhen removes a leading clause that is only about dates. It cuts at a
// comma and nowhere else, and leaves the sentence alone when the clause also
// names a place: a long headline is fine, one that lost its "no" is not.
func dropWhen(s string) string {
	if !whenPrefixRe.MatchString(s) {
		return s
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ',' {
			continue
		}
		rest := strings.TrimSpace(s[i+1:])
		if rest == "" || dateGoesOnRe.MatchString(rest) {
			continue
		}
		if clause := s[:i]; !hasDateRe.MatchString(clause) || hasPlaceRe.MatchString(clause) {
			return s
		}
		return rest
	}
	return s
}

// onlyDates reports whether a sentence says when but not what.
func onlyDates(s string) bool {
	return whenPrefixRe.MatchString(s) && hasDateRe.MatchString(s) && !hasPlaceRe.MatchString(s) && len(s) < 90
}

// headline turns plain alert text into a one-line summary that says what is
// happening: the first sentence that isn't just dates, minus its date clause.
func headline(plain string) string {
	fallback := ""
	for _, line := range strings.Split(plain, "\n") {
		for line = strings.TrimSpace(line); line != ""; {
			s := firstSentence(line)
			line = strings.TrimSpace(line[len(s):])
			if fallback == "" {
				fallback = s
			}
			if what := dropWhen(s); what != s || !onlyDates(s) {
				return truncate(capitalize(what))
			}
		}
	}
	return truncate(fallback)
}

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func truncate(s string) string {
	if len(s) <= maxHeadline {
		return s
	}
	cut := s[:maxHeadline]
	if j := strings.LastIndexByte(cut, ' '); j > 0 {
		cut = cut[:j]
	}
	return strings.ToValidUTF8(cut, "") + "…"
}

// fingerprintHeadline is the original headline rule, kept only as fingerprint
// input. Changing what goes into the hash would mark every active alert as
// "updated" on deploy and fill the public history with changes the agency
// never made.
func fingerprintHeadline(plain string) string {
	line := plain
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSpace(line)
	if i := strings.Index(line, ". "); i >= 0 && i < 160 {
		return line[:i+1]
	}
	if len(line) > 160 {
		cut := line[:160]
		if j := strings.LastIndexByte(cut, ' '); j > 0 {
			cut = cut[:j]
		}
		return cut + "…"
	}
	return line
}
