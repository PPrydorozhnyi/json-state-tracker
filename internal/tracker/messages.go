package tracker

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// emptyValue stands for an empty side of an edit, e.g. "17 000 $ → —".
const emptyValue = "—"

func formatEdits(edits []fieldChange, separator string) string {
	lines := make([]string, len(edits))
	for i, edit := range edits {
		lines[i] = cmp.Or(edit.oldValue, emptyValue) + " → " + cmp.Or(edit.newValue, emptyValue)
	}
	return strings.Join(lines, separator)
}

func scanMessages(t *Target, scan scanResult, changes *changeSet) []message {
	photos, rest := changeMessages(t, changes)
	if scan.partialErr != nil {
		text := fmt.Sprintf("[%s] Partial scan of %s (%v), removals not checked.", t.Name, t.Endpoint, scan.partialErr)
		if !rest.isEmpty() {
			text += "\n\n" + formatChanges(t, &rest)
		}
		return slices.Insert(photos, 0, message{text: text})
	}
	if !rest.isEmpty() {
		photos = append(photos, message{text: formatChanges(t, &rest)})
	}
	return photos
}

// changeMessages builds one photo message per added or changed item that has an
// image, and returns the other changes for the caller's text message.
func changeMessages(t *Target, c *changeSet) (photos []message, rest changeSet) {
	photos, rest.added = photoMessages(t, "Added", c.added)
	rest.removed = c.removed
	for _, item := range c.changed {
		if item.imageURL == "" {
			rest.changed = append(rest.changed, item)
			continue
		}
		photos = append(photos, message{
			text:     fmt.Sprintf("[%s] Changed:\n%s\n\n%s", t.Name, formatEdits(item.edits, "\n"), item.value),
			photoURL: item.imageURL,
		})
	}
	return photos, rest
}

// photoMessages builds one photo message per item that has an image, and
// returns the items without one.
func photoMessages(t *Target, heading string, items []trackedItem) (photos []message, rest []trackedItem) {
	for _, item := range items {
		if item.imageURL == "" {
			rest = append(rest, item)
			continue
		}
		photos = append(photos, message{
			text:     fmt.Sprintf("[%s] %s:\n%s", t.Name, heading, item.value),
			photoURL: item.imageURL,
		})
	}
	return photos, rest
}

func formatChanges(t *Target, c *changeSet) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "[%s] State changed: %s\n", t.Name, t.Endpoint)
	writeSection(&buf, "Added", c.added)
	if len(c.changed) > 0 {
		fmt.Fprintf(&buf, "\nChanged (%d):\n", len(c.changed))
		for i, item := range c.changed {
			if i > 0 {
				buf.WriteString("\n")
			}
			fmt.Fprintf(&buf, "  %s\n", formatEdits(item.edits, "\n  "))
			fmt.Fprintf(&buf, "  %s\n", item.value)
		}
	}
	writeSection(&buf, "Removed", c.removed)
	return buf.String()
}

func writeSection(buf *strings.Builder, heading string, items []trackedItem) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(buf, "\n%s (%d):\n", heading, len(items))
	for _, item := range items {
		fmt.Fprintf(buf, "  %s\n", item.value)
	}
}

func baselineMessages(t *Target, scan scanResult) []message {
	if scan.partialErr != nil {
		return []message{{text: fmt.Sprintf("[%s] Partial scan of %s (%v), baseline not saved.", t.Name, t.Endpoint, scan.partialErr)}}
	}
	photos, rest := photoMessages(t, "Baseline", sortedItems(scan.items))

	var text strings.Builder
	fmt.Fprintf(&text, "[%s] First run, baseline of %d values: %s\n", t.Name, len(scan.items), t.Endpoint)
	if len(rest) > 0 {
		text.WriteString("\n")
	}
	for _, item := range rest {
		fmt.Fprintf(&text, "  %s\n", item.value)
	}
	return slices.Insert(photos, 0, message{text: text.String()})
}

func formatIssue(issue guardIssue) string {
	var reasons []string
	if issue.Removed > 0 {
		reasons = append(reasons, fmt.Sprintf("%d of %d values gone", issue.Removed, issue.Total))
	}
	names := issue.EmptiedFields
	if len(names) == 1 {
		reasons = append(reasons, fmt.Sprintf("field %q is empty in every item", names[0]))
	} else if len(names) > 1 {
		quoted := make([]string, len(names))
		for i, name := range names {
			quoted[i] = fmt.Sprintf("%q", name)
		}
		reasons = append(reasons, "fields "+strings.Join(quoted, ", ")+" are empty in every item")
	}
	return strings.Join(reasons, "; ")
}

func guardWarning(t *Target, issue guardIssue, runs int) message {
	msg := fmt.Sprintf("[%s] Suspicious scan of %s: %s (selector broken or page blocked?). "+
		"State kept; the result is accepted if it repeats %d more run(s).",
		t.Name, t.Endpoint, formatIssue(issue), t.Guard.ConfirmRuns-runs)
	return message{text: msg}
}
