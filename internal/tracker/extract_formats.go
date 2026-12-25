package tracker

import (
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/xmlquery"
	"github.com/tidwall/gjson"
)

// jsonItems reads fields, key and image as gjson paths inside each match.
// Without fields, the match itself is the record, and the image path names a
// key that is cut from it. A separate array path wouldn't work for images:
// gjson skips items without the key, so images would shift to the wrong items.
func (d *document) jsonItems(q *itemQuery) ([]trackedItem, error) {
	arr := gjson.GetBytes(d.json, q.path).Array()
	items := make([]trackedItem, 0, len(arr))
	for _, v := range arr {
		if len(q.fields) == 0 {
			// Kept even when empty, unlike in the other formats.
			items = append(items, d.wholeJSONItem(&v, q.imagePath))
			continue
		}
		var err error
		items, err = d.appendItem(items, q, "", func(path string) ([]string, error) {
			return jsonValues(&v, path), nil
		})
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (d *document) wholeJSONItem(v *gjson.Result, imageKey string) trackedItem {
	if imageKey == "" || !v.IsObject() {
		return trackedItem{key: v.String(), value: v.String()}
	}
	rest, image := cutKey(v, imageKey)
	return trackedItem{key: rest, value: rest, imageURL: d.firstImageURL([]string{image})}
}

// jsonValues returns the non-empty values at path inside object. An array
// contributes each of its elements.
func jsonValues(object *gjson.Result, path string) []string {
	var values []string
	for _, v := range object.Get(path).Array() {
		if val := normalizeSpace(v.String()); val != "" {
			values = append(values, val)
		}
	}
	return values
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

// htmlItems finds all elements matching the CSS selector.
//
// Every path can optionally end with @attr to read an attribute value instead
// of text content. For example:
//
//	".title a"                     → text content of each matched element
//	"div[class*=showDate-]@class"  → class attribute of each matched element
func (d *document) htmlItems(q *itemQuery) ([]trackedItem, error) {
	selector, attr := parseHTMLPath(q.path)
	matches := d.html.Find(selector)
	items := make([]trackedItem, 0, matches.Length())
	for _, s := range matches.EachIter() {
		var err error
		items, err = d.appendItem(items, q, selectionValue(s, attr), func(path string) ([]string, error) {
			return d.htmlValues(s, path), nil
		})
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// htmlValues returns the non-empty values of path inside container. A path with
// an empty selector (e.g. "@data-date") reads the container element itself.
// Relative href values are made absolute, so links work in messages.
func (d *document) htmlValues(container *goquery.Selection, path string) []string {
	selector, attr := parseHTMLPath(path)
	matches := container
	if selector != "" {
		matches = container.Find(selector)
	}
	var values []string
	for _, s := range matches.EachIter() {
		val := selectionValue(s, attr)
		if val == "" {
			continue
		}
		if attr == "href" {
			val = resolveURL(d.base, val)
		}
		values = append(values, val)
	}
	return values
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
// or rewrapped markup doesn't show up as removed+added values. Invalid UTF-8 is
// replaced, because the state file can't hold it and would never match.
func normalizeSpace(s string) string {
	return strings.ToValidUTF8(strings.Join(strings.Fields(s), " "), "\uFFFD")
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

// xmlItems evaluates an XPath expression. Attribute nodes, e.g. "//link/@href",
// yield their value.
func (d *document) xmlItems(q *itemQuery) ([]trackedItem, error) {
	nodes, err := queryXML(d.xml, q.path)
	if err != nil {
		return nil, err
	}
	items := make([]trackedItem, 0, len(nodes))
	for _, node := range nodes {
		items, err = d.appendItem(items, q, normalizeSpace(node.InnerText()), func(path string) ([]string, error) {
			return xmlValues(node, path)
		})
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// xmlValues returns the non-empty values of path inside container.
func xmlValues(container *xmlquery.Node, path string) ([]string, error) {
	nodes, err := queryXML(container, path)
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
