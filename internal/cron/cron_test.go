package cron

import (
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestNext(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, ny)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct{ expr, after, want string }{
		{"*/15 * * * *", "2026-03-01 10:07", "2026-03-01 10:15"},
		{"0 2 * * *", "2026-03-01 10:07", "2026-03-02 02:00"},
		{"30 9 * * mon-fri", "2026-11-27 10:00", "2026-11-30 09:30"}, // Friday -> Monday
		{"0 0 1 jan,jul *", "2026-02-01 00:00", "2026-07-01 00:00"},
		{"@hourly", "2026-03-01 10:00", "2026-03-01 11:00"},
		{"@weekly", "2026-11-30 10:00", "2026-12-06 00:00"},
		{"0 0 13 * 5", "2026-11-01 00:00", "2026-11-06 00:00"}, // the 13th OR a Friday
		{"0 12 * * 7", "2026-11-30 13:00", "2026-12-06 12:00"}, // 7 is Sunday
		{"5/20 * * * *", "2026-03-01 10:06", "2026-03-01 10:25"},
		{"0 0 29 2 *", "2026-03-01 00:00", "2028-02-29 00:00"},
	}
	for _, c := range cases {
		s, err := Parse(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := s.Next(at(c.after), ny); !got.Equal(at(c.want)) {
			t.Errorf("%s after %s = %s, want %s", c.expr, c.after, got.In(ny).Format("2006-01-02 15:04 MST"), c.want)
		}
	}

	// DST: 2026-03-08 02:30 doesn't exist in New York; it runs at 03:30 EDT.
	s, _ := Parse("30 2 * * *")
	got := s.Next(at("2026-03-07 12:00"), ny)
	if got.Day() != 8 || got.Hour() != 3 || got.Minute() != 30 {
		t.Errorf("spring forward = %s", got)
	}
	// 2026-11-01 01:30 happens twice; it runs once.
	s, _ = Parse("30 1 * * *")
	first := s.Next(at("2026-10-31 12:00"), ny)
	second := s.Next(first, ny)
	if first.Day() != 1 || second.Day() != 2 {
		t.Errorf("fall back: %s then %s", first, second)
	}

	if s, _ := Parse("0 0 30 2 *"); !s.Next(at("2026-01-01 00:00"), ny).IsZero() {
		t.Error("February 30 fired")
	}
	if n := s.NextN(at("2026-01-01 00:00"), time.UTC, 3); len(n) != 3 {
		t.Errorf("NextN = %v", n)
	}
}

func TestParseErrors(t *testing.T) {
	for _, expr := range []string{"", "* * * *", "60 * * * *", "* * * * mon-sun-x", "*/0 * * * *", "5-1 * * * *", "@often", "* * * foo *"} {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) succeeded", expr)
		}
	}
}
