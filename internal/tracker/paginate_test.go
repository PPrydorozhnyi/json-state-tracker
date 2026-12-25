package tracker

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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

func paginatedTarget(t *testing.T, endpoint, trackPath string, maxPages int) *Target {
	t.Helper()
	target := newTestTarget(t, endpoint, trackPath)
	target.Pagination = &Pagination{Max: maxPages, ItemPath: titlePath}
	target.applyDefaults()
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
		trackPath    string
		failingPages []int
		want         []string
		maxPages     int
		wantRequests int32
		wantPartial  bool
		wantErr      bool
	}{
		{
			name:         "stops on empty page",
			pages:        map[int][]eventCard{0: {opera("A"), opera("B")}, 1: {opera("C")}},
			trackPath:    titlePath,
			maxPages:     20,
			want:         []string{"A", "B", "C"},
			wantRequests: 3,
		},
		{
			name:         "stops on page identical to previous",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("B")}, 2: {opera("B")}, 3: {opera("never")}},
			trackPath:    titlePath,
			maxPages:     20,
			want:         []string{"A", "B"},
			wantRequests: 3,
		},
		{
			name:         "repeat at page 1 is a 1-based alias, not the end",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("A")}, 2: {opera("B")}, 3: {opera("B")}, 4: {opera("never")}},
			trackPath:    titlePath,
			maxPages:     20,
			want:         []string{"A", "B"},
			wantRequests: 4,
		},
		{
			name:         "single repeated page stops at page 2",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("A")}, 2: {opera("A")}, 3: {opera("never")}},
			trackPath:    titlePath,
			maxPages:     20,
			want:         []string{"A"},
			wantRequests: 3,
		},
		{
			name:         "page without matches does not stop pagination",
			pages:        map[int][]eventCard{0: {opera("Кармен")}, 1: {opera("Gala концерт")}},
			trackPath:    titlePath + ":matches((?i)концерт)",
			maxPages:     20,
			want:         []string{"Gala концерт"},
			wantRequests: 3,
		},
		{
			name:         "stops at pagination.max",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("B")}, 2: {opera("C")}},
			trackPath:    titlePath,
			maxPages:     2,
			want:         []string{"A", "B"},
			wantRequests: 2,
		},
		{
			name:         "error on first page",
			failingPages: []int{0},
			trackPath:    titlePath,
			maxPages:     20,
			wantRequests: 1,
			wantErr:      true,
		},
		{
			name:         "error on later page is partial",
			pages:        map[int][]eventCard{0: {opera("A")}, 1: {opera("B")}, 3: {opera("never")}},
			failingPages: []int{2},
			trackPath:    titlePath,
			maxPages:     20,
			want:         []string{"A", "B"},
			wantRequests: 3,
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
			target := paginatedTarget(t, srv.URL+"/afisha?month=01-12-2026", tt.trackPath, tt.maxPages)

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
	target := paginatedTarget(t, srv.URL, ".item:has(.bay a):has(.title a:matches((?i)концерт))", 20)
	target.TrackFields = []string{".date", ".row_date b:first-of-type", ".title a"}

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
	target := paginatedTarget(t, srv.URL, titlePath, 5)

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

func TestScanTargetSinglePage(t *testing.T) {
	body := &atomic.Pointer[string]{}
	page := operaPage(decemberCards...)
	body.Store(&page)
	srv := staticServer(t, "text/html", body)

	got, err := scanTarget(t.Context(), newTestTarget(t, srv.URL, titlePath))
	if err != nil {
		t.Fatal(err)
	}
	if _, isFound := got.items["Новорічно-Різдвяний концерт"]; len(got.items) != 4 || !isFound {
		t.Errorf("got %v, want 4 unique titles", got.items)
	}
}

func TestScanTargetSendsConfiguredHeaders(t *testing.T) {
	var cookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":["a"]}`))
	}))
	t.Cleanup(srv.Close)

	target := newTestTarget(t, srv.URL, "items")
	target.Headers = map[string]string{"Cookie": "session=abc"}
	if _, err := scanTarget(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if cookie != "session=abc" {
		t.Errorf("Cookie = %q", cookie)
	}
}
