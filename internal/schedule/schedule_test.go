package schedule_test

import (
	"testing"
	"time"
	_ "time/tzdata" // the zones below must not depend on the machine

	"github.com/dmazhukov/cronguard/internal/schedule"
)

func in(t *testing.T, zone, expr string) *schedule.Schedule {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	s, err := schedule.ParseInLocation(expr, loc)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func at(t *testing.T, value string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestParseErrors(t *testing.T) {
	for _, expr := range []string{
		"", "not-a-cron", "0 0 2 * * *",
		"@every 1h", " @every 1m", "CRON_TZ=America/New_York @every 1h", "CRON_TZ=UTC \t@every 1m",
		"TZ=UTC", "CRON_TZ=", "TZ=UTC\t0\t3\t*\t*\t*",
	} {
		if _, err := schedule.ParseInLocation(expr, time.UTC); err == nil {
			t.Errorf("%q was accepted", expr)
		}
	}
}

// The slots kube-controller-manager fires, on ordinary days and across every
// kind of clock change.
func TestSlots(t *testing.T) {
	for _, tc := range []struct {
		zone, expr, from string
		want             []string
	}{
		{"UTC", "0 2 * * *", "2026-04-24T02:00:00Z", []string{"2026-04-25T02:00:00Z"}},
		{"UTC", "@hourly", "2026-04-24T01:00:01Z", []string{"2026-04-24T02:00:00Z"}},
		{"America/New_York", "TZ=UTC 0 9 * * *", "2026-04-24T00:00:00Z", []string{"2026-04-24T09:00:00Z"}},
		// 02:30 does not exist on the day the clock springs forward.
		{"America/New_York", "30 2 * * *", "2026-03-06T08:00:00Z",
			[]string{"2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z"}},
		{"Australia/Sydney", "30 2 * * *", "2026-10-02T00:00:00Z",
			[]string{"2026-10-02T16:30:00Z", "2026-10-04T15:30:00Z"}},
		// It exists twice on the day the clock falls back.
		{"Europe/Berlin", "30 2 * * *", "2026-10-23T01:00:00Z",
			[]string{"2026-10-24T00:30:00Z", "2026-10-25T00:30:00Z", "2026-10-25T01:30:00Z", "2026-10-26T01:30:00Z"}},
		// robfig skips midnight after a half-hour change, and stands still here.
		{"Australia/Lord_Howe", "0 0 * * *", "2026-10-03T13:30:00Z", []string{"2026-10-05T13:00:00Z"}},
		{"Pacific/Chatham", "45 3 * * *", "2026-04-04T13:00:00Z",
			[]string{"2026-04-04T14:00:00Z", "2026-04-05T15:00:00Z"}},
		// No February 29 in 2100.
		{"UTC", "0 0 29 2 *", "2024-02-29T00:00:00Z", []string{"2028-02-29T00:00:00Z"}},
		{"UTC", "0 0 29 2 *", "2096-02-29T00:00:00Z", []string{"2104-02-29T00:00:00Z", "2108-02-29T00:00:00Z"}},
		{"UTC", "0 0 30 2 *", "2026-01-01T00:00:00Z", nil},
		{"UTC", "0 0 31 4 *", "2026-01-01T00:00:00Z", nil},
	} {
		s, from := in(t, tc.zone, tc.expr), at(t, tc.from)
		cur := from
		for _, want := range tc.want {
			next, ok := s.NextSlot(cur)
			if !ok || !next.Equal(at(t, want)) {
				t.Fatalf("%s %q: slot after %s is %s, want %s", tc.zone, tc.expr, cur.UTC(), next.UTC(), want)
			}
			for _, when := range []time.Duration{0, 59 * time.Second} {
				if prev, ok := s.Prev(next.Add(when)); !ok || !prev.Equal(next) {
					t.Errorf("%s %q: Prev(%s) is %s", tc.zone, tc.expr, next.Add(when).UTC(), prev.UTC())
				}
			}
			cur = next
		}
		if got := s.MissedRunsSince(from, cur, 0); got != len(tc.want) {
			t.Errorf("%s %q: %d missed up to %s, want %d", tc.zone, tc.expr, got, cur.UTC(), len(tc.want))
		}
		if tc.want == nil {
			if slot, ok := s.NextSlot(from); ok {
				t.Errorf("%q fires at %s", tc.expr, slot)
			}
			if slot, ok := s.Prev(from); ok {
				t.Errorf("%q fired at %s", tc.expr, slot)
			}
		}
	}
}

func TestPrevLooksBackAcrossTheWidestGap(t *testing.T) {
	s := in(t, "UTC", "0 0 29 2 *")
	for when, want := range map[string]string{
		"2026-06-10T12:00:00Z": "2024-02-29T00:00:00Z",
		"2104-02-28T23:59:59Z": "2096-02-29T00:00:00Z",
	} {
		if got, ok := s.Prev(at(t, when)); !ok || !got.Equal(at(t, want)) {
			t.Errorf("Prev(%s) = %s, want %s", when, got, want)
		}
	}
}

// Every slot of a year is found again by Prev and comes strictly after the
// one before it.
func TestPrevInvertsNextSlot(t *testing.T) {
	for _, zone := range []string{"UTC", "America/New_York", "Europe/Berlin", "Australia/Lord_Howe", "Pacific/Chatham", "Antarctica/Troll"} {
		for _, expr := range []string{"0 0 * * *", "30 2 * * *", "45 3 * * *", "0 * * * 0"} {
			s := in(t, zone, expr)
			for cur := at(t, "2026-01-01T00:00:00Z"); cur.Year() < 2027; {
				next, _ := s.NextSlot(cur)
				if !next.After(cur) {
					t.Fatalf("%s %q: %s does not come after %s", zone, expr, next, cur)
				}
				if prev, ok := s.Prev(next); !ok || !prev.Equal(next) {
					t.Fatalf("%s %q: Prev(%s) = %s", zone, expr, next, prev)
				}
				cur = next
			}
		}
	}
}

func TestMissedRunsSince(t *testing.T) {
	start := at(t, "2026-04-24T10:00:00Z")
	for _, tc := range []struct {
		name, expr string
		elapsed    time.Duration
		want       int
	}{
		{"three hours and a half", "0 * * * *", 3*time.Hour + 30*time.Minute, 3},
		{"slot still in grace", "0 * * * *", time.Hour + 59*time.Second, 0},
		{"slot just out of grace", "0 * * * *", time.Hour + time.Minute, 1},
		{"start in the future", "0 * * * *", -time.Hour, 0},
		{"stopped a year ago", "* * * * *", 365 * 24 * time.Hour, 100_000},
	} {
		if got := in(t, "UTC", tc.expr).MissedRunsSince(start, start.Add(tc.elapsed), time.Minute); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}
