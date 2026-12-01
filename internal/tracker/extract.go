package tracker

import (
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/xmlquery"
	"github.com/tidwall/gjson"
)

const fieldSeparator = " | "

// extract returns values for path. fields apply to HTML and XML only; JSON
// builds composite values with gjson multipaths instead.
func (d *document) extract(path string, fields []string) ([]string, error) {
	switch {
	case d.html != nil:
		return extractHTML(d.html, path, fields), nil
	case d.xml != nil:
		return extractXML(d.xml, path, fields)
	default:
		return extractJSON(d.json, path), nil
	}
}

func toSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}
	return set
}

func extractJSON(data []byte, path string) []string {
	result := gjson.GetBytes(data, path)
	arr := result.Array()
	values := make([]string, 0, len(arr))
	for _, v := range arr {
		values = append(values, v.String())
	}
	return values
}

// extractHTML finds all elements matching the CSS selector and collects their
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
func extractHTML(doc *goquery.Document, path string, fields []string) []string {
	selector, attr := parseHTMLPath(path)

	var values []string
	doc.Find(selector).Each(func(_ int, s *goquery.Selection) {
		var val string
		if len(fields) > 0 {
			val = composeRecord(s, fields)
		} else {
			val = selectionValue(s, attr)
		}
		if val != "" {
			values = append(values, val)
		}
	})
	return values
}

// composeRecord evaluates each field selector relative to container and joins
// the non-empty results with fieldSeparator. A field matching several
// elements contributes all of their values, space-separated. A field with an
// empty selector (e.g. "@data-date") reads the container element itself.
func composeRecord(container *goquery.Selection, fields []string) string {
	parts := make([][]string, 0, len(fields))
	for _, field := range fields {
		selector, attr := parseHTMLPath(field)
		matches := container
		if selector != "" {
			matches = container.Find(selector)
		}
		var fieldValues []string
		matches.Each(func(_ int, s *goquery.Selection) {
			if val := selectionValue(s, attr); val != "" {
				fieldValues = append(fieldValues, val)
			}
		})
		parts = append(parts, fieldValues)
	}
	return joinRecord(parts)
}

// joinRecord joins each field's values with spaces and the non-empty fields
// with fieldSeparator.
func joinRecord(fieldValues [][]string) string {
	parts := make([]string, 0, len(fieldValues))
	for _, values := range fieldValues {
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

// extractXML evaluates an XPath expression and collects the text of each
// matched node (attribute nodes, e.g. "//link/@href", yield their value).
// With fields, each match becomes a composite record of relative XPaths.
func extractXML(doc *xmlquery.Node, path string, fields []string) ([]string, error) {
	nodes, err := xmlquery.QueryAll(doc, path)
	if err != nil {
		return nil, fmt.Errorf("xpath %q: %w", path, err)
	}
	values := make([]string, 0, len(nodes))
	for _, node := range nodes {
		val := normalizeSpace(node.InnerText())
		if len(fields) > 0 {
			if val, err = composeXMLRecord(node, fields); err != nil {
				return nil, err
			}
		}
		if val != "" {
			values = append(values, val)
		}
	}
	return values, nil
}

func composeXMLRecord(container *xmlquery.Node, fields []string) (string, error) {
	parts := make([][]string, 0, len(fields))
	for _, field := range fields {
		nodes, err := xmlquery.QueryAll(container, field)
		if err != nil {
			return "", fmt.Errorf("xpath %q: %w", field, err)
		}
		fieldValues := make([]string, 0, len(nodes))
		for _, node := range nodes {
			if val := normalizeSpace(node.InnerText()); val != "" {
				fieldValues = append(fieldValues, val)
			}
		}
		parts = append(parts, fieldValues)
	}
	return joinRecord(parts), nil
}
