package tracker

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// emptyValue stands for an empty side of an edit, e.g. "17 000 $ → —".
const emptyValue = "—"

// changedItem is an item whose key stayed the same while its fields changed.
type changedItem struct {
	trackedItem
	edits []string // "old → new", in track_fields order
}

// changeSet is the difference between two scans, sorted by record.
type changeSet struct {
	added, removed []trackedItem
	changed        []changedItem
}

func (c *changeSet) isEmpty() bool {
	return len(c.added)+len(c.removed)+len(c.changed) == 0
}

func diffItems(oldItems, newItems map[string]trackedItem, trackFields []string) changeSet {
	var c changeSet
	for _, item := range sortedItems(newItems) {
		old, isKnown := oldItems[item.key]
		if !isKnown {
			c.added = append(c.added, item)
			continue
		}
		if edits := diffFields(old.fields, item.fields, trackFields); len(edits) > 0 {
			c.changed = append(c.changed, changedItem{trackedItem: item, edits: edits})
		}
	}
	for _, item := range sortedItems(oldItems) {
		if _, isPresent := newItems[item.key]; !isPresent {
			c.removed = append(c.removed, item)
		}
	}
	return c
}

// diffFields skips fields missing from the saved item: they were added to
// track_fields later, so there is no old value to compare with.
func diffFields(oldFields, newFields map[string]string, trackFields []string) []string {
	var edits []string
	for _, path := range trackFields {
		oldValue, isSaved := oldFields[path]
		if newValue := newFields[path]; isSaved && oldValue != newValue {
			edits = append(edits, cmp.Or(oldValue, emptyValue)+" → "+cmp.Or(newValue, emptyValue))
		}
	}
	return edits
}

func sortedItems(items map[string]trackedItem) []trackedItem {
	return slices.SortedFunc(maps.Values(items), func(a, b trackedItem) int {
		return cmp.Or(cmp.Compare(a.value, b.value), cmp.Compare(a.key, b.key))
	})
}

// isSameState reports whether saving b over a would change nothing. It also
// notices fields added to or dropped from track_fields, which are no change to
// report.
func isSameState(a, b map[string]trackedItem) bool {
	return maps.EqualFunc(a, b, func(x, y trackedItem) bool {
		return maps.Equal(x.fields, y.fields)
	})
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
			text:     fmt.Sprintf("[%s] Changed:\n%s\n\n%s", t.Name, strings.Join(item.edits, "\n"), item.value),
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
			for _, edit := range item.edits {
				fmt.Fprintf(&buf, "  %s\n", edit)
			}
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
