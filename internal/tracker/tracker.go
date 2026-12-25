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
	if len(scan.items) == 0 {
		t.logf("warning: track_path %q matched 0 values", t.TrackPath)
	}

	oldItems, err := loadState(t)
	if errors.Is(err, fs.ErrNotExist) {
		return saveBaseline(ctx, t, scan, notify)
	}
	if err != nil {
		return fmt.Errorf("load state failed: %w", err)
	}

	if scan.partialErr != nil {
		return applyPartialScan(ctx, t, oldItems, scan, notify)
	}
	isAccepted, err := confirmScan(ctx, t, oldItems, scan.items, notify)
	if err != nil || !isAccepted {
		return err
	}
	if err := applyChanges(ctx, t, oldItems, scan, notify); err != nil {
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
	t.logf("first run, saving baseline of %d values", len(scan.items))
	photos, rest := photoMessages(t, "Baseline", sortedItems(scan.items))

	var text strings.Builder
	fmt.Fprintf(&text, "[%s] First run, baseline of %d values: %s\n", t.Name, len(scan.items), t.Endpoint)
	if len(rest) > 0 {
		text.WriteString("\n")
	}
	for _, item := range rest {
		fmt.Fprintf(&text, "  %s\n", item.value)
	}
	if err := notifyAll(ctx, notify, slices.Insert(photos, 0, message{text: text.String()})); err != nil {
		return err
	}
	return saveState(t, scan.items)
}

// applyPartialScan reports additions and edits only: items from unfetched pages
// would otherwise be reported as removed. The saved state becomes old ∪ new.
func applyPartialScan(ctx context.Context, t *Target, oldItems map[string]trackedItem, scan scanResult, notify notifyFunc) error {
	if path := emptiedField(oldItems, scan.items); path != "" {
		return fmt.Errorf("partial scan (%w) with field %q empty in every item, state kept", scan.partialErr, path)
	}
	changes := diffItems(oldItems, scan.items, t.TrackFields)
	changes.removed = nil
	photos, rest := changeMessages(t, &changes)
	text := fmt.Sprintf("[%s] Partial scan of %s (%v), removals not checked.", t.Name, t.Endpoint, scan.partialErr)
	if !rest.isEmpty() {
		text += "\n\n" + formatChanges(t, &rest)
	}
	t.logf("partial scan, %d added, %d changed", len(changes.added), len(changes.changed))
	if err := notifyAll(ctx, notify, slices.Insert(photos, 0, message{text: text})); err != nil {
		return err
	}
	merged := maps.Clone(oldItems)
	maps.Copy(merged, scan.items)
	return saveIfChanged(t, oldItems, merged)
}

func applyChanges(ctx context.Context, t *Target, oldItems map[string]trackedItem, scan scanResult, notify notifyFunc) error {
	changes := diffItems(oldItems, scan.items, t.TrackFields)
	if changes.isEmpty() {
		t.logf("no change")
		return saveIfChanged(t, oldItems, scan.items)
	}
	messages, rest := changeMessages(t, &changes)
	if !rest.isEmpty() {
		messages = append(messages, message{text: formatChanges(t, &rest)})
	}
	if err := notifyAll(ctx, notify, messages); err != nil {
		return err
	}
	t.logf("change detected (%d added, %d changed, %d removed), notification sent",
		len(changes.added), len(changes.changed), len(changes.removed))
	return saveState(t, scan.items)
}

func saveIfChanged(t *Target, oldItems, newItems map[string]trackedItem) error {
	if isSameState(oldItems, newItems) {
		return nil
	}
	return saveState(t, newItems)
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
