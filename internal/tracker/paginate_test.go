package tracker

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWithPage(t *testing.T) {
	tests := []struct {
		want     url.Values
		name     string
		endpoint string
		param    string
		page     int
	}{
		{
			name:     "adds missing param",
			endpoint: "https://opera.com.ua/afisha?month=01-12-2026",
			param:    "page",
			page:     0,
			want:     url.Values{"month": {"01-12-2026"}, "page": {"0"}},
		},
		{
			name:     "overwrites existing param",
			endpoint: "https://kontramarka.ua/uk/concert?page=7&date=&genre=",
			param:    "page",
			page:     2,
			want:     url.Values{"page": {"2"}, "date": {""}, "genre": {""}},
		},
		{
			name:     "custom param name",
			endpoint: "https://example.com/list",
			param:    "p",
			page:     5,
			want:     url.Values{"p": {"5"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := withPage(tt.endpoint, tt.param, tt.page)
			if err != nil {
				t.Fatalf("unexpected error %v", err)
			}
			u, err := url.Parse(got)
			if err != nil {
				t.Fatalf("result not a URL: %v", err)
			}
			if gotQuery := u.Query(); fmt.Sprint(gotQuery) != fmt.Sprint(tt.want) {
				t.Errorf("query = %v, want %v", gotQuery, tt.want)
			}
		})
	}
	if _, err := withPage("://bad", "page", 0); err == nil {
		t.Error("bad URL: expected error")
	}
}

func paginatedTarget(t *testing.T, endpoint, itemPath string, start, maxPages int) *Target {
	t.Helper()
	target := newTestTarget(t, FormatHTML, endpoint, itemPath)
	target.Pagination = &Pagination{Start: start, MaxPages: maxPages, Param: defaultPageParam, PageItemsPath: titlePath}
	return target
}

func TestFetchAllPages(t *testing.T) {
	disablePageDelay(t)

	opera := func(title string) eventCard {
		return eventCard{date: "01/12", startTime: "18:00", title: title, isOnSale: true}
	}

	tests := []struct {
		pages        map[int][]eventCard // missing page = empty page
		name         string
		itemPath     string
		failingPages []int
		want         []string
		start        int
		maxPages     int
		wantRequests int32
		wantPartial  bool
		wantErr      bool
	}{
		{
			name:         "stops on empty page",
			pages:        map[int][]eventCard{0: {opera("A"), opera("B")}, 1: {opera("C")}},
			itemPath:     titlePath,
			maxPages:     20,
			want:         []string{"A", "B", "C"},
			wantRequests: 3,
		},
		{
			name:         "stops on consecutive repeat immediately even at page 1",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("A")}, 2: {opera("never")}},
			itemPath:     titlePath,
			maxPages:     20,
			want:         []string{"A"},
			wantRequests: 2,
		},
		{
			name:         "start 1 fetches pages 1 and 2 only",
			pages:        map[int][]eventCard{0: {opera("skip")}, 1: {opera("A")}, 2: {opera("B")}, 3: {opera("never")}},
			itemPath:     titlePath,
			start:        1,
			maxPages:     2,
			want:         []string{"A", "B"},
			wantRequests: 2,
		},
		{
			name:         "page without matches does not stop pagination",
			pages:        map[int][]eventCard{0: {opera("Кармен")}, 1: {opera("Gala концерт")}},
			itemPath:     titlePath + ":matches((?i)концерт)",
			maxPages:     20,
			want:         []string{"Gala концерт"},
			wantRequests: 3,
		},
		{
			name:         "stops at pagination.max_pages",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("B")}, 2: {opera("C")}},
			itemPath:     titlePath,
			maxPages:     2,
			want:         []string{"A", "B"},
			wantRequests: 2,
		},
		{
			name:         "error on first page at start 0 fails target",
			failingPages: []int{0},
			itemPath:     titlePath,
			maxPages:     20,
			wantRequests: 1,
			wantErr:      true,
		},
		{
			name:         "error on first page at start 1 fails target (not partial)",
			failingPages: []int{1},
			itemPath:     titlePath,
			start:        1,
			maxPages:     5,
			wantRequests: 1,
			wantErr:      true,
		},
		{
			name:         "error on later page at start 1 is partial",
			pages:        map[int][]eventCard{1: {opera("A")}, 3: {opera("never")}},
			failingPages: []int{2},
			itemPath:     titlePath,
			start:        1,
			maxPages:     5,
			want:         []string{"A"},
			wantRequests: 2,
			wantPartial:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, requests := pagedServer(t, func(page int) (string, bool) {
				if slices.Contains(tt.failingPages, page) {
					return "", false
				}
				return operaPage(tt.pages[page]...), true
			})
			target := paginatedTarget(t, srv.URL+"/afisha?month=01-12-2026", tt.itemPath, tt.start, tt.maxPages)

			got, err := fetchAllPages(t.Context(), target)

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if isPartial := got.partialErr != nil; isPartial != tt.wantPartial {
				t.Errorf("partial = %v (%v), want %v", isPartial, got.partialErr, tt.wantPartial)
			}
			if gotValues := slices.Sorted(maps.Keys(got.items)); !slices.Equal(gotValues, tt.want) {
				t.Errorf("values = %q, want %q", gotValues, tt.want)
			}
			if n := requests.Load(); n != tt.wantRequests {
				t.Errorf("requests = %d, want %d", n, tt.wantRequests)
			}
		})
	}
}

