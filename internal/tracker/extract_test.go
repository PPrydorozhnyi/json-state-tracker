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
		name string
		path string
		want []string
	}{
		{
			name: "text keeps document order and duplicates",
			path: titlePath,
			want: []string{"Концерт до Дня Святого Миколая", "Чарівна флейта", "Новорічно-Різдвяний концерт", "Новорічно-Різдвяний концерт", "Різдвяний концерт"},
		},
		{
			name: "attribute",
			path: ".bay a@href",
			want: []string{"https://widget.example/1", "https://widget.example/1", "https://widget.example/1", "https://widget.example/1"},
		},
		{
			name: "name filter and on-sale filter",
			path: `.right_part:has(.bay a:containsOwn("Придбати квиток")) .title a:matches((?i)концерт)`,
			want: []string{"Концерт до Дня Святого Миколая", "Новорічно-Різдвяний концерт", "Новорічно-Різдвяний концерт"},
		},
		{
			name: "no match",
			path: ".missing",
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractHTML(doc, tt.path, nil); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractHTMLSkipsEmptyValues(t *testing.T) {
	doc := parseHTML(t, `<a class="t">  </a><a class="t" href="">x</a><a class="t" href="/y">y</a>`)

	if got, want := extractHTML(doc, "a.t", nil), []string{"x", "y"}; !slices.Equal(got, want) {
		t.Errorf("text: got %q, want %q", got, want)
	}
	if got, want := extractHTML(doc, "a.t@href", nil), []string{"/y"}; !slices.Equal(got, want) {
		t.Errorf("attr: got %q, want %q", got, want)
	}
}

func TestExtractHTMLNormalizesWhitespace(t *testing.T) {
	compact := parseHTML(t, `<a class="t">Новорічно-Різдвяний концерт</a>`)
	reindented := parseHTML(t, "<a class=\"t\">\n\t  Новорічно-Різдвяний\n\t  концерт\n</a>")

	if got, want := extractHTML(reindented, "a.t", nil), extractHTML(compact, "a.t", nil); !slices.Equal(got, want) {
		t.Errorf("reindented markup: got %q, want %q", got, want)
	}
}

func TestExtractHTMLWithFields(t *testing.T) {
	doc := parseHTML(t, operaPage(decemberCards...))
	fields := []string{".date", ".row_date b:first-of-type", ".title a"}

	got := extractHTML(doc, ".item:has(.bay a):has(.title a:matches((?i)концерт))", fields)

	want := []string{
		"06/12 | 15:00 | Концерт до Дня Святого Миколая",
		"19/12 | 15:00 | Новорічно-Різдвяний концерт",
		"20/12 | 17:00 | Новорічно-Різдвяний концерт",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if len(toSet(got)) != 3 {
		t.Error("repeated title on two dates must stay two distinct records")
	}
}

func TestComposeRecord(t *testing.T) {
	doc := parseHTML(t, `<div class="card">
  <span class="date">19/12</span>
  <span class="tag">gala</span><span class="tag">new year</span>
  <a class="title" href="/gala">Gala</a>
</div>`)
	card := doc.Find(".card")

	tests := []struct {
		name   string
		want   string
		fields []string
	}{
		{name: "joins fields", fields: []string{".date", ".title"}, want: "19/12 | Gala"},
		{name: "multi-element field space-joined", fields: []string{".tag"}, want: "gala new year"},
		{name: "attribute field", fields: []string{".title@href"}, want: "/gala"},
		{name: "missing field skipped", fields: []string{".date", ".missing", ".title"}, want: "19/12 | Gala"},
		{name: "all fields missing", fields: []string{".missing"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := composeRecord(card, tt.fields, nil); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractHTMLWithFieldsSkipsEmptyRecords(t *testing.T) {
	doc := parseHTML(t, `<div class="card"><span class="date">1</span></div><div class="card"></div>`)

	if got, want := extractHTML(doc, ".card", []string{".date"}), []string{"1"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestExtractJSON(t *testing.T) {
	data := []byte(`{"events":[
		{"id":1,"event_date":"2026-12-19","title":"New Year Gala"},
		{"id":2,"event_date":"2026-12-20","title":"New Year Gala"}
	]}`)

	tests := []struct {
		path string
		want []string
	}{
		{path: "events.#.title", want: []string{"New Year Gala", "New Year Gala"}},
		{path: "events.#.id", want: []string{"1", "2"}},
		{
			path: "events.#.{event_date,title}",
			want: []string{
				`{"event_date":"2026-12-19","title":"New Year Gala"}`,
				`{"event_date":"2026-12-20","title":"New Year Gala"}`,
			},
		},
		{path: "missing.#.x", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := extractJSON(data, tt.path); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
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

func TestExtractXML(t *testing.T) {
	rss := parseXML(t, rssFeed)
	atom := parseXML(t, atomFeed)

	tests := []struct {
		doc    *xmlquery.Node
		name   string
		path   string
		fields []string
		want   []string
	}{
		{name: "rss titles normalized", doc: rss, path: "//item/title", want: []string{"Кармен", "Новорічно-Різдвяний концерт"}},
		{name: "rss link element text", doc: rss, path: "//item/link", want: []string{"https://opera.example/karmen", "https://opera.example/gala"}},
		{name: "atom attribute", doc: atom, path: "//entry/link/@href", want: []string{"https://example.com/1", "https://example.com/2"}},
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
		{name: "no match", doc: rss, path: "//missing", want: []string{}},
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
}

func TestExtractXMLInvalidXPath(t *testing.T) {
	if _, err := extractXML(parseXML(t, rssFeed), "//item[", nil); err == nil {
		t.Error("expected error for invalid XPath")
	}
	if _, err := extractXML(parseXML(t, rssFeed), "//item", []string{"title["}); err == nil {
		t.Error("expected error for invalid field XPath")
	}
}
