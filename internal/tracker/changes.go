package tracker

import (
	"cmp"
	"maps"
	"slices"
)

type fieldChange struct {
	name, oldValue, newValue string
}

// changedItem is an item whose key stayed the same while one or more tracked
// fields crossed their comparison rule. Its embedded trackedItem holds live
// caption and photo URL for the notification.
type changedItem struct {
	trackedItem
	edits []fieldChange // in configured field order
}

// changeSet is the difference between two scans, sorted by record.
type changeSet struct {
	added, removed []trackedItem
	changed        []changedItem
}

func (c *changeSet) isEmpty() bool {
	return len(c.added)+len(c.removed)+len(c.changed) == 0
}

// scanDiff pairs the reportable changes with the exact state to persist if
// delivery succeeds.
type scanDiff struct {
	nextState map[string]trackedItem
	changes   changeSet
}

type scanComparison struct {
	oldItems map[string]trackedItem
	scan     scanResult
}

// compareScan runs one unified comparison pipeline for both full and partial
// scans. Unchanged and threshold-suppressed fields retain their last accepted
// value; accepted edits advance only their own baselines. Partial scans keep
// unseen saved items instead of reporting them as removed.
func compareScan(fields fieldSet, c scanComparison, confirmedEmptied []string) scanDiff {
	oldItems, newItems := c.oldItems, c.scan.items
	diff := scanDiff{nextState: make(map[string]trackedItem, max(len(oldItems), len(newItems)))}

	for _, item := range sortedItems(newItems) {
		old, isKnown := oldItems[item.key]
		if !isKnown {
			diff.changes.added = append(diff.changes.added, item)
			diff.nextState[item.key] = item
			continue
		}
		edits, nextFields := compareItemFields(fields, old.fields, item.fields, confirmedEmptied)
		diff.nextState[item.key] = trackedItem{
			key:    item.key,
			fields: nextFields,
		}
		if len(edits) > 0 {
			diff.changes.changed = append(diff.changes.changed, changedItem{trackedItem: item, edits: edits})
		}
	}

	for _, item := range oldItems {
		if _, isPresent := newItems[item.key]; isPresent {
			continue
		}
		if c.scan.partialErr != nil {
			diff.nextState[item.key] = item
		} else {
			item.value = cmp.Or(joinDisplay(fields.displayed, item.fields), item.key)
			diff.changes.removed = append(diff.changes.removed, item)
		}
	}
	slices.SortFunc(diff.changes.removed, compareDisplay)
	return diff
}

// compareItemFields decides each field independently: tracked edits that pass
// their threshold advance their baseline and emit an edit; unchanged or
// suppressed fields keep the saved value. Display-only fields refresh only
// when the item has an accepted edit, is newly configured, or was confirmed
// empty by the guard, avoiding state churn on display-only noise.
func compareItemFields(fields fieldSet, oldFields, newFields map[string]string, confirmedEmptied []string) (edits []fieldChange, nextFields map[string]string) {
	nextFields = make(map[string]string, len(fields.all))
	for _, f := range fields.tracked {
		oldVal, isSaved := oldFields[f.Name]
		newVal := newFields[f.Name]
		if !isSaved {
			nextFields[f.Name] = newVal
			continue
		}
		if f.Threshold.isSignificant(oldVal, newVal) {
			edits = append(edits, fieldChange{name: f.Name, oldValue: oldVal, newValue: newVal})
			nextFields[f.Name] = newVal
		} else {
			nextFields[f.Name] = oldVal
		}
	}

	hasAcceptedEdit := len(edits) > 0
	for _, f := range fields.all {
		if f.isTracked() {
			continue
		}
		oldVal, isSaved := oldFields[f.Name]
		newVal := newFields[f.Name]
		if !isSaved || hasAcceptedEdit || (slices.Contains(confirmedEmptied, f.Name) && newVal == "") {
			nextFields[f.Name] = newVal
		} else {
			nextFields[f.Name] = oldVal
		}
	}
	return edits, nextFields
}

func sortedItems(items map[string]trackedItem) []trackedItem {
	return slices.SortedFunc(maps.Values(items), compareDisplay)
}

func compareDisplay(a, b trackedItem) int {
	return cmp.Or(cmp.Compare(a.value, b.value), cmp.Compare(a.key, b.key))
}

// isSameState reports whether saving b over a would change nothing. It notices
// fields added to or dropped from config, which save silently with no alert.
func isSameState(a, b map[string]trackedItem) bool {
	return maps.EqualFunc(a, b, func(x, y trackedItem) bool {
		return maps.Equal(x.fields, y.fields)
	})
}
