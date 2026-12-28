package tracker

import (
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/xmlquery"
	"github.com/tidwall/gjson"
)

// extract returns the raw non-empty values matching a document-level path. It
// is used by pagination.page_items_path and stays independent of target fields.
func (d *document) extract(path string) ([]string, error) {
	switch {
	case d.html != nil:
		selector, attr := parseHTMLPath(path)
		matches := d.html.Find(selector)
		values := make([]string, 0, matches.Length())
		for _, s := range matches.EachIter() {
			if val := d.htmlValue(s, attr); val != "" {
				values = append(values, val)
			}
		}
		return values, nil
	case d.xml != nil:
		return xmlValues(d.xml, path)
	default:
		arr := gjson.GetBytes(d.json, path).Array()
		values := make([]string, 0, len(arr))
		for _, v := range arr {
			if val := normalizeSpace(v.String()); val != "" {
				values = append(values, val)
			}
		}
		return values, nil
	}
}

// jsonItems reads fields, key and image as gjson paths inside each item_path match.
func (d *document) jsonItems(t *Target) ([]trackedItem, error) {
	arr := gjson.GetBytes(d.json, t.ItemPath).Array()
	items := make([]trackedItem, 0, len(arr))
	for _, v := range arr {
		var err error
		items, err = d.appendItem(items, t, func(path string) ([]string, error) {
			return jsonValues(&v, path), nil
		})
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// jsonValues returns the non-empty values at path inside object. "." reads the
// matched JSON value itself; an array contributes each of its elements.
func jsonValues(object *gjson.Result, path string) []string {
	if path == "." {
		return nonEmpty(normalizeSpace(object.String()))
	}
	var values []string
	for _, v := range object.Get(path).Array() {
		if val := normalizeSpace(v.String()); val != "" {
			values = append(values, val)
		}
	}
	return values
}

// htmlItems finds all elements matching the CSS selector in t.ItemPath.
func (d *document) htmlItems(t *Target) ([]trackedItem, error) {
	selector, _ := parseHTMLPath(t.ItemPath)
	matches := d.html.Find(selector)
	items := make([]trackedItem, 0, matches.Length())
	for _, s := range matches.EachIter() {
		var err error
		items, err = d.appendItem(items, t, func(path string) ([]string, error) {
			return d.htmlValues(s, path), nil
		})
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// htmlValues returns the non-empty values of path inside container. "." reads
// the container's own text; a bare "@attr" reads an attribute of the container.
func (d *document) htmlValues(container *goquery.Selection, path string) []string {
	if path == "." {
		return nonEmpty(selectionValue(container, ""))
	}
	selector, attr := parseHTMLPath(path)
	matches := container
	if selector != "" {
		matches = container.Find(selector)
	}
	var values []string
	for _, s := range matches.EachIter() {
		if val := d.htmlValue(s, attr); val != "" {
			values = append(values, val)
		}
	}
	return values
}

// htmlValue reads text or attribute from s, resolving relative href values so
// links stay clickable in messages.
func (d *document) htmlValue(s *goquery.Selection, attr string) string {
	val := selectionValue(s, attr)
	if val != "" && attr == "href" {
		return resolveURL(d.base, val)
	}
	return val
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

// parseHTMLPath splits a path like "div.foo@class" into the CSS selector
// ("div.foo") and the attribute name ("class"). If there is no @attr suffix,
// attr is empty and the full path is the selector.
func parseHTMLPath(path string) (selector, attr string) {
	if selector, attr, found := strings.CutLast(path, "@"); found {
		return selector, attr
	}
	return path, ""
}

// xmlItems evaluates an XPath expression. Attribute nodes, e.g. "//link/@href",
// yield their value via "." inside fields.
func (d *document) xmlItems(t *Target) ([]trackedItem, error) {
	nodes, err := queryXML(d.xml, t.ItemPath)
	if err != nil {
		return nil, err
	}
	items := make([]trackedItem, 0, len(nodes))
	for _, node := range nodes {
		items, err = d.appendItem(items, t, func(path string) ([]string, error) {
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
	if path == "." {
		return nonEmpty(normalizeSpace(container.InnerText())), nil
	}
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

func nonEmpty(val string) []string {
	if val == "" {
		return nil
	}
	return []string{val}
}
