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
	Values []string `json:"values"` // item keys
	Runs   int      `json:"runs"`
}

// pendingPath is the state path with a ".pending" infix, e.g.
// state/opera.json -> state/opera.pending.json.
func pendingPath(statePath string) string {
	return strings.TrimSuffix(statePath, ".json") + ".pending.json"
}

// suspicion explains why a scan more likely means a broken selector or a
// blocked page than real changes, or returns "" for a normal scan. Suspicious
// is: everything gone, more than MaxRemovedRatio of the saved items gone, or a
// field that lost its value in every item.
func (g Guard) suspicion(oldItems, newItems map[string]trackedItem) string {
	if len(oldItems) == 0 {
		return ""
	}
	removed := 0
	for key := range oldItems {
		if _, isPresent := newItems[key]; !isPresent {
			removed++
		}
	}
	isRatioExceeded := g.MaxRemovedRatio > 0 && float64(removed)/float64(len(oldItems)) > g.MaxRemovedRatio
	if len(newItems) == 0 || isRatioExceeded {
		return fmt.Sprintf("%d of %d values gone", removed, len(oldItems))
	}
	if path := emptiedField(oldItems, newItems); path != "" {
		return fmt.Sprintf("field %q is empty in every item", path)
	}
	return ""
}

// emptiedField returns a field that some saved item has a value for, but no new
// item does. Fields no longer in track_fields don't count.
func emptiedField(oldItems, newItems map[string]trackedItem) string {
	isFilled := map[string]bool{} // by path, for fields the new scan has read
	for _, item := range newItems {
		for path, val := range item.fields {
			isFilled[path] = isFilled[path] || val != ""
		}
	}
	for _, item := range oldItems {
		for _, path := range slices.Sorted(maps.Keys(item.fields)) {
			if filled, isRead := isFilled[path]; isRead && !filled && item.fields[path] != "" {
				return path
			}
		}
	}
	return ""
}

// confirmScan decides whether newItems may replace oldItems. A suspicious scan
// is held in the pending file and accepted only once the same items repeat
// Guard.ConfirmRuns runs in a row: legit emptying (sold out, month over) must
// not alert forever, while a one-off broken page must not wipe the state.
func confirmScan(ctx context.Context, t *Target, oldItems, newItems map[string]trackedItem, notify notifyFunc) (isAccepted bool, err error) {
	reason := t.Guard.suspicion(oldItems, newItems)
	if reason == "" {
		return true, nil
	}
	path := pendingPath(t.statePath)
	pending, err := loadPending(path)
	if err != nil {
		return false, err
	}
	keys := slices.Sorted(maps.Keys(newItems))
	runs := 1
	if slices.Equal(pending.Values, keys) {
		runs = pending.Runs + 1
	}
	if runs >= t.Guard.ConfirmRuns {
		t.logf("suspicious scan confirmed by %d runs, accepting it", runs)
		return true, nil
	}

	if err := savePending(path, pendingScan{Values: keys, Runs: runs}); err != nil {
		return false, err
	}
	t.logf("suspicious scan: %s, state kept (run %d of %d)", reason, runs, t.Guard.ConfirmRuns)
	if runs == 1 {
		msg := fmt.Sprintf("[%s] Suspicious scan of %s: %s (selector broken or page blocked?). "+
			"State kept; the result is accepted if it repeats %d more run(s).",
			t.Name, t.Endpoint, reason, t.Guard.ConfirmRuns-runs)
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
	data, err := json.Marshal(pending, jsontext.WithIndent("  "), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}
