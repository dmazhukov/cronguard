// Package history merges the run records in a status with newer ones.
package history

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
)

// maxRecords is the most the CRD accepts.
const maxRecords = 100

// Merge combines existing and incoming records, the last started first, and
// keeps the running ones and the last limit to finish. Running ones do not
// count: they would push out the failures that an alert is waiting for. An
// incoming record replaces the existing one with the same JobName.
func Merge(existing, incoming []monitoringv1alpha1.ExecutionRecord, limit int) []monitoringv1alpha1.ExecutionRecord {
	byName := make(map[string]monitoringv1alpha1.ExecutionRecord, len(existing)+len(incoming))
	for _, r := range existing {
		byName[r.JobName] = r
	}
	for _, r := range incoming {
		prev, ok := byName[r.JobName]
		if !ok {
			byName[r.JobName] = r
			continue
		}
		// A Job never leaves a final phase, so Running over a finished record is
		// a stale view, unless it started later: that is a new Job reusing the name.
		if isTerminal(prev.Phase) && !isTerminal(r.Phase) && !r.StartTime.After(prev.StartTime.Time) {
			continue
		}
		// A Job does not say when it was due.
		r.ExpectedStartTime, r.DriftSeconds = prev.ExpectedStartTime, prev.DriftSeconds
		byName[r.JobName] = r
	}

	finished := Finished(slices.Collect(maps.Values(byName)))
	for _, r := range finished[min(limit, len(finished)):] {
		delete(byName, r.JobName)
	}
	out := slices.SortedFunc(maps.Values(byName), lastStartedFirst)
	return out[:min(maxRecords, len(out))]
}

// Finished returns the finished runs, the last to end first. Runs that overlap
// may end in another order than they started.
func Finished(records []monitoringv1alpha1.ExecutionRecord) []monitoringv1alpha1.ExecutionRecord {
	var out []monitoringv1alpha1.ExecutionRecord
	for _, r := range records {
		if isTerminal(r.Phase) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b monitoringv1alpha1.ExecutionRecord) int {
		return cmp.Or(end(b).Compare(end(a)), lastStartedFirst(a, b))
	})
	return out
}

// end of a finished run, or its start if the Job does not tell.
func end(r monitoringv1alpha1.ExecutionRecord) time.Time {
	if r.EndTime != nil {
		return r.EndTime.Time
	}
	return r.StartTime.Time
}

func lastStartedFirst(a, b monitoringv1alpha1.ExecutionRecord) int {
	return cmp.Or(b.StartTime.Compare(a.StartTime.Time), strings.Compare(b.JobName, a.JobName))
}

func isTerminal(p monitoringv1alpha1.ExecutionPhase) bool {
	return p == monitoringv1alpha1.ExecutionPhaseSucceeded || p == monitoringv1alpha1.ExecutionPhaseFailed
}
