package tracker

import (
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func absThreshold(t *testing.T, val string) *Threshold {
	t.Helper()
	r, ok := new(big.Rat).SetString(val)
	if !ok {
		t.Fatalf("bad rat %q", val)
	}
	return &Threshold{kind: thresholdAbsolute, limit: r}
}

func pctThreshold(t *testing.T, val string) *Threshold {
	t.Helper()
	r, ok := new(big.Rat).SetString(val)
	if !ok {
		t.Fatalf("bad rat %q", val)
	}
	return &Threshold{kind: thresholdPercent, limit: r}
}

func TestParseNumericValue(t *testing.T) {
	good := []struct {
		in   string
		num  string
		unit string
	}{
		{in: "20 554 $", num: "20554", unit: "\x00$"},
		{in: "$1,234.50", num: "1234.50", unit: "$\x00"},
		{in: "1 000 000.25 UAH", num: "1000000.25", unit: "\x00UAH"},
		{in: "100 тис. км", num: "100", unit: "\x00тис. км"},
		{in: "-15.5 C", num: "-15.5", unit: "\x00C"},
		{in: "0 $", num: "0", unit: "\x00$"},
		{in: "20000", num: "20000", unit: "\x00"},
	}
	for _, tt := range good {
		gotNum, gotUnit, ok := parseNumericValue(tt.in)
		wantNum, _ := new(big.Rat).SetString(tt.num)
		if !ok || gotNum.Cmp(wantNum) != 0 || gotUnit != tt.unit {
			t.Errorf("parseNumericValue(%q) = (%v, %q, %v), want (%v, %q, true)", tt.in, gotNum, gotUnit, ok, wantNum, tt.unit)
		}
	}

	bad := []string{
		"",
		"Договірна",
		"20 100 $ (19 000 €)",
		"19,99 €",
		"1,2345",
		"1 234,567",
		"1.2.3",
		"10 20 $",
		".50 $",
		"100,000.5,0",
	}
	for _, in := range bad {
		if num, unit, ok := parseNumericValue(in); ok {
			t.Errorf("parseNumericValue(%q) = (%v, %q, true), want fallback false", in, num, unit)
		}
	}
}

func TestThresholdIsSignificant(t *testing.T) {
	abs30 := absThreshold(t, "30")
	pctHalf := pctThreshold(t, "0.5")

	tests := []struct {
		th     *Threshold
		name   string
		oldVal string
		newVal string
		want   bool
	}{
		{name: "abs at exact boundary suppressed", th: abs30, oldVal: "20 000 $", newVal: "19 970 $", want: false},
		{name: "abs increase at boundary suppressed", th: abs30, oldVal: "20 000 $", newVal: "20 030 $", want: false},
		{name: "abs past boundary alerts", th: abs30, oldVal: "20 000 $", newVal: "19 969 $", want: true},
		{name: "abs increase past boundary alerts", th: abs30, oldVal: "20 000 $", newVal: "20 031 $", want: true},
		{name: "abs decimal past boundary alerts", th: abs30, oldVal: "$1,000.00", newVal: "$969.99", want: true},
		{name: "pct at exact boundary suppressed", th: pctHalf, oldVal: "20 000 $", newVal: "19 900 $", want: false},
		{name: "pct past boundary alerts", th: pctHalf, oldVal: "20 000 $", newVal: "19 899 $", want: true},
		{name: "pct zero to nonzero always alerts", th: pctThreshold(t, "100"), oldVal: "0 $", newVal: "1 $", want: true},
		{name: "pct zero to zero silent", th: pctHalf, oldVal: "0 $", newVal: "0.0 $", want: false},
		{name: "unit change falls back to text diff", th: abs30, oldVal: "20 000 $", newVal: "20 000 €", want: true},
		{name: "euro comma falls back to text diff", th: abs30, oldVal: "19,99 €", newVal: "19,50 €", want: true},
		{name: "empty value falls back to text diff", th: abs30, oldVal: "20 000 $", newVal: "", want: true},
		{name: "nil threshold uses exact text", th: nil, oldVal: "20 000 $", newVal: "19 999 $", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.th.isSignificant(tt.oldVal, tt.newVal); got != tt.want {
				t.Errorf("isSignificant(%q, %q) = %v, want %v", tt.oldVal, tt.newVal, got, tt.want)
			}
		})
	}
}

