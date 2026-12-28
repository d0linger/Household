package civiltime

import (
	"testing"
	"time"
)

func TestResolvePreservesExplicitFoldAndGapPolicy(t *testing.T) {
	for _, tc := range []struct{ zone, day, clock, want, policy string }{
		{"Europe/Vienna", "2026-03-29", "02:30", "2026-03-29T01:30:00Z", "gap_forward"},
		{"Europe/Vienna", "2026-10-25", "02:30", "2026-10-25T00:30:00Z", "fold_earlier"},
		{"Australia/Lord_Howe", "2026-10-04", "02:15", "2026-10-03T15:45:00Z", "gap_forward"},
		{"Pacific/Apia", "2011-12-30", "09:00", "2011-12-30T19:00:00Z", "gap_forward"},
		{"UTC", "2026-01-01", "09:00", "2026-01-01T09:00:00Z", "exact"},
	} {
		t.Run(tc.zone+tc.day, func(t *testing.T) {
			location, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			day, err := time.Parse(time.DateOnly, tc.day)
			if err != nil {
				t.Fatal(err)
			}
			got, policy, err := Resolve(day, tc.clock, location)
			if err != nil || got.Format(time.RFC3339) != tc.want || policy != tc.policy {
				t.Fatal(got, policy, err)
			}
		})
	}
	if _, _, err := Resolve(time.Now(), "09:00", nil); err == nil {
		t.Fatal("missing zone accepted")
	}
	if _, _, err := Resolve(time.Now(), "9:00", time.UTC); err == nil {
		t.Fatal("ambiguous clock form accepted")
	}
}

func TestResolveWallKeepsSecondsInThePolicy(t *testing.T) {
	// Monrovia moved from -0:44:30 to GMT at 1972-01-07 00:00 local time: the
	// wall times from 00:00:00 to 00:44:29 that day do not exist, so the gap
	// ends inside a minute.
	for _, tc := range []struct{ name, zone, wall, want, policy string }{
		{"after a gap that ends inside a minute", "Africa/Monrovia", "1972-01-07T00:44:40", "1972-01-07T00:44:40Z", "exact"},
		{"inside a gap that ends inside a minute", "Africa/Monrovia", "1972-01-07T00:44:20", "1972-01-07T01:28:50Z", "gap_forward"},
		{"autumn fold", "Europe/Vienna", "2026-10-25T02:30:15", "2026-10-25T00:30:15Z", "fold_earlier"},
		{"spring gap", "Europe/Vienna", "2026-03-29T02:30:15", "2026-03-29T01:30:15Z", "gap_forward"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			location, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			wall, err := time.Parse("2006-01-02T15:04:05", tc.wall)
			if err != nil {
				t.Fatal(err)
			}
			got, policy, err := ResolveWall(wall, location)
			if err != nil || got.Format(time.RFC3339Nano) != tc.want || policy != tc.policy {
				t.Fatalf("ResolveWall(%s, %s) = %v %q %v, want %s %q", tc.wall, tc.zone, got, policy, err, tc.want, tc.policy)
			}
		})
	}
	t.Run("reads the wall fields and drops the fraction", func(t *testing.T) {
		location, err := time.LoadLocation("Africa/Monrovia")
		if err != nil {
			t.Fatal(err)
		}
		wall := time.Date(1972, time.January, 7, 0, 44, 40, 500, time.FixedZone("elsewhere", 3600))
		got, policy, err := ResolveWall(wall, location)
		if err != nil || got.Format(time.RFC3339Nano) != "1972-01-07T00:44:40Z" || policy != "exact" {
			t.Fatal(got, policy, err)
		}
	})
	if _, _, err := ResolveWall(time.Now(), nil); err == nil {
		t.Fatal("missing zone accepted")
	}
}
