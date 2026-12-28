package tracker

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestGuardCombinedIssues(t *testing.T) {
	g := Guard{MaxRemovedRatio: 0.5, ConfirmRuns: 2}
	c := scanComparison{
		oldItems: map[string]trackedItem{
			"a": {fields: map[string]string{"price": "10", "dropped": "x"}},
			"b": {fields: map[string]string{"link": "url", "price": "20"}},
			"c": {fields: map[string]string{"unused": ""}},
		},
		scan: scanResult{items: map[string]trackedItem{
			"a": {fields: map[string]string{"price": "", "link": "", "unused": "", "title": "A"}},
		}},
	}
	issue := g.inspect(c)
	want := guardIssue{Removed: 2, Total: 3, EmptiedFields: []string{"link", "price"}}
	if !issue.matches(want) {
		t.Fatalf("issue = %+v, want %+v", issue, want)
	}
	first := g.decide(c.scan, issue, pendingScan{})
	if first.isAccepted || !first.shouldWarn || first.pending.Runs != 1 {
		t.Fatalf("first decision = %+v", first)
	}
	if !g.decide(c.scan, issue, first.pending).isAccepted {
		t.Fatal("matching full scan did not confirm")
	}
	changed := issue
	changed.EmptiedFields = []string{"link"}
	if !g.decide(c.scan, changed, first.pending).shouldWarn {
		t.Fatal("changed field set confirmed prior issue")
	}
	if !g.decide(scanResult{items: itemsOf("b")}, issue, first.pending).shouldWarn {
		t.Fatal("changed keys confirmed prior issue")
	}
	g.ConfirmRuns = 1
	if d := g.decide(c.scan, issue, pendingScan{}); !d.isAccepted || d.shouldWarn {
		t.Fatalf("immediate acceptance = %+v", d)
	}
}

