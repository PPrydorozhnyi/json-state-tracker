package tracker

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

type car struct{ id, title, price, mileage, link string }

// keyedCarTarget serves cars as cards with an ID, price, mileage, link and
// optional photo on cdnHost.
func keyedCarTarget(t *testing.T) (target *Target, setCars func(cdnHost string, cars ...car)) {
	t.Helper()
	body := &atomic.Pointer[string]{}
	setCars = func(cdnHost string, cars ...car) {
		var page strings.Builder
		for _, c := range cars {
			fmt.Fprintf(&page, `<a class="card" data-id=%q href=%q><b>%s</b><i>%s</i><u>%s</u>`, c.id, c.link, c.title, c.price, c.mileage)
			if cdnHost != "" {
				fmt.Fprintf(&page, `<img src="https://%s/%s.jpg">`, cdnHost, c.id)
			}
			page.WriteString(`</a>`)
		}
		html := page.String()
		body.Store(&html)
	}
	setCars("cdn")
	srv := staticServer(t, "text/html", body)
	target = newTestTarget(t, FormatHTML, srv.URL, ".card",
		Field{Name: "title", Path: "b"},
		Field{Name: "price", Path: "i"},
	)
	target.ItemKey = []string{"@data-id"}
	target.ImagePath = "img@src"
	return target, setCars
}

// trackOnce runs target and returns the texts and photos sent by this run.
func trackOnce(t *testing.T, target *Target, store fileStore) (texts, photos []string) {
	t.Helper()
	n := &recordingNotifier{}
	if err := trackTarget(t.Context(), target, store, n.notify); err != nil {
		t.Fatal(err)
	}
	return n.messages, n.photos
}

func TestKeyedTargetReportsEdits(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	a := car{id: "1", title: "MINI", price: "20 100 $"}
	b := car{id: "2", title: "Audi", price: "9 000 $"}
	setCars("cdn1", a, b)
	trackOnce(t, target, store)

	setCars("cdn2", a, b)
	if texts, _ := trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("changed CDN host sent %q", texts)
	}

	a.price = "20 050 $"
	setCars("cdn2", a, b)
	texts, photos := trackOnce(t, target, store)
	if want := []string{"[test] Changed:\n20 100 $ → 20 050 $\n\nMINI | 20 050 $"}; !slices.Equal(texts, want) || photos[0] != "https://cdn2/1.jpg" {
		t.Errorf("one edit: got %q %q, want %q", texts, photos, want)
	}
	if texts, _ = trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("edit reported twice: %q", texts)
	}

	// Two edits in one item, next to an added and a removed one.
	a.title, a.price = "MINI S", ""
	setCars("cdn2", a, car{id: "3", title: "BMW", price: "1 $"})
	texts, _ = trackOnce(t, target, store)
	want := []string{
		"[test] Added:\nBMW | 1 $",
		"[test] Changed:\nMINI → MINI S\n20 050 $ → —\n\nMINI S",
		"[test] State changed: " + target.Endpoint + "\n\nRemoved (1):\n  Audi | 9 000 $\n",
	}
	if !slices.Equal(texts, want) {
		t.Errorf("mixed changes:\ngot  %q\nwant %q", texts, want)
	}
}

func TestFieldModesAndImplicitKey(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	target.ItemKey = nil // implicit key from tracked fields only
	target.ImagePath = ""
	setTargetFields(target,
		Field{Name: "title", Path: "b", Mode: FieldModeBoth},
		Field{Name: "mileage", Path: "u", Mode: FieldModeTrackOnly},
		Field{Name: "link", Path: "@href", Mode: FieldModeDisplayOnly},
	)

	setCars("", car{id: "1", title: "MINI", mileage: "70k", link: "https://e.com/a"})
	texts, _ := trackOnce(t, target, store)
	if !strings.Contains(texts[0], "MINI | https://e.com/a") || strings.Contains(texts[0], "70k") {
		t.Errorf("baseline caption should hide track_only and show display_only: %q", texts)
	}

	// display_only change without explicit item_key keeps same implicit key -> silent.
	setCars("", car{id: "1", title: "MINI", mileage: "70k", link: "https://e.com/b"})
	if texts, _ = trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("display_only change sent %q", texts)
	}

	// track_only change alters implicit key -> removed + added, caption still hides track_only.
	setCars("", car{id: "1", title: "MINI", mileage: "71k", link: "https://e.com/b"})
	texts, _ = trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], "Added (1):\n  MINI | https://e.com/b") || !strings.Contains(texts[0], "Removed (1):\n  MINI | https://e.com/a") {
		t.Errorf("track_only change with implicit key: %q", texts)
	}
}

