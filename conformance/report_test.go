package conformance

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestOfficialSuiteOutcomes runs every file of the official Lua 5.5.0 suite
// and asserts each one gets exactly as far as expectations.go records. It
// fails in both directions: a file that regresses, and a file that now gets
// further than recorded, which calls for updating the table and CONFORMANCE.md.
func TestOfficialSuiteOutcomes(t *testing.T) {
	paths, err := suiteFiles()
	if err != nil {
		t.Fatalf("listing suite: %v", err)
	}
	if len(paths) != len(expectations) {
		t.Fatalf("suite has %d files, expectations cover %d", len(paths), len(expectations))
	}
	for _, path := range paths {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			want, ok := expectations[name]
			if !ok {
				t.Fatalf("no expectation recorded")
			}
			got := runFile(path)
			if got.status != want.status {
				t.Errorf("status: want %q, got %q (%s)", want.status, got.status, got.detail)
			}
			if got.stop != want.stop {
				t.Errorf("stops at %q, expected %q (%s)", got.stop, want.stop, got.detail)
			}
		})
	}
}

// TestEveryDivergenceIsRecorded is the conformance assertion that matters: a
// file may stop only because luascript omits a feature on purpose, or because
// it is listed in knownDivergences with what was found. A new disagreement
// with reference Lua fails here.
func TestEveryDivergenceIsRecorded(t *testing.T) {
	for name, want := range expectations {
		note, known := knownDivergences[name]
		switch {
		case want.cause == causeDivergence && !known:
			t.Errorf("%s is recorded as a divergence with no entry in knownDivergences", name)
		case want.cause != causeDivergence && known:
			t.Errorf("%s has a knownDivergences entry but cause %q: %s", name, want.cause, note)
		}
		if want.note == "" {
			t.Errorf("%s has no note saying what was found at the stop", name)
		}
	}
}

// TestKnownDivergenceDetail prints the full error, traceback included, for
// each file recorded as disagreeing with reference Lua, so the next person to
// work on one does not have to rediscover where it comes from.
func TestKnownDivergenceDetail(t *testing.T) {
	for name, note := range knownDivergences {
		t.Logf("%s: %s\n%s", name, note, fullError(filepath.Join(suiteDir, name)))
	}
}

// TestReportIsCurrent prints the table CONFORMANCE.md publishes, so the
// document is regenerated from a run rather than edited by hand.
func TestReportIsCurrent(t *testing.T) {
	paths, err := suiteFiles()
	if err != nil {
		t.Fatalf("listing suite: %v", err)
	}
	byCause := map[string]int{}
	rows := make([]string, 0, len(paths))
	for _, path := range paths {
		name := filepath.Base(path)
		want := expectations[name]
		got := runFile(path)
		byCause[want.cause]++
		stop := got.stop
		if stop == "" {
			stop = "—"
		}
		rows = append(rows, fmt.Sprintf("| `%s` | %s | %s | `%s` | %s |",
			name, got.status, stop, want.cause, want.note))
	}
	sort.Strings(rows)
	causes := make([]string, 0, len(byCause))
	for cause, count := range byCause {
		causes = append(causes, fmt.Sprintf("%s=%d", cause, count))
	}
	sort.Strings(causes)
	t.Logf("\n| File | Status | Stops at | Cause | What was found |\n|---|---|---|---|---|\n%s\ntotals: %s",
		strings.Join(rows, "\n"), strings.Join(causes, " "))
}
