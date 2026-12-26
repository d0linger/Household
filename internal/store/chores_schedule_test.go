package store

import (
	"testing"
	"time"
)

func TestChoreCalendarCandidatesRespectVersionWindows(t *testing.T) {
	for _, test := range []struct {
		name     string
		versions []Record
		from     string
		through  string
		want     []string
	}{
		{
			name: "one-time history before revised effective instant",
			versions: []Record{
				{"id": "new", "rule_kind": "once", "anchor_kind": "scheduled", "starts_on": "2026-11-02", "local_time": "09:00", "timezone": "UTC", "effective_at": "2026-11-02T12:00:00Z"},
				{"id": "old", "rule_kind": "once", "anchor_kind": "scheduled", "starts_on": "2026-11-02", "local_time": "09:00", "timezone": "UTC", "effective_at": "2026-11-02T00:00:00Z", "until": "2026-11-02T12:00:00Z"},
			},
			from: "2026-11-02T00:00:00Z", through: "2026-11-04T00:00:00Z", want: []string{"old"},
		},
		{
			name: "exact effective instant belongs to new revision",
			versions: []Record{
				{"id": "new", "rule_kind": "once", "anchor_kind": "scheduled", "starts_on": "2026-11-02", "local_time": "09:00", "timezone": "UTC", "effective_at": "2026-11-02T09:00:00Z"},
				{"id": "old", "rule_kind": "once", "anchor_kind": "scheduled", "starts_on": "2026-11-02", "local_time": "09:00", "timezone": "UTC", "effective_at": "2026-11-02T00:00:00Z", "until": "2026-11-02T09:00:00Z"},
			},
			from: "2026-11-02T00:00:00Z", through: "2026-11-04T00:00:00Z", want: []string{"new"},
		},
		{
			name: "completion history never supplies calendar cadence",
			versions: []Record{
				{"id": "new", "rule_kind": "once", "anchor_kind": "scheduled", "starts_on": "2026-11-04", "local_time": "09:00", "timezone": "UTC", "effective_at": "2026-11-04T00:00:00Z"},
				{"id": "old", "rule_kind": "days", "interval_value": 1, "anchor_kind": "completion", "starts_on": "2026-11-02", "local_time": "09:00", "timezone": "UTC", "effective_at": "2026-11-02T00:00:00Z", "until": "2026-11-04T00:00:00Z"},
			},
			from: "2026-11-02T00:00:00Z", through: "2026-11-05T00:00:00Z", want: []string{"new"},
		},
		{
			name: "explicit old one-time date stays bounded",
			versions: []Record{
				{"id": "old", "rule_kind": "once", "anchor_kind": "scheduled", "starts_on": "2024-01-01", "local_time": "09:00", "timezone": "UTC", "effective_at": "2024-01-01T00:00:00Z"},
			},
			from: "2024-01-01T00:00:00Z", through: "2026-11-05T00:00:00Z", want: []string{"old"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			from, err := time.Parse(time.RFC3339, test.from)
			if err != nil {
				t.Fatal(err)
			}
			through, err := time.Parse(time.RFC3339, test.through)
			if err != nil {
				t.Fatal(err)
			}
			slots, more, err := choreCandidateSlots(test.versions, from, through, 12)
			if err != nil || more || len(slots) != len(test.want) {
				t.Fatal("effective calendar window", slots, more, err)
			}
			for index, slot := range slots {
				if slot.versionID != test.want[index] {
					t.Errorf("slot %d captured %s, want %s", index, slot.versionID, test.want[index])
				}
			}
		})
	}
}

func TestChoreLegacySuccessorResolvesFoldsLikeTheWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name, due, zone string
		days            int
		want            string
	}{
		{"autumn fold takes the earlier instant", "2026-10-24T02:30:00+02:00", "Europe/Berlin", 1, "2026-10-25T00:30:00Z"},
		{"spring gap moves forward", "2026-03-28T02:30:00+01:00", "Europe/Berlin", 1, "2026-03-29T01:30:00Z"},
		{"ordinary week keeps the wall clock across the change", "2026-10-20T09:00:00+02:00", "Europe/Berlin", 7, "2026-10-27T08:00:00Z"},
		{"seconds stay", "2026-10-20T09:00:42+02:00", "Europe/Berlin", 1, "2026-10-21T07:00:42Z"},
		// A computed successor is not workspace input: the 1900–2200 input
		// range must not fail the completion, and the fold policy still holds.
		{"successor after 2200", "2200-12-31T09:00:00+01:00", "Europe/Berlin", 1, "2201-01-01T08:00:00Z"},
		{"autumn fold after 2200 takes the earlier instant", "2201-10-24T02:30:00+02:00", "Europe/Berlin", 1, "2201-10-25T00:30:00Z"},
		{"spring gap after 2200 moves forward", "2201-03-28T02:30:00+01:00", "Europe/Berlin", 1, "2201-03-29T01:30:00Z"},
		// Monrovia moved from -0:44:30 to GMT on 1972-01-07, so that day's
		// gap ends inside a minute: 00:44:40 is a valid wall time, although
		// 00:44 is not.
		{"seconds after a gap that ends inside a minute", "1972-01-06T01:29:10Z", "Africa/Monrovia", 1, "1972-01-07T00:44:40Z"},
		{"seconds inside a gap that ends inside a minute", "1972-01-06T01:28:50Z", "Africa/Monrovia", 1, "1972-01-07T01:28:50Z"},
		{"seconds in an autumn fold take the earlier instant", "2026-10-24T02:30:15+02:00", "Europe/Berlin", 1, "2026-10-25T00:30:15Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			due, err := time.Parse(time.RFC3339, tc.due)
			if err != nil {
				t.Fatal(err)
			}
			got, err := choreLegacySuccessorDue(due, tc.zone, tc.days)
			if err != nil || got.UTC().Format(time.RFC3339) != tc.want {
				t.Fatalf("choreLegacySuccessorDue(%s, %d) = %v %v, want %s", tc.due, tc.days, got.UTC(), err, tc.want)
			}
		})
	}
}
