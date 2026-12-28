package tracker

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("short", 10); got != "short" {
		t.Errorf("short: got %q", got)
	}
	got := truncateRunes("Концерт", 3)
	if got != "Кон" || !utf8.ValidString(got) {
		t.Errorf("cyrillic: got %q, want %q", got, "Кон")
	}
}

func TestCompareScan(t *testing.T) {
	target := &Target{}
	setTargetFields(target, dotField)
	oldItems, newItems := itemsOf("a", "b", "c"), itemsOf("b", "d", "c", "e")

	diff := compareScan(target.Fields, scanComparison{oldItems: oldItems, scan: scanResult{items: newItems}}, nil)
	if want := []string{"d", "e"}; !slices.Equal(valuesOf(diff.changes.added), want) {
		t.Errorf("added = %v, want %q", diff.changes.added, want)
	}
	if want := []string{"a"}; !slices.Equal(valuesOf(diff.changes.removed), want) {
		t.Errorf("removed = %v, want %q", diff.changes.removed, want)
	}
	if diff = compareScan(target.Fields, scanComparison{oldItems: oldItems, scan: scanResult{items: oldItems}}, nil); !diff.changes.isEmpty() {
		t.Errorf("no change: got %+v", diff.changes)
	}
}

func TestFormatChanges(t *testing.T) {
	target := &Target{Name: "opera", Endpoint: "https://example.com"}
	got := formatChanges(target, &changeSet{
		added:   []trackedItem{{value: "new"}},
		removed: []trackedItem{{value: "gone"}},
		changed: []changedItem{
			{value: "x | 2", edits: []fieldChange{{oldValue: "1", newValue: "2"}}},
			{value: "y | 4 | k", edits: []fieldChange{{oldValue: "3", newValue: "4"}, {newValue: "k"}}},
		},
	})
	want := `[opera] State changed: https://example.com

Added (1):
  new

Changed (2):
  1 → 2
  x | 2

  3 → 4
  — → k
  y | 4 | k

Removed (1):
  gone
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if onlyAdded := formatChanges(target, &changeSet{added: []trackedItem{{value: "x"}}}); strings.Contains(onlyAdded, "Removed") || strings.Contains(onlyAdded, "Changed") {
		t.Errorf("unexpected sections:\n%s", onlyAdded)
	}
}

func TestSplitMessage(t *testing.T) {
	if got := splitMessage("short\nmessage\n", 100); !slices.Equal(got, []string{"short\nmessage"}) {
		t.Errorf("short: got %q", got)
	}

	got := splitMessage("aaaa\nbbbb\ncccc\n", 10)
	if want := []string{"aaaa\nbbbb", "cccc"}; !slices.Equal(got, want) {
		t.Errorf("line boundaries: got %q, want %q", got, want)
	}

	long := strings.Repeat("Кон", 5) // 15 runes on one line
	got = splitMessage(long, 4)
	if strings.Join(got, "") != long {
		t.Errorf("long line lost content: %q", got)
	}
	for _, chunk := range got {
		if !utf8.ValidString(chunk) || utf8.RuneCountInString(chunk) > 4 {
			t.Errorf("bad chunk %q", chunk)
		}
	}
}

func TestSplitMessageKeepsAllChanges(t *testing.T) {
	added := make([]string, 0, 500)
	for i := range 500 {
		added = append(added, fmt.Sprintf("Новорічно-Різдвяний концерт %d", i))
	}
	msg := formatChanges(&Target{Name: "x", Endpoint: "e"}, &changeSet{added: sortedItems(itemsOf(added...))})

	chunks := splitMessage(msg, maxMessageRunes)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want several", len(chunks))
	}
	joined := strings.Join(chunks, "\n")
	for _, v := range added {
		if !strings.Contains(joined, v) {
			t.Fatalf("value %q lost in split", v)
		}
	}
	for _, chunk := range chunks {
		if utf8.RuneCountInString(chunk) > maxMessageRunes {
			t.Errorf("chunk has %d runes, want <= %d", utf8.RuneCountInString(chunk), maxMessageRunes)
		}
	}
}

// telegramServer records sendMessage form values.
func telegramServer(t *testing.T, status int) (srv *httptest.Server, texts, previews func() []string) {
	t.Helper()
	var mu sync.Mutex
	var gotTexts, gotPreviews []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		mu.Lock()
		gotTexts = append(gotTexts, r.PostForm.Get("text"))
		gotPreviews = append(gotPreviews, r.PostForm.Get("link_preview_options"))
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	t.Cleanup(srv.Close)
	lock := func(s *[]string) func() []string {
		return func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(*s) }
	}
	return srv, lock(&gotTexts), lock(&gotPreviews)
}

func TestTelegramSendSplitsAndDisablesPreview(t *testing.T) {
	disableMessageDelay(t)
	srv, texts, previews := telegramServer(t, http.StatusOK)
	tg := telegram{token: "123:abc", chatID: "1", apiBase: srv.URL}

	msg := strings.Repeat("line\n", 1700) // 8500 runes -> 3 chunks
	if err := tg.send(t.Context(), message{text: msg}); err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	got := texts()
	if len(got) != 3 || !strings.HasPrefix(got[0], "(1/3)\n") || !strings.HasPrefix(got[2], "(3/3)\n") {
		t.Errorf("chunks: got %d, first %q", len(got), truncateRunes(got[0], 10))
	}
	for _, preview := range previews() {
		if preview != `{"is_disabled":true}` {
			t.Errorf("link_preview_options = %q", preview)
		}
	}
}

func TestTelegramSendReportsHTTPError(t *testing.T) {
	srv, _, _ := telegramServer(t, http.StatusBadRequest)
	tg := telegram{token: "123:abc", chatID: "1", apiBase: srv.URL}

	err := tg.send(t.Context(), message{text: "hi"})
	if err == nil || !strings.Contains(err.Error(), "telegram HTTP 400") || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("err = %v", err)
	}
}

func TestTelegramErrorDoesNotLeakToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // connection refused, so httpClient returns a *url.Error
	const token = "123456:SECRET-TOKEN"
	tg := telegram{token: token, chatID: "1", apiBase: srv.URL}

	err := tg.send(t.Context(), message{text: "hi"})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), token) {
		t.Errorf("error leaks token: %v", err)
	}
}