func TestFormatCombinedIssue(t *testing.T) {
	issue := guardIssue{Removed: 2, Total: 3, EmptiedFields: []string{"link", "price"}}
	const want = `2 of 3 values gone; fields "link", "price" are empty in every item`
	if got := formatIssue(issue); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPartialGuardEvidence(t *testing.T) {
	g := Guard{ConfirmRuns: 2, MaxRemovedRatio: 0.1}
	previous := pendingScan{Keys: []string{"a", "b"}, Issue: guardIssue{EmptiedFields: []string{"link", "price"}}, Runs: 1}
	c := scanComparison{
		oldItems: map[string]trackedItem{
			"a": {fields: map[string]string{"price": "10", "link": "url"}},
			"b": {fields: map[string]string{"price": "20"}},
		},
		scan: scanResult{items: map[string]trackedItem{
			"a": {fields: map[string]string{"price": "", "link": ""}},
		}, partialErr: errors.New("page unavailable")},
	}
	issue := g.inspect(c)
	if !issue.matches(previous.Issue) {
		t.Fatalf("partial inspection inferred removals: %+v", issue)
	}
	if d := g.decide(c.scan, issue, previous); d.isAccepted || d.shouldResetStreak || d.pending.Runs != 0 {
		t.Fatalf("inconclusive partial decision = %+v", d)
	}
	c.scan.items["a"].fields["price"] = "10"
	if d := g.decide(c.scan, g.inspect(c), previous); d.isAccepted || !d.shouldResetStreak || d.pending.Runs != 0 {
		t.Fatalf("recovered price but broken link: %+v", d)
	}
	c.scan.items = itemsOf("new")
	if d := g.decide(c.scan, g.inspect(c), previous); !d.isAccepted || !d.shouldResetStreak {
		t.Fatalf("unexpected new key must invalidate pending keys: %+v", d)
	}
}

func TestPendingCompatibility(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	for _, data := range []string{`{"reason":"old warning","values":[],"runs":1}`, `{"values":["a"],"runs":2}`} {
		if err := os.WriteFile(store.pendingPath, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := store.loadPending(); err != nil || got.Runs != 0 {
			t.Fatalf("legacy evidence: %+v, %v", got, err)
		}
	}
	for _, data := range []string{`{`, `{}`, `{"keys":[],"issue":{},"runs":2}`} {
		if err := os.WriteFile(store.pendingPath, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.loadPending(); err == nil {
			t.Fatalf("accepted malformed pending file %s", data)
		}
	}
}

func TestConfirmMultipleDisplayFields(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	setTargetFields(target, Field{Name: "title", Path: "b"},
		Field{Name: "link", Path: "@href", Mode: FieldModeDisplayOnly},
		Field{Name: "mileage", Path: "u", Mode: FieldModeDisplayOnly})
	setCars("", car{id: "1", title: "A", link: "url", mileage: "70"})
	trackOnce(t, target, store)
	setCars("", car{id: "1", title: "A"})
	texts, _ := trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], `fields "link", "mileage"`) {
		t.Fatalf("warning = %q", texts)
	}
	pending, err := store.loadPending()
	if err != nil || !slices.Equal(pending.Issue.EmptiedFields, []string{"link", "mileage"}) {
		t.Fatalf("pending = %+v, err = %v", pending, err)
	}
	for range 2 {
		if texts, _ := trackOnce(t, target, store); len(texts) != 0 {
			t.Fatalf("unexpected follow-up: %q", texts)
		}
	}
	items, err := store.loadState()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range pending.Issue.EmptiedFields {
		if val, ok := items["1"].fields[name]; !ok || val != "" {
			t.Fatalf("%s not cleared: %+v", name, items)
		}
	}
}

func TestPartialRecoveryBreaksStreakEvenWhenAnotherFieldFails(t *testing.T) {
	disablePageDelay(t)
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	setTargetFields(target, Field{Name: "title", Path: "b"}, Field{Name: "price", Path: "i"},
		Field{Name: "link", Path: "@href", Mode: FieldModeDisplayOnly})
	setCars("", car{id: "1", title: "A", price: "10", link: "url"})
	trackOnce(t, target, store)
	setCars("", car{id: "1", title: "A", link: "url"})
	// An undeliverable warning must still leave the first run on disk.
	failing := &recordingNotifier{isFailing: true}
	if err := trackTarget(t.Context(), target, store, failing.notify); err != nil {
		t.Fatal(err)
	}
	if p, err := store.loadPending(); err != nil || p.Runs != 1 {
		t.Fatalf("lost evidence: %+v, %v", p, err)
	}

	fullURL := target.Endpoint
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		return `<a class="card" data-id="1"><b>A</b><i>10</i></a>`, page == 0
	})
	target.Endpoint = srv.URL
	target.Pagination = &Pagination{Param: "page", MaxPages: 2, PageItemsPath: ".card@data-id"}
	if err := trackTarget(t.Context(), target, store, failing.notify); err == nil || !strings.Contains(err.Error(), `field "link"`) {
		t.Fatalf("partial scan error = %v", err)
	}
	if _, err := os.Stat(store.pendingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale pending evidence: %v", err)
	}
	target.Endpoint = fullURL
	target.Pagination = nil
	if texts, _ := trackOnce(t, target, store); len(texts) != 1 || !strings.Contains(texts[0], "Suspicious scan") {
		t.Fatalf("expected fresh warning, got %q", texts)
	}
	if err := trackTarget(t.Context(), target, store, failing.notify); err == nil {
		t.Fatal("expected failed delivery on confirmation")
	}
	items, err := store.loadState()
	if err != nil || items["1"].fields["price"] != "10" || items["1"].fields["link"] != fullURL+"/url" {
		t.Fatalf("accepted state changed: %+v, %v", items, err)
	}
	if texts, _ := trackOnce(t, target, store); len(texts) != 1 || !strings.Contains(texts[0], "10 → —") {
		t.Fatalf("expected retried change, got %q", texts)
	}
}
