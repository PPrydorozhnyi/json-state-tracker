package tracker

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/xmlquery"
	"github.com/tidwall/gjson"
)

const fieldSeparator = " | "

// trackedItem is one track_path match. imageURL is kept apart from value,
// because only value is compared and saved.
type trackedItem struct {
	value    string
	imageURL string // absolute http(s) URL, empty when the item has no image
}

// extract returns values for path. fields apply to HTML and XML only; JSON
// builds composite values with gjson multipaths instead.
func (d *document) extract(path string, fields []string) ([]string, error) {
	items, err := d.extractItems(path, fields, "")
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.value)
	}
	return values, nil
}

// extractItems is extract plus the image of each match, read from imagePath
// unless it is empty.
func (d *document) extractItems(path string, fields []string, imagePath string) ([]trackedItem, error) {
	switch {
	case d.html != nil:
		return d.htmlItems(path, fields, imagePath), nil
	case d.xml != nil:
		return d.xmlItems(path, fields, imagePath)
	default:
		return d.jsonItems(path, imagePath), nil
	}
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

func toSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}
	return set
}

// jsonItems treats imageKey as the name of a key inside each matched object.
// A separate array path wouldn't work: gjson skips items without the key, so
// images would shift to the wrong items.
func (d *document) jsonItems(path, imageKey string) []trackedItem {
	arr := gjson.GetBytes(d.json, path).Array()
	items := make([]trackedItem, 0, len(arr))
	for _, v := range arr {
		if imageKey == "" || !v.IsObject() {
			items = append(items, trackedItem{value: v.String()})
			continue
		}
		rest, image := cutKey(&v, imageKey)
		items = append(items, trackedItem{value: rest, imageURL: d.firstImageURL([]string{image})})
	}
	return items
}

// cutKey returns the object's JSON without key, and the value of that key.
func cutKey(object *gjson.Result, key string) (rest, cut string) {
	var members []string
	object.ForEach(func(k, v gjson.Result) bool {
		if k.String() == key {
			cut = v.String()
		} else {
			members = append(members, k.Raw+":"+v.Raw)
		}
		return true
	})
	return "{" + strings.Join(members, ",") + "}", cut
}

// htmlItems finds all elements matching the CSS selector and collects their
// values in document order.
//
// track_path can optionally end with @attr to extract an attribute value
// instead of text content. For example:
//
//	".title a"                     → text content of each matched element
//	"div[class*=showDate-]@class"  → class attribute of each matched element
//
// When fields are given, each matched element becomes one composite record
// built from those sub-selectors (see composeRecord).
//
// Empty values are silently skipped.
func (d *document) htmlItems(path string, fields []string, imagePath string) []trackedItem {
	selector, attr := parseHTMLPath(path)

	var items []trackedItem
	d.html.Find(selector).Each(func(_ int, s *goquery.Selection) {
		var val string
		if len(fields) > 0 {
			val = composeRecord(s, fields, d.base)
		} else {
			val = selectionValue(s, attr)
		}
		if val == "" {
			return
		}
		item := trackedItem{value: val}
		if imagePath != "" {
			item.imageURL = d.firstImageURL(fieldValues(s, imagePath))
		}
		items = append(items, item)
	})
	return items
}

// composeRecord evaluates each field selector relative to container and joins
// the non-empty results with fieldSeparator. A field matching several
// elements contributes all of their values, space-separated. A field with an
// empty selector (e.g. "@data-date") reads the container element itself.
// Relative href values are resolved against base, so links work in messages.
func composeRecord(container *goquery.Selection, fields []string, base *url.URL) string {
	parts := make([][]string, 0, len(fields))
	for _, field := range fields {
		values := fieldValues(container, field)
		if _, attr := parseHTMLPath(field); attr == "href" {
			for i, val := range values {
				values[i] = resolveURL(base, val)
			}
		}
		parts = append(parts, values)
	}
	return joinRecord(parts)
}

// fieldValues returns the non-empty values of field inside container.
func fieldValues(container *goquery.Selection, field string) []string {
	selector, attr := parseHTMLPath(field)
	matches := container
	if selector != "" {
		matches = container.Find(selector)
	}
	var values []string
	matches.Each(func(_ int, s *goquery.Selection) {
		if val := selectionValue(s, attr); val != "" {
			values = append(values, val)
		}
	})
	return values
}

// joinRecord joins each field's values with spaces and the non-empty fields
// with fieldSeparator.
func joinRecord(recordFields [][]string) string {
	parts := make([]string, 0, len(recordFields))
	for _, values := range recordFields {
		if len(values) > 0 {
			parts = append(parts, strings.Join(values, " "))
		}
	}
	return strings.Join(parts, fieldSeparator)
}

// selectionValue returns the normalized attribute value, or text when attr is empty.
func selectionValue(s *goquery.Selection, attr string) string {
	if attr == "" {
		return normalizeSpace(s.Text())
	}
	val, _ := s.Attr(attr)
	return normalizeSpace(val)
}

// normalizeSpace collapses whitespace runs into single spaces, so reindented
// or rewrapped markup doesn't show up as removed+added values.
func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// parseHTMLPath splits a track_path like "div.foo@class" into the CSS
// selector ("div.foo") and the attribute name ("class"). If there is no
// @attr suffix, attr is empty and the full path is the selector.
func parseHTMLPath(path string) (selector, attr string) {
	if selector, attr, found := strings.CutLast(path, "@"); found {
		return selector, attr
	}
	return path, ""
}

// xmlItems evaluates an XPath expression and collects the text of each
// matched node (attribute nodes, e.g. "//link/@href", yield their value).
// With fields, each match becomes a composite record of relative XPaths.
func (d *document) xmlItems(path string, fields []string, imagePath string) ([]trackedItem, error) {
	nodes, err := queryXML(d.xml, path)
	if err != nil {
		return nil, err
	}
	items := make([]trackedItem, 0, len(nodes))
	for _, node := range nodes {
		item := trackedItem{value: normalizeSpace(node.InnerText())}
		if len(fields) > 0 {
			if item.value, err = composeXMLRecord(node, fields); err != nil {
				return nil, err
			}
		}
		if item.value == "" {
			continue
		}
		if imagePath != "" {
			images, err := xmlFieldValues(node, imagePath)
			if err != nil {
				return nil, err
			}
			item.imageURL = d.firstImageURL(images)
		}
		items = append(items, item)
	}
	return items, nil
}

func composeXMLRecord(container *xmlquery.Node, fields []string) (string, error) {
	parts := make([][]string, 0, len(fields))
	for _, field := range fields {
		values, err := xmlFieldValues(container, field)
		if err != nil {
			return "", err
		}
		parts = append(parts, values)
	}
	return joinRecord(parts), nil
}

// xmlFieldValues returns the non-empty values of field inside container.
func xmlFieldValues(container *xmlquery.Node, field string) ([]string, error) {
	nodes, err := queryXML(container, field)
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if val := normalizeSpace(node.InnerText()); val != "" {
			values = append(values, val)
		}
	}
	return values, nil
}

func queryXML(node *xmlquery.Node, path string) ([]*xmlquery.Node, error) {
	nodes, err := xmlquery.QueryAll(node, path)
	if err != nil {
		return nil, fmt.Errorf("xpath %q: %w", path, err)
	}
	return nodes, nil
}
