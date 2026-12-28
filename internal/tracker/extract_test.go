package tracker

import (
	"slices"
	"strings"
	"testing"

	"github.com/antchfx/xmlquery"
)

func TestParseHTMLPath(t *testing.T) {
	tests := []struct {
		path         string
		wantSelector string
		wantAttr     string
	}{
		{path: ".title a", wantSelector: ".title a", wantAttr: ""},
		{path: "div[class*=showDate-]@class", wantSelector: "div[class*=showDate-]", wantAttr: "class"},
		{path: `a[href*="@"]@href`, wantSelector: `a[href*="@"]`, wantAttr: "href"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			gotSelector, gotAttr := parseHTMLPath(tt.path)
			if gotSelector != tt.wantSelector || gotAttr != tt.wantAttr {
				t.Errorf("got (%q, %q), want (%q, %q)", gotSelector, gotAttr, tt.wantSelector, tt.wantAttr)
			}
		})
	}
}

func TestExtractHTML(t *testing.T) {
	doc := parseHTML(t, operaPage(decemberCards...))

	tests := []struct {
		name   string
		path   string
		fields []string
		want   []string
	}{
		{
			name:   "dot reads matched text",
			path:   titlePath,
			fields: []string{"."},
			want:   []string{"Концерт до Дня Святого Миколая", "Чарівна флейта", "Новорічно-Різдвяний концерт", "Новорічно-Різдвяний концерт", "Різдвяний концерт"},
		},
		{
			name:   "container attribute",
			path:   ".bay a",
			fields: []string{"@href"},
			want:   []string{"https://widget.example/1", "https://widget.example/1", "https://widget.example/1", "https://widget.example/1"},
		},
		{
			name:   "name filter and on-sale filter",
			path:   `.right_part:has(.bay a:containsOwn("Придбати квиток")) .title a:matches((?i)концерт)`,
			fields: []string{"."},
			want:   []string{"Концерт до Дня Святого Миколая", "Новорічно-Різдвяний концерт", "Новорічно-Різдвяний концерт"},
		},
		{name: "no match", path: ".missing", fields: []string{"."}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractHTML(doc, tt.path, tt.fields); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractHTMLSkipsEmptyAndNormalizesWhitespace(t *testing.T) {
	doc := parseHTML(t, `<a class="t">  </a><a class="t" href="">x</a><a class="t" href="/y">y</a>`)
	if got, want := extractHTML(doc, "a.t", []string{"."}), []string{"x", "y"}; !slices.Equal(got, want) {
		t.Errorf("text: got %q, want %q", got, want)
	}
	if got, want := extractHTML(doc, "a.t", []string{"@href"}), []string{"/y"}; !slices.Equal(got, want) {
		t.Errorf("attr: got %q, want %q", got, want)
	}

	compact := parseHTML(t, `<a class="t">Новорічно-Різдвяний концерт</a>`)
	reindented := parseHTML(t, "<a class=\"t\">\n\t  Новорічно-Різдвяний\n\t  концерт\n</a>")
	if got, want := extractHTML(reindented, "a.t", []string{"."}), extractHTML(compact, "a.t", []string{"."}); !slices.Equal(got, want) {
		t.Errorf("reindented markup: got %q, want %q", got, want)
	}
}

func TestExtractHTMLCompositeRecord(t *testing.T) {
	doc := parseHTML(t, operaPage(decemberCards...))
	got := extractHTML(doc, ".item:has(.bay a):has(.title a:matches((?i)концерт))", []string{".date", ".row_date b:first-of-type", ".title a"})
	want := []string{
		"06/12 | 15:00 | Концерт до Дня Святого Миколая",
		"19/12 | 15:00 | Новорічно-Різдвяний концерт",
		"20/12 | 17:00 | Новорічно-Різдвяний концерт",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	cardDoc := parseHTML(t, `<div class="card"><span class="date">19/12</span><span class="tag">gala</span><span class="tag">new year</span><a class="title" href="/gala">Gala</a></div><div class="card"></div>`)
	tests := []struct {
		name   string
		want   string
		fields []string
	}{
		{name: "joins fields", fields: []string{".date", ".title"}, want: "19/12 | Gala"},
		{name: "multi-element field space-joined", fields: []string{".tag"}, want: "gala new year"},
		{name: "attribute field", fields: []string{".title@href"}, want: "/gala"},
		{name: "missing field skipped", fields: []string{".date", ".missing", ".title"}, want: "19/12 | Gala"},
		{name: "all fields missing skipped", fields: []string{".missing"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := strings.Join(extractHTML(cardDoc, ".card", tt.fields), "\n"); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractJSONAndDot(t *testing.T) {
	data := []byte(`{"events":[
		{"id":1,"event_date":"2026-12-19","title":"New Year Gala"},
		{"id":2,"event_date":"2026-12-20","title":"New Year Gala"}
	],"tags":["a","b"]}`)

	if got, want := extractJSON(data, "tags", []string{"."}), []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("dot scalar: got %q, want %q", got, want)
	}
	if got, want := extractJSON(data, "events", []string{"event_date", "title"}), []string{"2026-12-19 | New Year Gala", "2026-12-20 | New Year Gala"}; !slices.Equal(got, want) {
		t.Errorf("object fields: got %q, want %q", got, want)
	}
	if got, want := extractJSON(data, "events.#.title", []string{"."}), []string{"New Year Gala", "New Year Gala"}; !slices.Equal(got, want) {
		t.Errorf("dot string array: got %q, want %q", got, want)
	}
	if got := extractJSON(data, "missing", []string{"."}); len(got) != 0 {
		t.Errorf("missing: got %q", got)
	}
}

const rssFeed = `<?xml version="1.0"?>
<rss version="2.0"><channel>
  <title>Afisha</title>
  <item>
    <title>Кармен</title>
    <link>https://opera.example/karmen</link>
    <pubDate>Fri, 19 Dec 2026 15:00:00 +0200</pubDate>
  </item>
  <item>
    <title>
      Новорічно-Різдвяний концерт
    </title>
    <link>https://opera.example/gala</link>
    <pubDate>Sat, 20 Dec 2026 17:00:00 +0200</pubDate>
  </item>
</channel></rss>`

const atomFeed = `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry><title>First</title><link href="https://example.com/1"/></entry>
  <entry><title>Second</title><link href="https://example.com/2"/></entry>
</feed>`

func parseXML(t *testing.T, data string) *xmlquery.Node {
	t.Helper()
	doc, err := xmlquery.Parse(strings.NewReader(data))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	return doc
}

func TestExtractXMLAndDot(t *testing.T) {
	rss := parseXML(t, rssFeed)
	atom := parseXML(t, atomFeed)

	tests := []struct {
		doc    *xmlquery.Node
		name   string
		path   string
		fields []string
		want   []string
	}{
		{name: "dot reads rss title", doc: rss, path: "//item/title", fields: []string{"."}, want: []string{"Кармен", "Новорічно-Різдвяний концерт"}},
		{name: "dot reads atom attribute", doc: atom, path: "//entry/link/@href", fields: []string{"."}, want: []string{"https://example.com/1", "https://example.com/2"}},
		{
			name:   "rss composite record",
			doc:    rss,
			path:   "//item",
			fields: []string{"pubDate", "title"},
			want: []string{
				"Fri, 19 Dec 2026 15:00:00 +0200 | Кармен",
				"Sat, 20 Dec 2026 17:00:00 +0200 | Новорічно-Різдвяний концерт",
			},
		},
		{name: "no match", doc: rss, path: "//missing", fields: []string{"."}, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := extractXML(tt.doc, tt.path, tt.fields)
			if err != nil {
				t.Fatalf("unexpected error %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if _, err := extractXML(rss, "//item[", []string{"."}); err == nil {
		t.Error("expected error for invalid XPath")
	}
	if _, err := extractXML(rss, "//item", []string{"title["}); err == nil {
		t.Error("expected error for invalid field XPath")
	}
}

func TestEncodeKeyPreservesSingleAndEscapesComposite(t *testing.T) {
	if got := encodeKey([]string{"32175744"}); got != "32175744" {
		t.Errorf("single ID = %q", got)
	}
	if got := encodeKey([]string{"a | b"}); got != "a | b" {
		t.Errorf("single value with pipe = %q", got)
	}
	a := encodeKey([]string{"a | b", "c"})
	b := encodeKey([]string{"a", "b | c"})
	if a == b {
		t.Errorf("boundary collision: both encoded to %q", a)
	}
	c := encodeKey([]string{"a", "", "b"})
	d := encodeKey([]string{"a", "b", ""})
	if c == d {
		t.Errorf("empty position collision: both encoded to %q", c)
	}
	e := encodeKey([]string{`x\`, "y"})
	f := encodeKey([]string{"x", `\y`})
	if e == f {
		t.Errorf("backslash collision: both encoded to %q", e)
	}
}

func TestNormalizeSpaceReplacesInvalidUTF8(t *testing.T) {
	if got := normalizeSpace("a\xff  b"); got != "a\uFFFD b" {
		t.Errorf("got %q", got)
	}
}