func TestTrackOnlyEditWithExplicitKey(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	target.ImagePath = ""
	setTargetFields(target,
		Field{Name: "title", Path: "b", Mode: FieldModeBoth},
		Field{Name: "mileage", Path: "u", Mode: FieldModeTrackOnly},
	)
	setCars("", car{id: "1", title: "MINI", mileage: "70k"})
	trackOnce(t, target, store)

	setCars("", car{id: "1", title: "MINI", mileage: "71k"})
	texts, _ := trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], "70k → 71k\n  MINI\n") {
		t.Errorf("track_only edit: got %q", texts)
	}
}

func TestKeyedTargetConfigFieldChangeIsSilent(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	c := car{id: "1", title: "A", price: "1", mileage: "70k"}
	setCars("cdn", c)
	trackOnce(t, target, store)

	setTargetFields(target,
		Field{Name: "mileage", Path: "u"},
		Field{Name: "title", Path: "b"},
		Field{Name: "price", Path: "i"},
	)
	if texts, _ := trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("new field sent %q", texts)
	}
	c.mileage = "75k"
	setCars("cdn", c)
	if texts, _ := trackOnce(t, target, store); len(texts) != 1 || !strings.Contains(texts[0], "70k → 75k") {
		t.Errorf("edit of new field: got %q", texts)
	}
	setTargetFields(target, Field{Name: "title", Path: "b"})
	if texts, _ := trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("dropped fields sent %q", texts)
	}
}

func TestEmptiedFieldChecksAllFieldsAndReasonMismatch(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	target, setCars := keyedCarTarget(t)
	setTargetFields(target,
		Field{Name: "title", Path: "b"},
		Field{Name: "price", Path: "i"},
		Field{Name: "link", Path: "@href", Mode: FieldModeDisplayOnly},
	)
	setCars("cdn", car{id: "1", title: "A", price: "1", link: "https://e.com/1"}, car{id: "2", title: "B", price: "2", link: "https://e.com/2"})
	trackOnce(t, target, store)

	// Run 1: price empty everywhere -> warning, state kept.
	setCars("cdn", car{id: "1", title: "A", link: "https://e.com/1"}, car{id: "2", title: "B", link: "https://e.com/2"})
	texts, _ := trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], `field "price" is empty in every item`) {
		t.Errorf("run 1: got %q", texts)
	}
	// Run 2: price recovers, display_only link breaks -> different reason, must NOT confirm!
	setCars("cdn", car{id: "1", title: "A", price: "1"}, car{id: "2", title: "B", price: "2"})
	texts, _ = trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], `field "link" is empty in every item`) {
		t.Errorf("different broken field should warn anew: got %q", texts)
	}
	// Run 3: same display_only link still empty -> confirmed and persisted as "" so run 4 is quiet.
	if texts, _ = trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("confirmed display_only empty should not emit Changed: %q", texts)
	}
	if texts, _ = trackOnce(t, target, store); len(texts) != 0 {
		t.Errorf("run 4 after confirmed display_only empty should not warn again: %q", texts)
	}
}

