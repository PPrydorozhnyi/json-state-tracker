package tracker

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// pendingScan is a suspicious scan waiting for confirmation by later runs.
type pendingScan struct {
	Values []string `json:"values"`
	Runs   int      `json:"runs"`
}

func (p *pendingScan) matches(set map[string]bool) bool {
	return slices.Equal(p.Values, slices.Sorted(maps.Keys(set)))
}

// pendingPath is the state path with a ".pending" infix, e.g.
// state/opera.json -> state/opera.pending.json.
func pendingPath(statePath string) string {
	return strings.TrimSuffix(statePath, ".json") + ".pending.json"
}

// isSuspicious reports a scan that more likely means a broken selector or a
// blocked page than real removals: everything gone, or more than
// MaxRemovedRatio of the saved values gone.
func (g Guard) isSuspicious(oldSet, newSet map[string]bool) bool {
	if len(oldSet) == 0 {
		return false
	}
	if len(newSet) == 0 {
		return true
	}
	if g.MaxRemovedRatio == 0 {
		return false
	}
	_, removed := diffSets(oldSet, newSet)
	return float64(len(removed))/float64(len(oldSet)) > g.MaxRemovedRatio
}

// confirmScan decides whether newSet may replace oldSet. A suspicious scan is
// held in the pending file and accepted only once the same result repeats
// Guard.ConfirmRuns runs in a row: legit emptying (sold out, month over) must
// not alert forever, while a one-off broken page must not wipe the state.
func confirmScan(ctx context.Context, t *Target, oldSet, newSet map[string]bool, notify notifyFunc) (isAccepted bool, err error) {
	if !t.Guard.isSuspicious(oldSet, newSet) {
		return true, nil
	}
	path := pendingPath(t.statePath)
	pending, err := loadPending(path)
	if err != nil {
		return false, err
	}
	runs := 1
	if pending.matches(newSet) {
		runs = pending.Runs + 1
	}
	if runs >= t.Guard.ConfirmRuns {
		t.logf("suspicious scan confirmed by %d runs, accepting it", runs)
		return true, nil
	}

	values := slices.Sorted(maps.Keys(newSet))
	if err := savePending(path, pendingScan{Values: values, Runs: runs}); err != nil {
		return false, err
	}
	_, removed := diffSets(oldSet, newSet)
	t.logf("suspicious scan: %d of %d values gone, state kept (run %d of %d)", len(removed), len(oldSet), runs, t.Guard.ConfirmRuns)
	if runs == 1 {
		msg := fmt.Sprintf("[%s] Suspicious scan of %s: %d of %d values gone (selector broken or page blocked?). "+
			"State kept; the result is accepted if it repeats %d more run(s).",
			t.Name, t.Endpoint, len(removed), len(oldSet), t.Guard.ConfirmRuns-runs)
		// The warning is informational; state is already protected if it fails.
		if err := notify(ctx, message{text: msg}); err != nil {
			t.logf("telegram notify failed: %v", err)
		}
	}
	return false, nil
}

func loadPending(path string) (pendingScan, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return pendingScan{}, nil
	}
	if err != nil {
		return pendingScan{}, err
	}
	var pending pendingScan
	if err := json.Unmarshal(data, &pending); err != nil {
		return pendingScan{}, fmt.Errorf("parse pending file: %w", err)
	}
	return pending, nil
}

func savePending(path string, pending pendingScan) error {
	data, err := json.Marshal(pending, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}
