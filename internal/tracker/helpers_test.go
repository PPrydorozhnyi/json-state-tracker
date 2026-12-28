package tracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/xmlquery"
)

const titlePath = ".right_part .title a"

type eventCard struct {
	date, startTime, title string
	isOnSale               bool
}

// operaCard renders markup modeled on an opera.com.ua afisha event card.
func operaCard(c eventCard) string {
	bay := ""
	if c.isOnSale {
		bay = `<div class="bay"><a href="https://widget.example/1">Придбати квиток</a></div>`
	}
	return fmt.Sprintf(`<div class="item">
  <div class="left_part">
    <div class="date">%s</div>
    <div class="row row_date">Початок: <b>%s</b><br />Завершення: <b>23:00</b></div>
  </div>
  <div class="right_part">
    <div class="title"><a href="/afisha/%s">%s</a></div>
    %s
  </div>
</div>`, c.date, c.startTime, c.title, c.title, bay)
}

func operaPage(cards ...eventCard) string {
	var b strings.Builder
	b.WriteString("<html><body>")
	for _, c := range cards {
		b.WriteString(operaCard(c))
	}
	b.WriteString("</body></html>")
	return b.String()
}

var decemberCards = []eventCard{
	{date: "06/12", startTime: "15:00", title: "Концерт до Дня Святого Миколая", isOnSale: true},
	{date: "11/12", startTime: "18:00", title: "Чарівна флейта", isOnSale: true},
	{date: "19/12", startTime: "15:00", title: "Новорічно-Різдвяний концерт", isOnSale: true},
	{date: "20/12", startTime: "17:00", title: "Новорічно-Різдвяний концерт", isOnSale: true},
	{date: "27/12", startTime: "12:00", title: "Різдвяний концерт", isOnSale: false},
}

func parseHTML(t *testing.T, html string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	return doc
}

// pagedServer serves pageBody(page) as HTML for ?page=N and counts requests.
// pageBody returns isOK=false to answer with HTTP 500.
func pagedServer(t *testing.T, pageBody func(page int) (html string, isOK bool)) (srv *httptest.Server, requests *atomic.Int32) {
	t.Helper()
	requests = &atomic.Int32{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil {
			http.Error(w, "bad page", http.StatusBadRequest)
			return
		}
		html, isOK := pageBody(page)
		if !isOK {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	t.Cleanup(srv.Close)
	return srv, requests
}

// staticServer always answers with body and contentType.
func staticServer(t *testing.T, contentType string, body *atomic.Pointer[string]) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(*body.Load()))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func disableMessageDelay(t *testing.T) {
	t.Helper()
	saved := messageDelay
	messageDelay = 0
	t.Cleanup(func() { messageDelay = saved })
}

func disablePageDelay(t *testing.T) {
	t.Helper()
	saved := pageDelay
	pageDelay = 0
	t.Cleanup(func() { pageDelay = saved })
}

// dotField is the common single-value field reading the matched item itself.
var dotField = Field{Name: "value", Path: ".", Mode: FieldModeBoth}

func setTargetFields(t *Target, fields ...Field) {
	t.Fields = fieldSet{}
	for _, field := range fields {
		if field.Mode == "" {
			field.Mode = FieldModeBoth
		}
		t.Fields.add(field)
	}
}

func fieldsFromPaths(paths ...string) []Field {
	if len(paths) == 0 {
		return []Field{dotField}
	}
	fields := make([]Field, len(paths))
	for i, path := range paths {
		fields[i] = Field{Name: fmt.Sprintf("f%d", i), Path: path, Mode: FieldModeBoth}
	}
	return fields
}

func extractValues(doc *document, itemPath string, paths []string) ([]string, error) {
	target := &Target{ItemPath: itemPath}
	setTargetFields(target, fieldsFromPaths(paths...)...)
	items, err := doc.extractItems(target)
	if err != nil {
		return nil, err
	}
	return valuesOf(items), nil
}

func itemsOf(values ...string) map[string]trackedItem {
	items := make(map[string]trackedItem, len(values))
	for _, v := range values {
		items[v] = trackedItem{key: v, value: v, fields: map[string]string{"value": v}}
	}
	return items
}

func valuesOf(items []trackedItem) []string {
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.value)
	}
	return values
}

func extractHTML(doc *goquery.Document, itemPath string, paths []string) []string {
	values, _ := extractValues(&document{html: doc}, itemPath, paths) // only XPath can fail
	return values
}

func extractXML(doc *xmlquery.Node, itemPath string, paths []string) ([]string, error) {
	return extractValues(&document{xml: doc}, itemPath, paths)
}

func extractJSON(data []byte, itemPath string, paths []string) []string {
	values, _ := extractValues(&document{json: data}, itemPath, paths)
	return values
}

// newTestTarget returns a defaulted target whose state lives in a temp dir.
func newTestTarget(t *testing.T, format Format, endpoint, itemPath string, fields ...Field) *Target {
	t.Helper()
	if len(fields) == 0 {
		fields = []Field{dotField}
	}
	target := &Target{
		Name:     "test",
		Enabled:  true,
		Endpoint: endpoint,
		Format:   format,
		ItemPath: itemPath,
		Guard:    Guard{ConfirmRuns: defaultConfirmRuns},
	}
	setTargetFields(target, fields...)
	return target
}

// recordingNotifier collects message texts and photo URLs (empty for text
// messages) and fails while isFailing is set.
type recordingNotifier struct {
	messages  []string
	photos    []string
	isFailing bool
}

func (n *recordingNotifier) notify(_ context.Context, msg message) error {
	if n.isFailing {
		return errors.New("telegram down")
	}
	n.messages = append(n.messages, msg.text)
	n.photos = append(n.photos, msg.photoURL)
	return nil
}
