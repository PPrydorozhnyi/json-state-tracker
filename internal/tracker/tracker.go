package tracker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
)

// trackTarget scans one target, reports changes and saves the new state. The
// state is saved only after the notification went out, so a failed send is
// retried by the next run instead of losing the change.
func trackTarget(ctx context.Context, t *Target, notify notifyFunc) error {
	scan, err := scanTarget(ctx, t)
	if err != nil {
		return fmt.Errorf("fetch failed: %w", err)
	}
	if len(scan.values) == 0 {
		t.logf("warning: track_path %q matched 0 values", t.TrackPath)
	}

	oldSet, err := loadSet(t.statePath)
	if errors.Is(err, fs.ErrNotExist) {
		return saveBaseline(ctx, t, scan, notify)
	}
	if err != nil {
		return fmt.Errorf("load state failed: %w", err)
	}

	if scan.partialErr != nil {
		return applyPartialScan(ctx, t, oldSet, scan, notify)
	}
	isAccepted, err := confirmScan(ctx, t, oldSet, scan.values, notify)
	if err != nil || !isAccepted {
		return err
	}
	if err := applyChanges(ctx, t, oldSet, scan.values, notify); err != nil {
		return err
	}
	return removeFile(pendingPath(t.statePath))
}

func saveBaseline(ctx context.Context, t *Target, scan scanResult, notify notifyFunc) error {
	if scan.partialErr != nil {
		t.logf("partial scan on first run, baseline not saved")
		return notify(ctx, fmt.Sprintf("[%s] Partial scan of %s (%v), baseline not saved.", t.Name, t.Endpoint, scan.partialErr))
	}
	t.logf("first run, saving baseline of %d values", len(scan.values))
	if err := notify(ctx, fmt.Sprintf("[%s] First run, saving baseline of %d values.", t.Name, len(scan.values))); err != nil {
		t.logf("telegram notify failed: %v", err)
	}
	return saveSet(t.statePath, scan.values)
}

// applyPartialScan reports only additions: values from unfetched pages would
// otherwise be reported as removed. The saved state becomes old ∪ new.
func applyPartialScan(ctx context.Context, t *Target, oldSet map[string]bool, scan scanResult, notify notifyFunc) error {
	added, _ := diffSets(oldSet, scan.values)
	msg := fmt.Sprintf("[%s] Partial scan of %s (%v), removals not checked.", t.Name, t.Endpoint, scan.partialErr)
	if len(added) > 0 {
		msg += "\n\n" + formatChanges(t, added, nil)
	}
	t.logf("partial scan, %d added", len(added))
	if err := notify(ctx, msg); err != nil {
		return fmt.Errorf("notify failed, state not updated so the next run resends: %w", err)
	}
	if len(added) == 0 {
		return nil
	}
	merged := maps.Clone(oldSet)
	maps.Copy(merged, scan.values)
	return saveSet(t.statePath, merged)
}

func applyChanges(ctx context.Context, t *Target, oldSet, newSet map[string]bool, notify notifyFunc) error {
	added, removed := diffSets(oldSet, newSet)
	if len(added) == 0 && len(removed) == 0 {
		t.logf("no change")
		return nil
	}
	if err := notify(ctx, formatChanges(t, added, removed)); err != nil {
		return fmt.Errorf("notify failed, state not updated so the next run resends: %w", err)
	}
	t.logf("change detected (%d added, %d removed), notification sent", len(added), len(removed))
	return saveSet(t.statePath, newSet)
}
