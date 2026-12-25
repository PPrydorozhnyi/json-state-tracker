package tracker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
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
	if err := applyChanges(ctx, t, oldSet, scan, notify); err != nil {
		return err
	}
	return removeFile(pendingPath(t.statePath))
}

// saveBaseline sends every item of the first scan, then saves it as the state
// that later runs are compared with.
func saveBaseline(ctx context.Context, t *Target, scan scanResult, notify notifyFunc) error {
	if scan.partialErr != nil {
		t.logf("partial scan on first run, baseline not saved")
		return notify(ctx, message{text: fmt.Sprintf("[%s] Partial scan of %s (%v), baseline not saved.", t.Name, t.Endpoint, scan.partialErr)})
	}
	t.logf("first run, saving baseline of %d values", len(scan.values))
	photos, rest := photoMessages(t, "Baseline", slices.Sorted(maps.Keys(scan.values)), scan.images)

	var text strings.Builder
	fmt.Fprintf(&text, "[%s] First run, baseline of %d values: %s\n", t.Name, len(scan.values), t.Endpoint)
	if len(rest) > 0 {
		text.WriteString("\n")
	}
	for _, v := range rest {
		fmt.Fprintf(&text, "  %s\n", v)
	}
	if err := notifyAll(ctx, notify, slices.Insert(photos, 0, message{text: text.String()})); err != nil {
		return err
	}
	return saveSet(t.statePath, scan.values)
}

// applyPartialScan reports only additions: values from unfetched pages would
// otherwise be reported as removed. The saved state becomes old ∪ new.
func applyPartialScan(ctx context.Context, t *Target, oldSet map[string]bool, scan scanResult, notify notifyFunc) error {
	added, _ := diffSets(oldSet, scan.values)
	photos, rest := photoMessages(t, "Added", added, scan.images)
	text := fmt.Sprintf("[%s] Partial scan of %s (%v), removals not checked.", t.Name, t.Endpoint, scan.partialErr)
	if len(rest) > 0 {
		text += "\n\n" + formatChanges(t, rest, nil)
	}
	t.logf("partial scan, %d added", len(added))
	if err := notifyAll(ctx, notify, slices.Insert(photos, 0, message{text: text})); err != nil {
		return err
	}
	if len(added) == 0 {
		return nil
	}
	merged := maps.Clone(oldSet)
	maps.Copy(merged, scan.values)
	return saveSet(t.statePath, merged)
}

func applyChanges(ctx context.Context, t *Target, oldSet map[string]bool, scan scanResult, notify notifyFunc) error {
	added, removed := diffSets(oldSet, scan.values)
	if len(added) == 0 && len(removed) == 0 {
		t.logf("no change")
		return nil
	}
	messages, rest := photoMessages(t, "Added", added, scan.images)
	if len(rest) > 0 || len(removed) > 0 {
		messages = append(messages, message{text: formatChanges(t, rest, removed)})
	}
	if err := notifyAll(ctx, notify, messages); err != nil {
		return err
	}
	t.logf("change detected (%d added, %d removed), notification sent", len(added), len(removed))
	return saveSet(t.statePath, scan.values)
}

// notifyAll sends messages in order and stops at the first failure. Callers
// must not save the state then, so that the next run resends.
func notifyAll(ctx context.Context, notify notifyFunc, messages []message) error {
	for i, msg := range messages {
		if err := notify(ctx, msg); err != nil {
			return fmt.Errorf("notify failed (%d of %d sent), state not updated so the next run resends: %w", i, len(messages), err)
		}
	}
	return nil
}
