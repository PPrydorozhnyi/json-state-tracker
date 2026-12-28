package tracker

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"
)

const fieldSeparator = " | "

var keyEscaper = strings.NewReplacer(`\`, `\\`, "|", `\|`)

// trackedItem is one item_path match.
type trackedItem struct {
	// fields holds every configured field's value by field name, empty ones included.
	fields map[string]string
	// key identifies the item across scans: explicit item_key or generated from tracked fields.
	key string
	// value is the record shown in messages (displayed fields joined, fallback to key).
	value string
	// imageURL is an absolute http(s) URL, empty when the item has no image. It
	// is never compared or saved: CDN hosts rotate, which would look like changes.
	imageURL string
}

// fieldReader returns the non-empty values at path inside one matched item.
type fieldReader func(path string) ([]string, error)

// extractItems returns the matched items in document order, skipping matches
// where every configured field is empty.
func (d *document) extractItems(t *Target) ([]trackedItem, error) {
	switch {
	case d.html != nil:
		return d.htmlItems(t)
	case d.xml != nil:
		return d.xmlItems(t)
	default:
		return d.jsonItems(t)
	}
}

// appendItem builds an item from t.Fields.all and appends it to items unless every
// extracted field is empty.
func (d *document) appendItem(items []trackedItem, t *Target, read fieldReader) ([]trackedItem, error) {
	fields, hasValue, err := readFields(t.Fields.all, read)
	if err != nil {
		return nil, err
	}
	if !hasValue {
		return items, nil
	}

	key, err := resolveItemKey(t, fields, read)
	if err != nil {
		return nil, fmt.Errorf("item %q: %w", joinDisplay(t.Fields.displayed, fields), err)
	}
	item := trackedItem{
		fields: fields,
		key:    key,
		value:  cmp.Or(joinDisplay(t.Fields.displayed, fields), key),
	}
	if t.ImagePath != "" {
		images, err := read(t.ImagePath)
		if err != nil {
			return nil, err
		}
		item.imageURL = d.firstImageURL(images)
	}
	return append(items, item), nil
}

// readFields reads each configured field once. A path with several values
// contributes all of them, space-separated.
func readFields(defs []Field, read fieldReader) (values map[string]string, hasAny bool, err error) {
	values = make(map[string]string, len(defs))
	for _, f := range defs {
		got, err := read(f.Path)
		if err != nil {
			return nil, false, err
		}
		joined := strings.Join(got, " ")
		values[f.Name] = joined
		hasAny = hasAny || joined != ""
	}
	return values, hasAny, nil
}

// resolveItemKey reads explicit item_key paths relative to the item. Without
// them, tracked values in config order define identity: changing one looks
// like removal plus addition. Including display_only would make caption-only
// changes trigger those same alerts.
func resolveItemKey(t *Target, fields map[string]string, read fieldReader) (string, error) {
	if len(t.ItemKey) > 0 {
		return readKey(t.ItemKey, read)
	}
	parts := make([]string, len(t.Fields.tracked))
	for i, f := range t.Fields.tracked {
		parts[i] = fields[f.Name]
	}
	return encodeKey(parts), nil
}

// readKey composes an explicit item_key. A missing part is an error, because a
// broken key path would otherwise look like every item being replaced.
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
	return encodeKey(parts), nil
}

// encodeKey keeps single IDs verbatim. Composite keys keep empty slots so
// ["A", "", "B"] differs from ["A", "B", ""]. Escaping | distinguishes
// ["A | B", "C"] from ["A", "B | C"]; doubling \ preserves literal escapes.
func encodeKey(parts []string) string {
	if len(parts) == 1 {
		return parts[0]
	}
	escaped := make([]string, len(parts))
	for i, part := range parts {
		escaped[i] = keyEscaper.Replace(part)
	}
	return strings.Join(escaped, fieldSeparator)
}

// joinDisplay joins the non-empty displayed fields in config order.
func joinDisplay(fields []Field, values map[string]string) string {
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		if v := values[f.Name]; v != "" {
			parts = append(parts, v)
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
