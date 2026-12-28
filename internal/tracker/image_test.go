package tracker

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestExtractItemsImages(t *testing.T) {
	html := parseHTML(t, `
<a class="card" href="/car/1"><b>One</b><img data-src="https://cdn.example/1.jpg"><img data-src="https://cdn.example/1b.jpg"></a>
<a class="card" href="https://other.example/2"><b>Two</b></a>
<a class="card" href="/car/3"><b>Three</b><img data-src="data:image/gif;base64,AA"><img data-src="//cdn.example/3.jpg"></a>`)
	xml := parseXML(t, `<rss><item><title>One</title><enclosure url="/1.jpg"/></item><item><title>Two</title></item></rss>`)
	jsonData := []byte(`{"events":[
		{"id":1,"photos":[{"url":"https://cdn.example/1.jpg"}],"title":"One"},
		{"id":2,"title":"Two"},
		{"id":3,"title":"Three","photos":[]},
		{"id":4,"title":"Four","photos":[{"url":"/4.jpg"}]}
	]}`)

	tests := []struct {
		name      string
		doc       document
		itemPath  string
		imagePath string
		fields    []Field
		want      []trackedItem
	}{
		{
			name: "html", doc: document{html: html}, itemPath: ".card", imagePath: "img@data-src",
			fields: []Field{{Name: "title", Path: "b"}, {Name: "link", Path: "@href"}},
			want: []trackedItem{
				{value: "One | https://site.example/car/1", imageURL: "https://cdn.example/1.jpg", fields: map[string]string{"title": "One", "link": "https://site.example/car/1"}},
				{value: "Two | https://other.example/2", fields: map[string]string{"title": "Two", "link": "https://other.example/2"}},
				{value: "Three | https://site.example/car/3", imageURL: "https://cdn.example/3.jpg", fields: map[string]string{"title": "Three", "link": "https://site.example/car/3"}},
			},
		},
		{
			name: "xml", doc: document{xml: xml}, itemPath: "//item", imagePath: "enclosure/@url",
			fields: []Field{{Name: "title", Path: "title"}},
			want: []trackedItem{
				{value: "One", imageURL: "https://site.example/1.jpg", fields: map[string]string{"title": "One"}},
				{value: "Two", fields: map[string]string{"title": "Two"}},
			},
		},
		{
			name: "json nested image path", doc: document{json: jsonData}, itemPath: "events", imagePath: "photos.0.url",
			fields: []Field{{Name: "title", Path: "title"}},
			want: []trackedItem{
				{value: "One", imageURL: "https://cdn.example/1.jpg", fields: map[string]string{"title": "One"}},
				{value: "Two", fields: map[string]string{"title": "Two"}},
				{value: "Three", fields: map[string]string{"title": "Three"}},
				{value: "Four", imageURL: "https://site.example/4.jpg", fields: map[string]string{"title": "Four"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.doc.base = mustURL(t, "https://site.example/list?page=1")
			target := &Target{ItemPath: tt.itemPath, ImagePath: tt.imagePath}
			setTargetFields(target, tt.fields...)
			got, err := tt.doc.extractItems(target)
			if err != nil {
				t.Fatal(err)
			}
			for i := range tt.want {
				tt.want[i].key = tt.want[i].value
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}

	badXML := &Target{ItemPath: "//item", ImagePath: "enclosure["}
	setTargetFields(badXML, Field{Name: "title", Path: "title"})
	if _, err := (&document{xml: xml}).extractItems(badXML); err == nil {
		t.Error("invalid image XPath: expected error")
	}
}

func TestResolveURL(t *testing.T) {
	base := mustURL(t, "https://site.example/uk/list?page=1")
	for ref, want := range map[string]string{
		"/car/1":                     "https://site.example/car/1",
		"car/1":                      "https://site.example/uk/car/1",
		"//cdn.example/1":            "https://cdn.example/1",
		"https://a.example/x?q=[1]б": "https://a.example/x?q=[1]б",
		"mailto:a@b.example":         "mailto:a@b.example",
	} {
		if got := resolveURL(base, ref); got != want {
			t.Errorf("resolveURL(%q) = %q, want %q", ref, got, want)
		}
	}
}

// carTarget serves cars as cards whose photos live on the given CDN host.
func carTarget(t *testing.T) (target *Target, setCars func(cdnHost string, names ...string)) {
	t.Helper()
	body := &atomic.Pointer[string]{}
	setCars = func(cdnHost string, names ...string) {
		var page strings.Builder
		for _, name := range names {
			fmt.Fprintf(&page, `<a class="card" href="/%[1]s"><b>%[1]s</b><img data-src="https://%[2]s/%[1]s.jpg"></a>`, name, cdnHost)
		}
		html := page.String()
		body.Store(&html)
	}
	setCars("cdn")
	srv := staticServer(t, "text/html", body)
	target = newTestTarget(t, FormatHTML, srv.URL, ".card", Field{Name: "name", Path: "b"})
	target.ImagePath = "img@data-src"
	return target, setCars
}

func TestTrackTargetSendsPhotos(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := carTarget(t)
	notifier := &recordingNotifier{}
	track := func() {
		t.Helper()
		if err := trackTarget(t.Context(), target, store, notifier.notify); err != nil {
			t.Fatal(err)
		}
	}

	setCars("cdn1", "a", "b")
	track()
	if want := []string{"", "https://cdn1/a.jpg", "https://cdn1/b.jpg"}; !slices.Equal(notifier.photos, want) {
		t.Errorf("baseline photos = %q, want %q", notifier.photos, want)
	}
	if !strings.Contains(notifier.messages[0], "First run, baseline of 2 values") || notifier.messages[1] != "[test] Baseline:\na" {
		t.Errorf("baseline messages = %q", notifier.messages)
	}

	// The CDN host rotates between requests and must not look like a change.
	setCars("cdn2", "a", "b")
	track()
	if len(notifier.messages) != 3 {
		t.Errorf("changed CDN host sent messages: %q", notifier.messages[3:])
	}
	if got := savedValues(t, store); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("state = %q", got)
	}

	setCars("cdn2", "b", "c")
	track()
	if want := []string{"https://cdn2/c.jpg", ""}; !slices.Equal(notifier.photos[3:], want) {
		t.Errorf("change photos = %q, want %q", notifier.photos[3:], want)
	}
	last := notifier.messages[len(notifier.messages)-1]
	if notifier.messages[3] != "[test] Added:\nc" || !strings.Contains(last, "Removed (1):\n  a") || strings.Contains(last, "Added") {
		t.Errorf("change messages = %q", notifier.messages[3:])
	}
}

func TestTrackTargetBaselineListsItemsAndNeedsDelivery(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setItems := jsonTarget(t)
	setItems(`"a","b"`)
	notifier := &recordingNotifier{isFailing: true}
	if err := trackTarget(t.Context(), target, store, notifier.notify); err == nil {
		t.Error("expected error when the baseline can't be sent")
	}
	if _, err := os.Stat(store.statePath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("baseline saved without delivery: %v", err)
	}

	notifier.isFailing = false
	if err := trackTarget(t.Context(), target, store, notifier.notify); err != nil {
		t.Fatal(err)
	}
	if len(notifier.messages) != 1 || !strings.HasSuffix(notifier.messages[0], "\n\n  a\n  b\n") {
		t.Errorf("messages = %q", notifier.messages)
	}
}

func TestDisabledTargetIsSkippedAndValidated(t *testing.T) {
	raw := `[{"name":"off","endpoint":"http://127.0.0.1:0/","format":"html","item_path":"x","fields":[{"name":"t","path":"."}],"enabled":false,"headers":{"Cookie":"${GONE}"}}]`
	targets, err := parseTargets([]byte(raw), noSecrets)
	if err != nil {
		t.Fatalf("missing secret of a disabled target: %v", err)
	}
	dir := t.TempDir()
	notifier := &recordingNotifier{}
	if err := runTargets(t.Context(), targets, dir, notifier.notify, nil); err != nil {
		t.Errorf("disabled target was run: %v", err)
	}
	if _, err := os.Stat(newFileStore(dir, "off").statePath); len(notifier.messages) != 0 || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("messages = %q, state err = %v", notifier.messages, err)
	}
	if _, err := parseTargets([]byte(`[{"name":"off","endpoint":"http://e.com","format":"html","enabled":false}]`), noSecrets); err == nil {
		t.Error("disabled target must still be validated")
	}
}

type telegramCall struct {
	form   url.Values
	method string
}

// scriptedTelegram answers calls with responses in order, then with 200.
func scriptedTelegram(t *testing.T, responses ...func(http.ResponseWriter)) (tg *telegram, calls *[]telegramCall) {
	t.Helper()
	disableMessageDelay(t)
	calls = &[]telegramCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		n := len(*calls)
		*calls = append(*calls, telegramCall{method: strings.TrimPrefix(r.URL.Path, "/bot1:a/"), form: r.PostForm})
		if n < len(responses) {
			responses[n](w)
		}
	}))
	t.Cleanup(srv.Close)
	return &telegram{token: "1:a", chatID: "42", apiBase: srv.URL}, calls
}

