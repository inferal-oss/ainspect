package format

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Since is a point in time as people say it: a span back from now ("3h",
// "5 days", "a few weeks") or a moment ("yesterday", "monday", "9am",
// "dec 10", "2026-12-10 14:00").
type Since struct {
	Span time.Duration // back from now, for a span
	At   time.Time     // for a moment
}

// From is the time it names, as of now: a span moves with now, a moment
// stays put.
func (s Since) From(now time.Time) time.Time {
	if s.Span > 0 {
		return now.Add(-s.Span)
	}
	return s.At
}

// String names it briefly: "last 3h", "since Mon 00:00".
func (s Since) String() string {
	if s.Span > 0 {
		return "last " + Span(s.Span)
	}
	return "since " + s.At.Local().Format("Mon 02 15:04")
}

// Span renders a span briefly and roundly: "45m", "3h", "1h30m", "5 days",
// "2 weeks".
func Span(d time.Duration) string {
	switch {
	case d >= 14*24*time.Hour && d%(7*24*time.Hour) == 0:
		return fmt.Sprintf("%d weeks", d/(7*24*time.Hour))
	case d >= 48*time.Hour:
		days := d.Hours() / 24
		if days == float64(int(days)) {
			return fmt.Sprintf("%d days", int(days))
		}
		return fmt.Sprintf("%.1f days", days)
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", d/time.Hour, d%time.Hour/time.Minute)
	}
	return fmt.Sprintf("%dm", max(d/time.Minute, 1))
}

var (
	numberWords = map[string]float64{
		"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7,
		"eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "fifteen": 15, "twenty": 20, "thirty": 30,
		"couple": 2, "few": 3, "several": 4, "half": 0.5,
	}
	units = map[string]time.Duration{
		"s": time.Second, "sec": time.Second, "secs": time.Second, "second": time.Second, "seconds": time.Second,
		"m": time.Minute, "min": time.Minute, "mins": time.Minute, "minute": time.Minute, "minutes": time.Minute,
		"h": time.Hour, "hr": time.Hour, "hrs": time.Hour, "hour": time.Hour, "hours": time.Hour,
		"d": 24 * time.Hour, "day": 24 * time.Hour, "days": 24 * time.Hour,
		"w": 7 * 24 * time.Hour, "wk": 7 * 24 * time.Hour, "wks": 7 * 24 * time.Hour, "week": 7 * 24 * time.Hour, "weeks": 7 * 24 * time.Hour,
		"mo": 30 * 24 * time.Hour, "month": 30 * 24 * time.Hour, "months": 30 * 24 * time.Hour,
	}
	// Numbers glued to their units: "3h", "1.5d", "2wks", "1d12h".
	glued     = regexp.MustCompile(`^(?:\d+(?:\.\d+)?[a-z]+)+$`)
	gluedTerm = regexp.MustCompile(`(\d+(?:\.\d+)?)([a-z]+)`)
	// A clock time: "9", "09:30", "9am", "9:30 pm".
	clock = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))?\s*(am|pm)?$`)
)

// ParseSince reads a point in time as people say it, as of now.
func ParseSince(s string, now time.Time) (Since, error) {
	in := strings.Join(strings.Fields(strings.ToLower(s)), " ")
	if in == "" {
		return Since{}, fmt.Errorf("empty time")
	}
	t := strings.TrimSuffix(in, " ago")
	for _, p := range []string{"since ", "the ", "last ", "past ", "previous "} {
		t = strings.TrimPrefix(t, p)
	}
	t = strings.TrimPrefix(t, "the ") // "the past …"
	t = strings.TrimSuffix(t, " or so")
	day := func(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 0, 0, 0, 0, t.Location()) }
	switch t {
	case "today", "midnight":
		return Since{At: day(now)}, nil
	case "yesterday":
		return Since{At: day(now).AddDate(0, 0, -1)}, nil
	case "this week":
		wd := (int(now.Weekday()) + 6) % 7 // days since Monday
		return Since{At: day(now).AddDate(0, 0, -wd)}, nil
	case "noon":
		return clockAt(now, 12, 0)
	}
	if t == "this morning" {
		return clockAt(now, 6, 0)
	}
	for i := range 7 {
		wd := time.Weekday(i)
		if name := strings.ToLower(wd.String()); t == name || t == name[:3] {
			back := (int(now.Weekday()) - i + 7) % 7
			return Since{At: day(now).AddDate(0, 0, -back)}, nil
		}
	}
	if h, mi, ok, err := clockOf(t); ok {
		if err != nil {
			return Since{}, fmt.Errorf("%q is not a time of day", s)
		}
		return clockAt(now, h, mi)
	}
	// A day and a time of day: "yesterday 9am", "monday 14:00".
	if d, c, found := strings.Cut(t, " "); found {
		if h, mi, ok, err := clockOf(strings.TrimPrefix(c, "at ")); ok && err == nil {
			if day, err := ParseSince(d, now); err == nil && day.Span == 0 {
				y, mo, dd := day.At.Date()
				at := time.Date(y, mo, dd, h, mi, 0, 0, day.At.Location())
				if at.After(now) && weekday(d) {
					at = at.AddDate(0, 0, -7) // a weekday later today: last week's
				}
				if at.After(now) {
					return Since{}, fmt.Errorf("%q is in the future", s)
				}
				return Since{At: at}, nil
			}
		}
	}
	if d, err := time.ParseDuration(t); err == nil && d > 0 {
		return Since{Span: d}, nil
	}
	if d, ok := spoken(t); ok {
		return Since{Span: d}, nil
	}
	if at, ok := date(t, now); ok {
		return Since{At: at}, nil
	}
	return Since{}, fmt.Errorf("can't read %q as a time; try 3h, 90m, 5 days, 2 weeks, yesterday, monday, 9am or 2026-12-10", s)
}

// weekday says whether t names a day of the week.
func weekday(t string) bool {
	for i := range 7 {
		if name := strings.ToLower(time.Weekday(i).String()); t == name || t == name[:3] {
			return true
		}
	}
	return false
}

// clockOf reads a time of day: "9am", "09:30", "9:30 pm" (a bare number
// isn't one). ok says it looks like one; err that it is out of range.
func clockOf(t string) (h, m int, ok bool, err error) {
	c := clock.FindStringSubmatch(t)
	if c == nil || (c[2] == "" && c[3] == "") {
		return 0, 0, false, nil
	}
	h, _ = strconv.Atoi(c[1])
	m, _ = strconv.Atoi(c[2])
	switch {
	case c[3] != "" && (h == 0 || h > 12):
		return 0, 0, true, fmt.Errorf("out of range")
	case c[3] == "pm" && h < 12:
		h += 12
	case c[3] == "am" && h == 12:
		h = 0
	}
	if h > 23 || m > 59 {
		return 0, 0, true, fmt.Errorf("out of range")
	}
	return h, m, true, nil
}

// clockAt is the latest time of day h:m not after now.
func clockAt(now time.Time, h, m int) (Since, error) {
	y, mo, d := now.Date()
	at := time.Date(y, mo, d, h, m, 0, 0, now.Location())
	if at.After(now) {
		at = at.AddDate(0, 0, -1)
	}
	return Since{At: at}, nil
}

// spoken reads a span in words and numbers, a sum of terms: "5 days",
// "a few weeks", "an hour and a half", "2 days 3 hours", "1d12h",
// "half a day", "week".
func spoken(t string) (time.Duration, bool) {
	t = strings.NewReplacer(",", " ", " and ", " ", "-", " ").Replace(t)
	words := strings.Fields(t)
	var total time.Duration
	n, haveN := 0.0, false
	last := time.Duration(0) // the unit of the last term, for "and a half"
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "of" {
			continue // "a couple of days"
		}
		if v, err := strconv.ParseFloat(w, 64); err == nil {
			if !sane(v) {
				return 0, false
			}
			n, haveN = n+v, true
			continue
		}
		if v, ok := numberWords[w]; ok {
			switch {
			case w == "half" && !haveN && last > 0 && i == len(words)-1:
				total += last / 2 // "an hour and a half"
				return total, total > 0
			case (w == "a" || w == "an") && haveN:
				// "a few", "a couple": the number word follows
			case w == "a" || w == "an":
				if i+1 < len(words) {
					if _, more := numberWords[words[i+1]]; more {
						continue // "a few", "a couple", "a half"
					}
				}
				n, haveN = v, true
			case w == "half" && haveN:
				n *= v // "a half day": a = 1, half → 0.5
			default:
				n, haveN = v, true
			}
			continue
		}
		if glued.MatchString(w) {
			for _, m := range gluedTerm.FindAllStringSubmatch(w, -1) {
				u, ok := units[m[2]]
				if !ok {
					return 0, false
				}
				v, _ := strconv.ParseFloat(m[1], 64)
				if !sane(v) {
					return 0, false
				}
				total += time.Duration(v * float64(u))
				last = u
			}
			continue
		}
		u, ok := units[w]
		if !ok {
			return 0, false
		}
		if !haveN {
			n = 1 // "week", "hour"
		}
		total += time.Duration(n * float64(u))
		last, n, haveN = u, 0, false
	}
	if haveN {
		return 0, false // a number with no unit
	}
	return total, total > 0 && total < 100*365*24*time.Hour
}

// sane is a number of units a span could have: finite and not absurd.
func sane(v float64) bool { return v >= 0 && v < 1e5 }

// date reads a calendar date, with or without a time: "2026-12-10",
// "2026-12-10 14:00", "dec 10", "10 dec", "december 10 9:00". A date
// without a year is the latest such date not after now.
func date(t string, now time.Time) (time.Time, bool) {
	loc := now.Location()
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if at, err := time.ParseInLocation(layout, strings.ToUpper(t), loc); err == nil {
			return at, !at.After(now)
		}
	}
	if at, err := time.Parse(time.RFC3339, strings.ToUpper(t)); err == nil {
		return at, !at.After(now)
	}
	for _, layout := range []string{"Jan 2", "2 Jan", "January 2", "2 January", "Jan 2 15:04", "January 2 15:04", "2 Jan 15:04"} {
		if at, err := time.ParseInLocation(layout, t, loc); err == nil {
			at = time.Date(now.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), 0, 0, loc)
			if at.After(now) {
				at = at.AddDate(-1, 0, 0)
			}
			return at, true
		}
	}
	return time.Time{}, false
}