func TestThresholdCumulativeMixedAndNoWrite(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	var paths []string
	body := &atomic.Pointer[string]{}
	setCar := func(price, mileage, link string) {
		html := fmt.Sprintf(`<a class="card" data-id="39758576" href=%q><b>MINI</b><i>%s</i><u>%s</u><img src="https://cdn/1.jpg"></a>`, link, price, mileage)
		body.Store(&html)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte(*body.Load()))
	}))
	t.Cleanup(srv.Close)

	target := newTestTarget(t, FormatHTML, srv.URL+"/search", ".card",
		Field{Name: "name", Path: "b"},
		Field{Name: "price", Path: "i", Threshold: absThreshold(t, "30")},
		Field{Name: "mileage", Path: "u"},
		Field{Name: "link", Path: "@href", Mode: FieldModeDisplayOnly},
	)
	target.ItemKey = []string{"@data-id"}
	target.ImagePath = "img@src"

	setCar("20 000 $", "70k", "/car/1")
	trackOnce(t, target, store)

	// Rewind mtime so any unexpected rewrite is detectable.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(store.statePath, past, past); err != nil {
		t.Fatal(err)
	}

	// $30 drop + display_only link change -> suppressed, no message, no state write.
	setCar("19 970 $", "70k", "/car/2")
	if texts, _ := trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("exact $30 drop sent %q", texts)
	}
	info, err := os.Stat(store.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Errorf("state file was rewritten on suppressed/display_only poll")
	}

	// Mixed edit: mileage 70k -> 71k + suppressed price $20,000 -> $19,980.
	// Reports only mileage, shows live $19,980 in caption, persists 71k and refreshes link, keeps $20,000.
	setCar("19 980 $", "71k", "/car/3")
	texts, _ := trackOnce(t, target, store)
	wantCaption := fmt.Sprintf("[test] Changed:\n70k → 71k\n\nMINI | 19 980 $ | 71k | %s/car/3", srv.URL)
	if len(texts) != 1 || texts[0] != wantCaption {
		t.Errorf("mixed edit:\ngot  %q\nwant %q", texts, wantCaption)
	}
	saved, err := store.loadState()
	if err != nil {
		t.Fatal(err)
	}
	gotFields := saved["39758576"].fields
	if gotFields["price"] != "20 000 $" || gotFields["mileage"] != "71k" || gotFields["link"] != srv.URL+"/car/3" {
		t.Errorf("saved after mixed edit = %+v", gotFields)
	}

	// Next identical poll -> silent.
	if texts, _ = trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("identical next poll sent %q", texts)
	}

	// Cumulative drop to $19,969 (diff $31 from $20,000) -> delivery failure keeps old state!
	setCar("19 969 $", "71k", "/car/3")
	failing := &recordingNotifier{isFailing: true}
	if err := trackTarget(t.Context(), target, store, failing.notify); err == nil {
		t.Fatal("expected delivery error")
	}
	saved, _ = store.loadState()
	if saved["39758576"].fields["price"] != "20 000 $" {
		t.Errorf("failed delivery advanced price: %+v", saved["39758576"].fields)
	}

	// Retry succeeds: reports $20,000 -> $19,969 and advances baseline to $19,969.
	tg, calls := scriptedTelegram(t)
	if err := trackTarget(t.Context(), target, store, tg.send); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || !strings.Contains((*calls)[0].form.Get("caption"), "20 000 $ → 19 969 $") {
		t.Errorf("telegram calls = %+v", *calls)
	}
	saved, _ = store.loadState()
	if saved["39758576"].fields["price"] != "19 969 $" {
		t.Errorf("saved after accepted edit = %+v", saved["39758576"].fields)
	}

	// Confirm no detail-page requests occurred.
	for _, p := range paths {
		if p != "/search" {
			t.Errorf("unexpected request path %q", p)
		}
	}
}

func TestThresholdPercentAndPartialScan(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	disablePageDelay(t)
	var price atomic.Pointer[string]
	p := "19 900 $"
	price.Store(&p)
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		return fmt.Sprintf(`<div class="card" data-id="1"><b>MINI</b><i>%s</i></div>`, *price.Load()), page == 0
	})
	target := newTestTarget(t, FormatHTML, srv.URL, ".card",
		Field{Name: "name", Path: "b"},
		Field{Name: "price", Path: "i", Threshold: pctThreshold(t, "0.5")},
	)
	target.ItemKey = []string{"@data-id"}
	target.Pagination = &Pagination{Start: 0, MaxPages: 2, Param: "page", PageItemsPath: ".card@data-id"}
	initial := map[string]trackedItem{
		"1": {key: "1", fields: map[string]string{"name": "MINI", "price": "20 000 $"}},
		"2": {key: "2", fields: map[string]string{"name": "Audi", "price": "9 000 $"}},
	}
	if err := store.saveState(initial); err != nil {
		t.Fatal(err)
	}

	// 0.5% of 20000 = 100 -> 19900 suppressed on partial scan; unseen item 2 kept; price stays 20000.
	texts, _ := trackOnce(t, target, store)
	if len(texts) != 1 || strings.Contains(texts[0], "Changed") {
		t.Errorf("suppressed partial scan: %q", texts)
	}
	saved, _ := store.loadState()
	if saved["1"].fields["price"] != "20 000 $" || saved["2"].fields["price"] != "9 000 $" {
		t.Errorf("state after suppressed partial = %+v", saved)
	}

	// 19899 crosses 0.5% -> reported on partial scan, baseline advances, unseen item 2 still kept.
	p2 := "19 899 $"
	price.Store(&p2)
	texts, _ = trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], "20 000 $ → 19 899 $") {
		t.Errorf("qualifying partial scan: %q", texts)
	}
	saved, _ = store.loadState()
	if saved["1"].fields["price"] != "19 899 $" || saved["2"].fields["price"] != "9 000 $" {
		t.Errorf("state after qualifying partial = %+v", saved)
	}
}
