package tracker

import (
	"fmt"
	"net/url"
	"strings"
)

const fieldSeparator = " | "

// trackedItem is one track_path match.
type trackedItem struct {
	// fields holds each track_fields value by its path, empty ones included.
	// It is set only for targets with item_key.
	fields map[string]string
	// key identifies the item across scans: the joined item_key parts, or
	// value for targets without item_key.
	key string
	// value is the record shown in messages.
	value string
	// imageURL is an absolute http(s) URL, empty when the item has no image. It
	// is never compared or saved: CDN hosts rotate, which would look like changes.
	imageURL string
}

// itemQuery selects items and the parts of each item. All paths except path
// are relative to the matched item.
type itemQuery struct {
	path      string
	imagePath string
	fields    []string
	key       []string
}

func (t *Target) query() itemQuery {
	return itemQuery{path: t.TrackPath, imagePath: t.ImagePath, fields: t.TrackFields, key: t.ItemKey}
}

// fieldReader returns the non-empty values at path inside one matched item.
type fieldReader func(path string) ([]string, error)

// extract returns only the values matching path.
func (d *document) extract(path string) ([]string, error) {
	items, err := d.extractItems(&itemQuery{path: path})
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.value)
	}
	return values, nil
}

// extractItems returns the matched items in document order, without those that
// have no value.
func (d *document) extractItems(q *itemQuery) ([]trackedItem, error) {
	switch {
	case d.html != nil:
		return d.htmlItems(q)
	case d.xml != nil:
		return d.xmlItems(q)
	default:
		return d.jsonItems(q)
	}
}

// appendItem builds an item from ownValue, or from its fields when q has any,
// and appends it to items unless it is empty.
func (d *document) appendItem(items []trackedItem, q *itemQuery, ownValue string, read fieldReader) ([]trackedItem, error) {
	item := trackedItem{value: ownValue}
	if len(q.fields) > 0 {
		fields, err := readFields(q.fields, read)
		if err != nil {
			return nil, err
		}
		item.value = joinRecord(q.fields, fields)
		if len(q.key) > 0 {
			item.fields = fields
		}
	}
	if item.value == "" {
		return items, nil
	}
	item.key = item.value
	if len(q.key) > 0 {
		key, err := readKey(q.key, read)
		if err != nil {
			return nil, fmt.Errorf("item %q: %w", item.value, err)
		}
		item.key = key
	}
	if q.imagePath != "" {
		images, err := read(q.imagePath)
		if err != nil {
			return nil, err
		}
		item.imageURL = d.firstImageURL(images)
	}
	return append(items, item), nil
}

// readFields reads each path. A path with several values contributes all of
// them, space-separated.
func readFields(paths []string, read fieldReader) (map[string]string, error) {
	fields := make(map[string]string, len(paths))
	for _, path := range paths {
		values, err := read(path)
		if err != nil {
			return nil, err
		}
		fields[path] = strings.Join(values, " ")
	}
	return fields, nil
}

// readKey composes the item key. A missing part is an error, because a broken
// key path would otherwise look like every item being replaced.
func readKey(paths []string, read fieldReader) (string, error) {
	parts := make([]string, 0, len(paths))
	for _, path := range paths {
		values, err := read(path)
		if err != nil {
			return "", err
		}
		if len(values) == 0 {
			return "", fmt.Errorf("item_key %q has no value", path)
		}
		parts = append(parts, strings.Join(values, " "))
	}
	return strings.Join(parts, fieldSeparator), nil
}

// joinRecord joins the non-empty fields in the order of paths.
func joinRecord(paths []string, fields map[string]string) string {
	parts := make([]string, 0, len(paths))
	for _, path := range paths {
		if fields[path] != "" {
			parts = append(parts, fields[path])
		}
	}
	return strings.Join(parts, fieldSeparator)
}

// firstImageURL returns the first candidate that is an http(s) URL once
// resolved, which skips the data: URIs lazy-loading pages use as placeholders.
func (d *document) firstImageURL(candidates []string) string {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		resolved := resolveURL(d.base, candidate)
		if strings.HasPrefix(resolved, "http://") || strings.HasPrefix(resolved, "https://") {
			return resolved
		}
	}
	return ""
}

// resolveURL makes a relative ref absolute. Absolute and unparsable refs are
// returned unchanged, so already saved values stay the same.
func resolveURL(base *url.URL, ref string) string {
	u, err := url.Parse(ref)
	if base == nil || err != nil || u.IsAbs() {
		return ref
	}
	return base.ResolveReference(u).String()
}
