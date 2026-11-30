// Package cron parses standard 5-field cron expressions and computes their
// fire times in a time zone (TRG-S1).
//
// Fields are minute, hour, day of month, month and day of week, each a
// list of values, ranges and steps (*/15, 1-5, mon-fri, jan,jul). As in
// standard cron, when both day of month and day of week are restricted, a
// day matches either. Macros: @yearly (@annually), @monthly, @weekly,
// @daily (@midnight) and @hourly.
//
// Times are wall-clock times in the schedule's zone: a time skipped by a
// daylight saving change runs at the shifted time, and a repeated time runs
// once.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed cron expression.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	// domStar and dowStar record unrestricted day fields.
	domStar, dowStar bool
}

var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

type field struct {
	name     string
	min, max int
	names    []string // names[i] is value min+i
}

var (
	minuteF = field{name: "minute", min: 0, max: 59}
	hourF   = field{name: "hour", min: 0, max: 23}
	domF    = field{name: "day of month", min: 1, max: 31}
	monthF  = field{name: "month", min: 1, max: 12, names: []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}}
	// Day of week 7 is also Sunday.
	dowF = field{name: "day of week", min: 0, max: 7, names: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}}
)

// Parse parses an expression.
func Parse(expr string) (Schedule, error) {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "@") {
		m, ok := macros[strings.ToLower(expr)]
		if !ok {
			return Schedule{}, fmt.Errorf("unknown macro %s (use @yearly, @monthly, @weekly, @daily or @hourly)", expr)
		}
		expr = m
	}
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return Schedule{}, fmt.Errorf("want 5 fields (minute hour day-of-month month day-of-week), got %d", len(parts))
	}
	var s Schedule
	var err error
	if s.minute, err = minuteF.parse(parts[0]); err != nil {
		return Schedule{}, err
	}
	if s.hour, err = hourF.parse(parts[1]); err != nil {
		return Schedule{}, err
	}
	if s.dom, err = domF.parse(parts[2]); err != nil {
		return Schedule{}, err
	}
	if s.month, err = monthF.parse(parts[3]); err != nil {
		return Schedule{}, err
	}
	if s.dow, err = dowF.parse(parts[4]); err != nil {
		return Schedule{}, err
	}
	if s.dow&(1<<7) != 0 {
		s.dow |= 1
	}
	s.domStar = parts[2] == "*" || parts[2] == "?"
	s.dowStar = parts[4] == "*" || parts[4] == "?"
	return s, nil
}

func (f field) parse(text string) (uint64, error) {
	var bits uint64
	for _, item := range strings.Split(text, ",") {
		rng, stepText, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("%s: bad step %q", f.name, stepText)
			}
			step = n
		}
		lo, hi := f.min, f.max
		switch {
		case rng == "*" || rng == "?":
			if f.name == dowF.name {
				hi = 6
			}
		default:
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if lo, err = f.value(a); err != nil {
				return 0, err
			}
			hi = lo
			if isRange {
				if hi, err = f.value(b); err != nil {
					return 0, err
				}
				if hi < lo {
					return 0, fmt.Errorf("%s: range %s goes backwards", f.name, rng)
				}
			} else if hasStep {
				hi = f.max // 5/15 means from 5 to the end
			}
		}
		for v := lo; v <= hi; v += step {
			bits |= 1 << v
		}
	}
	return bits, nil
}

func (f field) value(text string) (int, error) {
	for i, n := range f.names {
		if strings.EqualFold(text, n) {
			return f.min + i, nil
		}
	}
	v, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a number", f.name, text)
	}
	if v < f.min || v > f.max {
		return 0, fmt.Errorf("%s: %d is outside %d-%d", f.name, v, f.min, f.max)
	}
	return v, nil
}

func has(bits uint64, v int) bool { return bits&(1<<v) != 0 }

func (s Schedule) dayMatches(t time.Time) bool {
	dom, dow := has(s.dom, t.Day()), has(s.dow, int(t.Weekday()))
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return dow
	case s.dowStar:
		return dom
	}
	return dom || dow
}

// searchYears bounds the search for expressions that never fire, such as
// February 30.
const searchYears = 5

// Next returns the first fire time after t in loc, or the zero time if the
// expression never fires.
func (s Schedule) Next(after time.Time, loc *time.Location) time.Time {
	// Search wall-clock times (normalized in UTC, which has no gaps) and
	// convert a match to loc only at the end.
	w := after.In(loc)
	c := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute()+1, 0, 0, time.UTC)
	limit := c.AddDate(searchYears, 0, 0)
	for c.Before(limit) {
		y, mo, d := c.Date()
		switch {
		case !has(s.month, int(mo)):
			c = time.Date(y, mo+1, 1, 0, 0, 0, 0, time.UTC)
		case !s.dayMatches(c):
			c = time.Date(y, mo, d+1, 0, 0, 0, 0, time.UTC)
		case !has(s.hour, c.Hour()):
			c = time.Date(y, mo, d, c.Hour()+1, 0, 0, 0, time.UTC)
		case !has(s.minute, c.Minute()):
			c = c.Add(time.Minute)
		default:
			t := time.Date(y, mo, d, c.Hour(), c.Minute(), 0, 0, loc)
			if t.Hour() != c.Hour() || t.Minute() != c.Minute() {
				// In a daylight saving gap time.Date moves back; run at the
				// shifted time instead (02:30 -> 03:30).
				_, off := t.Zone()
				t = c.Add(-time.Duration(off) * time.Second).In(loc)
			}
			if t.After(after) {
				return t
			}
			c = c.Add(time.Minute) // a repeated wall-clock time after a DST change
		}
	}
	return time.Time{}
}

// NextN returns up to n fire times after t.
func (s Schedule) NextN(after time.Time, loc *time.Location, n int) []time.Time {
	var out []time.Time
	for len(out) < n {
		after = s.Next(after, loc)
		if after.IsZero() {
			break
		}
		out = append(out, after)
	}
	return out
}
