package tracker

import (
	"maps"
	"slices"
)

// Removal counts are evidence only when the removal guard trips.
type guardIssue struct {
	EmptiedFields []string `json:"emptied_fields,omitempty"`
	Removed       int      `json:"removed,omitzero"`
	Total         int      `json:"total,omitzero"`
}

func (i guardIssue) isSuspicious() bool {
	return i.Removed > 0 || len(i.EmptiedFields) > 0
}

func (i guardIssue) matches(other guardIssue) bool {
	return i.Removed == other.Removed && i.Total == other.Total &&
		slices.Equal(i.EmptiedFields, other.EmptiedFields)
}

func (g Guard) inspect(c scanComparison) guardIssue {
	total := len(c.oldItems)
	if total == 0 {
		return guardIssue{}
	}
	issue := guardIssue{EmptiedFields: emptiedFields(c)}
	if c.scan.partialErr != nil {
		return issue
	}
	removed := 0
	for key := range c.oldItems {
		if _, isPresent := c.scan.items[key]; !isPresent {
			removed++
		}
	}
	if len(c.scan.items) == 0 || (g.MaxRemovedRatio > 0 && float64(removed)/float64(total) > g.MaxRemovedRatio) {
		issue.Removed, issue.Total = removed, total
	}
	return issue
}

// Only fields actually read in this scan can have emptied. A dropped
// selector or a page with no items provides no evidence of field loss.
func emptiedFields(c scanComparison) []string {
	isFilled := make(map[string]bool)
	for _, item := range c.scan.items {
		for name, val := range item.fields {
			isFilled[name] = isFilled[name] || val != ""
		}
	}
	emptied := make(map[string]struct{})
	for _, item := range c.oldItems {
		for name, val := range item.fields {
			if filled, isRead := isFilled[name]; isRead && !filled && val != "" {
				emptied[name] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(emptied))
}

type guardDecision struct {
	pending           pendingScan
	isAccepted        bool
	shouldWarn        bool
	shouldResetStreak bool
}

// A partial scan can disprove a streak, but missing pages cannot confirm one.
func (g Guard) decide(scan scanResult, issue guardIssue, previous pendingScan) guardDecision {
	if scan.partialErr != nil {
		return guardDecision{
			isAccepted:        !issue.isSuspicious(),
			shouldResetStreak: previous.disprovedBy(scan.items),
		}
	}
	if !issue.isSuspicious() {
		return guardDecision{isAccepted: true}
	}
	keys := slices.Sorted(maps.Keys(scan.items))
	runs := 1
	if previous.Issue.matches(issue) && slices.Equal(previous.Keys, keys) {
		runs += previous.Runs
	}
	if runs >= g.ConfirmRuns {
		return guardDecision{isAccepted: true}
	}
	return guardDecision{
		shouldWarn: runs == 1,
		pending:    pendingScan{Keys: keys, Issue: issue, Runs: runs},
	}
}

func (p pendingScan) disprovedBy(items map[string]trackedItem) bool {
	if p.Runs == 0 {
		return false
	}
	for key, item := range items {
		if _, isKnown := slices.BinarySearch(p.Keys, key); !isKnown {
			return true
		}
		for _, name := range p.Issue.EmptiedFields {
			if item.fields[name] != "" {
				return true
			}
		}
	}
	return false
}
