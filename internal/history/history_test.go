package history_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	monitoringv1alpha1 "github.com/dmazhukov/cronguard/api/v1alpha1"
	"github.com/dmazhukov/cronguard/internal/history"
)

var phases = map[string]monitoringv1alpha1.ExecutionPhase{
	"R": monitoringv1alpha1.ExecutionPhaseRunning,
	"F": monitoringv1alpha1.ExecutionPhaseFailed,
	"S": monitoringv1alpha1.ExecutionPhaseSucceeded,
}

// records reads "a1F b2R": run a started at 1:00 and failed, run b started at
// 2:00 and is going on.
func records(runs string) []monitoringv1alpha1.ExecutionRecord {
	var out []monitoringv1alpha1.ExecutionRecord
	for _, run := range strings.Fields(runs) {
		start := metav1.Date(2026, 4, 24, int(run[1]-'0'), 0, 0, 0, time.UTC)
		out = append(out, monitoringv1alpha1.ExecutionRecord{JobName: run[:1], StartTime: start, Phase: phases[run[2:]]})
	}
	return out
}

func TestMerge(t *testing.T) {
	for _, tc := range []struct {
		name, existing, incoming string
		limit                    int
		want                     string
	}{
		{"newest first, the name breaks a tie", "a1S", "b2F c2F d3R", 10, "d3R c2F b2F a1S"},
		{"the oldest go beyond the limit", "a1S b2F", "c3S", 2, "c3S b2F"},
		{"running ones do not count", "a1F b2F", "c3R d4R", 2, "d4R c3R b2F a1F"},
		{"a run ends", "a1R", "a1F", 10, "a1F"},
		// Until the Job has a status, its start is the creation time.
		{"a run ends, and started earlier than it seemed", "a2R", "a1F", 10, "a1F"},
		{"a stale view of a finished run", "a1F b1S", "a1R b1R", 10, "b1S a1F"},
		{"a stale view from before the run had a start", "a2S", "a1R", 10, "a2S"},
		{"a new Job with the name of an old one", "a1S", "a2R", 10, "a2R"},
	} {
		if got, want := history.Merge(records(tc.existing), records(tc.incoming), tc.limit), records(tc.want); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, want)
		}
	}
}

func TestMergeKeepsTheLatenessAJobDoesNotTell(t *testing.T) {
	existing := records("a1R")
	existing[0].ExpectedStartTime, existing[0].DriftSeconds = &existing[0].StartTime, ptr.To(int32(7))
	got := history.Merge(existing, records("a1S"), 10)[0]
	if got.ExpectedStartTime != existing[0].ExpectedStartTime || got.DriftSeconds != existing[0].DriftSeconds {
		t.Errorf("got %v", got)
	}
}

// The API server rejects a status with more.
func TestMergeKeepsAtMostAHundred(t *testing.T) {
	var running []monitoringv1alpha1.ExecutionRecord
	for i := range 101 {
		running = append(running, monitoringv1alpha1.ExecutionRecord{JobName: fmt.Sprint(i), Phase: monitoringv1alpha1.ExecutionPhaseRunning})
	}
	if got := len(history.Merge(nil, running, 10)); got != 100 {
		t.Errorf("%d records", got)
	}
}