func respond(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestTelegramSendPhotoAndRateLimit(t *testing.T) {
	photo := message{text: "caption", photoURL: "https://cdn/1.jpg"}
	badPhoto := respond(http.StatusBadRequest, `{"description":"failed to get HTTP URL content"}`)

	t.Run("form values", func(t *testing.T) {
		tg, calls := scriptedTelegram(t)
		if err := tg.send(t.Context(), photo); err != nil {
			t.Fatal(err)
		}
		got := (*calls)[0]
		if len(*calls) != 1 || got.method != "sendPhoto" || got.form.Get("photo") != photo.photoURL ||
			got.form.Get("caption") != "caption" || got.form.Get("chat_id") != "42" {
			t.Errorf("calls = %+v", *calls)
		}
	})
	t.Run("refused photo falls back to text with URL", func(t *testing.T) {
		tg, calls := scriptedTelegram(t, badPhoto)
		if err := tg.send(t.Context(), photo); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 2 || (*calls)[1].method != "sendMessage" || (*calls)[1].form.Get("text") != "caption\nhttps://cdn/1.jpg" {
			t.Errorf("calls = %+v", *calls)
		}
	})
	t.Run("too long caption is sent as text", func(t *testing.T) {
		tg, calls := scriptedTelegram(t)
		if err := tg.send(t.Context(), message{text: strings.Repeat("я", maxCaptionRunes+1), photoURL: photo.photoURL}); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 1 || (*calls)[0].method != "sendMessage" {
			t.Errorf("calls = %+v", *calls)
		}
	})
	t.Run("server error is not a refused photo", func(t *testing.T) {
		tg, calls := scriptedTelegram(t, respond(http.StatusBadGateway, ""))
		if err := tg.send(t.Context(), photo); err == nil || len(*calls) != 1 {
			t.Errorf("err = %v, calls = %d, want error after 1 call", err, len(*calls))
		}
	})
	t.Run("rate limit retries then rejects long ban", func(t *testing.T) {
		tg, calls := scriptedTelegram(t, respond(http.StatusTooManyRequests, `{"parameters":{"retry_after":1}}`))
		start := time.Now()
		if err := tg.send(t.Context(), message{text: "hi"}); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 2 || time.Since(start) < time.Second {
			t.Errorf("calls = %d after %v, want retry after 1s", len(*calls), time.Since(start))
		}
		tg, calls = scriptedTelegram(t, respond(http.StatusTooManyRequests, `{"parameters":{"retry_after":3600}}`))
		if err := tg.send(t.Context(), message{text: "hi"}); err == nil || len(*calls) != 1 {
			t.Errorf("err = %v, calls = %d, want immediate failure on a long ban", err, len(*calls))
		}
	})
}