func TestKeyedPartialScan(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	disablePageDelay(t)
	var page0 atomic.Pointer[string]
	p0 := `<div class="card" data-id="1"><i>10</i><b>x</b></div>`
	page0.Store(&p0)
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		return *page0.Load(), page == 0
	})
	target := newTestTarget(t, FormatHTML, srv.URL, ".card", Field{Name: "price", Path: "i"}, Field{Name: "tag", Path: "b"})
	target.ItemKey = []string{"@data-id"}
	target.Pagination = &Pagination{Start: 0, MaxPages: 3, Param: "page", PageItemsPath: ".card@data-id"}
	saved := map[string]trackedItem{
		"1": {key: "1", fields: map[string]string{"price": "9", "tag": "x"}},
		"2": {key: "2", fields: map[string]string{"price": "5", "tag": "y"}},
	}
	if err := store.saveState(saved); err != nil {
		t.Fatal(err)
	}

	texts, _ := trackOnce(t, target, store)
	if len(texts) != 1 || !strings.Contains(texts[0], "9 → 10") || strings.Contains(texts[0], "Removed") {
		t.Errorf("got %q, want the edit without removals", texts)
	}
	if got := savedValues(t, store); !slices.Equal(got, []string{"1", "2"}) {
		t.Errorf("state keys = %q, want union", got)
	}

	emptyPrice := `<div class="card" data-id="1"><i></i><b>x</b></div>`
	page0.Store(&emptyPrice)
	if err := trackTarget(t.Context(), target, store, (&recordingNotifier{}).notify); err == nil || !strings.Contains(err.Error(), "empty in every item") {
		t.Errorf("emptied field in partial scan: err = %v", err)
	}
}

func TestExtractItemKeysAcrossFormats(t *testing.T) {
	html := document{html: parseHTML(t, `
<div class="card"><p class="seller"><s class="id">7</s></p><a data-vin="A">One</a></div>
<div class="card"><p class="seller"><s class="id">7</s></p><a data-vin="B">Two</a></div>`)}
	xml := document{xml: parseXML(t, `<l><car><title>One</title><seller id="7"><vin>A</vin></seller></car></l>`)}
	jsonDoc := document{json: []byte(`{"data":{"cars":[
		{"title":"One","price":{"usd":100},"seller":{"id":7},"car":{"vin":"A"},"tags":[{"name":"x"},{"name":"y"}],"photos":[{"url":"/1.jpg"}]},
		{"title":"Two","price":{"usd":null},"seller":{"id":7},"car":{"vin":"B"}}
	]}}`)}

	tests := []struct {
		name   string
		doc    *document
		target Target
		want   []trackedItem
	}{
		{
			name:   "html",
			doc:    &html,
			target: Target{ItemPath: ".card", ItemKey: []string{".seller .id", "a@data-vin"}, Fields: fieldSet{all: []Field{{Name: "title", Path: "a"}}}},
			want: []trackedItem{
				{key: "7 | A", value: "One", fields: map[string]string{"title": "One"}},
				{key: "7 | B", value: "Two", fields: map[string]string{"title": "Two"}},
			},
		},
		{
			name:   "xml",
			doc:    &xml,
			target: Target{ItemPath: "//car", ItemKey: []string{"seller/@id", "seller/vin"}, Fields: fieldSet{all: []Field{{Name: "title", Path: "title"}}}},
			want:   []trackedItem{{key: "7 | A", value: "One", fields: map[string]string{"title": "One"}}},
		},
		{
			name: "json",
			doc:  &jsonDoc,
			target: Target{
				ItemPath:  "data.cars",
				ItemKey:   []string{"seller.id", "car.vin"},
				ImagePath: "photos.0.url",
				Fields:    fieldSet{all: []Field{{Name: "title", Path: "title"}, {Name: "usd", Path: "price.usd"}, {Name: "tags", Path: "tags.#.name"}}},
			},
			want: []trackedItem{
				{key: "7 | A", value: "One | 100 | x y", imageURL: "https://e.com/1.jpg", fields: map[string]string{"title": "One", "usd": "100", "tags": "x y"}},
				{key: "7 | B", value: "Two", fields: map[string]string{"title": "Two", "usd": "", "tags": ""}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.doc.base = mustURL(t, "https://e.com/")
			setTargetFields(&tt.target, tt.target.Fields.all...)
			got, err := tt.doc.extractItems(&tt.target)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
			tt.target.ItemKey = append(slices.Clone(tt.target.ItemKey), "missing")
			if _, err := tt.doc.extractItems(&tt.target); err == nil || !strings.Contains(err.Error(), `item_key "missing" has no value`) {
				t.Errorf("missing key part: err = %v", err)
			}
		})
	}
}
