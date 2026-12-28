package tracker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
)

func trackTarget(ctx context.Context, t *Target, store fileStore, notify notifyFunc) error {
	scan, err := scanTarget(ctx, t)
	if err != nil {
		return fmt.Errorf("fetch failed: %w", err)
	}
	if len(scan.items) == 0 {
		t.logf("warning: item_path %q matched 0 values", t.ItemPath)
	}
	old, err := store.loadState()
	c := scanComparison{oldItems: old, scan: scan}
	if errors.Is(err, fs.ErrNotExist) {
		if sendErr := notifyAll(ctx, notify, baselineMessages(t, scan)); sendErr != nil || scan.partialErr != nil {
			return sendErr
		}
		return saveAccepted(store, c, scan.items)
	}
	if err != nil {
		return fmt.Errorf("load state failed: %w", err)
	}

	issue := t.Guard.inspect(c)
	decision, err := checkGuard(store, t.Guard, scan, issue)
	if err != nil {
		return err
	}
	if !decision.isAccepted {
		t.logf("suspicious scan: %s, state kept (run %d of %d)", formatIssue(issue), decision.pending.Runs, t.Guard.ConfirmRuns)
		if decision.shouldWarn {
			// Evidence is already persisted; this warning is informational.
			if err := notify(ctx, guardWarning(t, issue, decision.pending.Runs)); err != nil {
				t.logf("telegram notify failed: %v", err)
			}
		}
		return nil
	}
	diff := compareScan(t.Fields, c, issue.EmptiedFields)
	if err := notifyAll(ctx, notify, scanMessages(t, scan, &diff.changes)); err != nil {
		return err
	}
	t.logf("%d added, %d changed, %d removed", len(diff.changes.added), len(diff.changes.changed), len(diff.changes.removed))
	return saveAccepted(store, c, diff.nextState)
}

func checkGuard(store fileStore, guard Guard, scan scanResult, issue guardIssue) (guardDecision, error) {
	previous, err := store.loadPending()
	if err != nil {
		return guardDecision{}, err
	}
	decision := guard.decide(scan, issue, previous)
	// A recovered field disproves the old streak even if another broken
	// selector prevents us from accepting this partial scan.
	if decision.shouldResetStreak {
		if err := store.clearPending(); err != nil {
			return guardDecision{}, err
		}
	}
	if !decision.isAccepted {
		if scan.partialErr != nil {
			return decision, fmt.Errorf("partial scan (%w) with %s, state kept", scan.partialErr, formatIssue(issue))
		}
		return decision, store.savePending(decision.pending)
	}
	return decision, nil
}

// A nil previous snapshot means first run: even an empty baseline must be written.
func saveAccepted(store fileStore, c scanComparison, next map[string]trackedItem) error {
	if c.oldItems == nil || !isSameState(c.oldItems, next) {
		if err := store.saveState(next); err != nil {
			return err
		}
	}
	if c.scan.partialErr == nil {
		return store.clearPending()
	}
	return nil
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
