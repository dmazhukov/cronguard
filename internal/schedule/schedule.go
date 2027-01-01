// Package schedule parses cron expressions and answers when a run was due.
//
// A slot is a moment at which kube-controller-manager would start a Job, so
// this package uses the same parser, robfig/cron, with the same fields. Across
// a daylight-saving change that means: a wall-clock time that does not exist
// has no slot, and one that occurs twice has two. In Africa/Cairo, Asia/Beirut,
// Australia/Lord_Howe and Pacific/Chatham robfig can skip a slot near the change.
//
// Without a time zone the schedule is read in UTC, while
// kube-controller-manager uses its own local zone. Control planes run in UTC.
package schedule

import (
	"errors"
	"time"

	"github.com/robfig/cron/v3"
)

// Schedule is a parsed cron expression.
type Schedule struct {
	expr *cron.SpecSchedule
}

// ParseInLocation parses a 5-field cron expression or a descriptor such as
// @daily. A CRON_TZ= or TZ= prefix in the expression wins over loc.
func ParseInLocation(expr string, loc *time.Location) (s *Schedule, err error) {
	// robfig slices out of range when a zone prefix is not followed by a
	// space, as in "TZ=UTC".
	defer func() {
		if recover() != nil {
			err = errors.New("a CRON_TZ=/TZ= prefix must be followed by a space and a cron expression")
		}
	}()
	parsed, err := cron.ParseStandard(expr)
	if err != nil {
		return nil, err
	}
	spec, ok := parsed.(*cron.SpecSchedule)
	if !ok {
		// It counts from the previous run, so no run is ever late or missed.
		return nil, errors.New("@every is not supported; use a cron expression")
	}
	if spec.Location == time.Local { // no zone prefix
		spec.Location = loc
	}
	return &Schedule{expr: spec}, nil
}

// NextSlot returns the first slot after from. It reports false for a schedule
// that never fires, such as February 30.
func (s *Schedule) NextSlot(from time.Time) (time.Time, bool) {
	// robfig gives up after five years, and the rarest schedule, February 29,
	// pauses for eight around 2100. It can also stand still at the end of
	// daylight saving in Pacific/Chatham.
	for range 3 {
		next := s.expr.Next(from)
		switch {
		case next.After(from):
			return next, true
		case next.IsZero():
			from = from.AddDate(4, 0, 0)
		default:
			from = from.Add(time.Hour)
		}
	}
	return time.Time{}, false
}

// Prev returns the last slot at or before at. It reports false if the schedule
// never fires.
func (s *Schedule) Prev(at time.Time) (time.Time, bool) {
	// The latest lo with a slot in (lo, at] is found by bisection: walking
	// from slot to slot could take half a million steps.
	lo, hi := at.AddDate(-9, 0, 0), at
	slot, ok := s.NextSlot(lo)
	if !ok || slot.After(at) {
		return time.Time{}, false
	}
	for hi.Sub(lo) > time.Second {
		mid := lo.Add(hi.Sub(lo) / 2)
		if next, ok := s.NextSlot(mid); ok && !next.After(at) {
			lo, slot = mid, next
		} else {
			hi = mid
		}
	}
	return slot, true
}

// maxMissed bounds the work for a minutely schedule that stopped long ago.
const maxMissed = 100_000

// MissedRunsSince counts the slots after lastStart that are at least grace
// old, up to maxMissed.
func (s *Schedule) MissedRunsSince(lastStart, now time.Time, grace time.Duration) int {
	due := now.Add(-grace)
	missed := 0
	for next, ok := s.NextSlot(lastStart); ok && !next.After(due) && missed < maxMissed; next, ok = s.NextSlot(next) {
		missed++
	}
	return missed
}