func TestFetchAllPagesWithFields(t *testing.T) {
	disablePageDelay(t)

	gala := "Новорічно-Різдвяний концерт"
	pages := map[int][]eventCard{
		0: {{date: "06/12", startTime: "15:00", title: "Чарівна флейта", isOnSale: true}, {date: "12/12", startTime: "12:00", title: gala, isOnSale: true}},
		1: {{date: "19/12", startTime: "15:00", title: gala, isOnSale: true}, {date: "20/12", startTime: "17:00", title: gala, isOnSale: false}},
	}
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		return operaPage(pages[page]...), true
	})
	target := paginatedTarget(t, srv.URL, ".item:has(.bay a):has(.title a:matches((?i)концерт))", 0, 20)
	setTargetFields(target,
		Field{Name: "date", Path: ".date"},
		Field{Name: "time", Path: ".row_date b:first-of-type"},
		Field{Name: "title", Path: ".title a"},
	)

	got, err := fetchAllPages(t.Context(), target)
	if err != nil || got.partialErr != nil {
		t.Fatalf("err = %v, partial = %v", err, got.partialErr)
	}

	want := []string{
		"12/12 | 12:00 | " + gala,
		"19/12 | 15:00 | " + gala,
	}
	if gotValues := slices.Sorted(maps.Keys(got.items)); !slices.Equal(gotValues, want) {
		t.Errorf("values = %q, want %q", gotValues, want)
	}
}

func TestFetchAllPagesCancelledDuringDelayIsNotPartial(t *testing.T) {
	saved := pageDelay
	pageDelay = time.Hour
	t.Cleanup(func() { pageDelay = saved })

	srv, _ := pagedServer(t, func(int) (string, bool) {
		return operaPage(eventCard{title: "A"}), true
	})
	target := paginatedTarget(t, srv.URL, titlePath, 0, 5)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := fetchAllPages(ctx, target)
	if err == nil || got.partialErr != nil {
		t.Errorf("err = %v, partial = %v, want cancellation error", err, got.partialErr)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("waited %v, page delay ignored cancellation", elapsed)
	}
}

func TestScanTargetSinglePageAndHeaders(t *testing.T) {
	body := &atomic.Pointer[string]{}
	page := operaPage(decemberCards...)
	body.Store(&page)
	srv := staticServer(t, "text/html", body)

	got, err := scanTarget(t.Context(), newTestTarget(t, FormatHTML, srv.URL, titlePath))
	if err != nil {
		t.Fatal(err)
	}
	if _, isFound := got.items["Новорічно-Різдвяний концерт"]; len(got.items) != 4 || !isFound {
		t.Errorf("got %v, want 4 unique titles", got.items)
	}

	var cookie string
	hdrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte(`{"items":["a"]}`))
	}))
	t.Cleanup(hdrSrv.Close)

	target := newTestTarget(t, FormatJSON, hdrSrv.URL, "items")
	target.Headers = map[string]string{"Cookie": "session=abc"}
	if _, err := scanTarget(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if cookie != "session=abc" {
		t.Errorf("Cookie = %q", cookie)
	}
}

func TestAddPageChecksTrackedDataNotCaption(t *testing.T) {
	tracked := []Field{{Name: "title", Path: "b", Mode: FieldModeBoth}, {Name: "hidden", Path: "u", Mode: FieldModeTrackOnly}}
	first := trackedItem{key: "7", value: "Same", fields: map[string]string{"title": "Same", "hidden": "1", "link": "/a"}}
	diffTracked := trackedItem{key: "7", value: "Same", fields: map[string]string{"title": "Same", "hidden": "2", "link": "/a"}}
	diffDisplayOnly := trackedItem{key: "7", value: "Same", fields: map[string]string{"title": "Same", "hidden": "1", "link": "/b"}}

	r := newScanResult()
	if err := r.addPage([]trackedItem{first, diffTracked}, tracked); err == nil || !strings.Contains(err.Error(), "shared by") {
		t.Errorf("different tracked values with same caption: err = %v", err)
	}
	r = newScanResult()
	if err := r.addPage([]trackedItem{first, diffDisplayOnly}, tracked); err != nil {
		t.Errorf("same tracked values differing only in display_only: %v", err)
	}
	if err := r.addPage([]trackedItem{diffTracked}, tracked); err != nil {
		t.Errorf("edited between pages: %v", err)
	}
	if got := slices.Collect(maps.Values(r.items)); len(got) != 1 || got[0].fields["hidden"] != "2" {
		t.Errorf("items = %v, want later record", got)
	}
}
