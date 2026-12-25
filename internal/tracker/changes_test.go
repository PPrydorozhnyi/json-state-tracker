package tracker

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

type car struct{ id, title, price, city string }

// keyedCarTarget serves cars as cards with an ID, a price and a photo on the
// given CDN host.
func keyedCarTarget(t *testing.T) (target *Target, setCars func(cdnHost string, cars ...car)) {
	t.Helper()
	body := &atomic.Pointer[string]{}
	setCars = func(cdnHost string, cars ...car) {
		var page strings.Builder
		for _, c := range cars {
			fmt.Fprintf(&page, `<div class="card" data-id="%s"><b>%s</b><i>%s</i><u>%s</u>`, c.id, c.title, c.price, c.city)
			if cdnHost != "" {
				fmt.Fprintf(&page, `<img src="https://%s/%s.jpg">`, cdnHost, c.id)
			}
			page.WriteString(`</div>`)
		}
		html := page.String()
		body.Store(&html)
	}
	setCars("cdn")
	srv := staticServer(t, "text/html", body)
	target = newTestTarget(t, srv.URL, ".card")
	target.TrackFields = []string{"b", "i"}
	target.ItemKey = []string{"@data-id"}
	target.ImagePath = "img@src"
	return target, setCars
}

// trackOnce runs target and returns the texts and photos sent by this run.
func trackOnce(t *testing.T, target *Target) (texts, photos []string) {
	t.Helper()
	n := &recordingNotifier{}
	if err := trackTarget(t.Context(), target, n.notify); err != nil {
		t.Fatal(err)
	}
	return n.messages, n.photos
}

func TestKeyedTargetReportsEdits(t *testing.T) {
	target, setCars := keyedCarTarget(t)
	a := car{id: "1", title: "MINI", price: "20 100 $"}
	b := car{id: "2", title: "Audi", price: "9 000 $"}
	setCars("cdn1", a, b)
	trackOnce(t, target)

	setCars("cdn2", a, b)
	if texts, _ := trackOnce(t, target); len(texts) != 0 {
		t.Errorf("changed CDN host sent %q", texts)
	}

	a.price = "20 050 $"
	setCars("cdn2", a, b)
	texts, photos := trackOnce(t, target)
	if want := []string{"[test] Changed:\n20 100 $ → 20 050 $\n\nMINI | 20 050 $"}; !slices.Equal(texts, want) || photos[0] != "https://cdn2/1.jpg" {
		t.Errorf("one edit: got %q %q, want %q", texts, photos, want)
	}
	if texts, _ = trackOnce(t, target); len(texts) != 0 {
		t.Errorf("edit reported twice: %q", texts)
	}

	// Two edits in one item, next to an added and a removed one.
	a.title, a.price = "MINI S", ""
	setCars("cdn2", a, car{id: "3", title: "BMW", price: "1 $"})
	texts, _ = trackOnce(t, target)
	want := []string{
		"[test] Added:\nBMW | 1 $",
		"[test] Changed:\nMINI → MINI S\n20 050 $ → —\n\nMINI S",
		"[test] State changed: " + target.Endpoint + "\n\nRemoved (1):\n  Audi | 9 000 $\n",
	}
	if !slices.Equal(texts, want) {
		t.Errorf("mixed changes:\ngot  %q\nwant %q", texts, want)
	}
}

func TestKeyedTargetWithoutImagesGroupsEdits(t *testing.T) {
	target, setCars := keyedCarTarget(t)
	setCars("", car{id: "1", title: "A", price: "1"}, car{id: "2", title: "B", price: "2"})
	trackOnce(t, target)
	setCars("", car{id: "1", title: "A", price: "10"}, car{id: "2", title: "B", price: "20"})
	texts, _ := trackOnce(t, target)
	if len(texts) != 1 || !strings.HasSuffix(texts[0], "\n\nChanged (2):\n  1 → 10\n  A | 10\n\n  2 → 20\n  B | 20\n") {
		t.Errorf("got %q", texts)
	}
}

func TestKeyedTargetConfigFieldChangeIsSilent(t *testing.T) {
	target, setCars := keyedCarTarget(t)
	c := car{id: "1", title: "A", price: "1", city: "Київ"}
	setCars("cdn", c)
	trackOnce(t, target)

	target.TrackFields = []string{"u", "b", "i"} // added and reordered
	if texts, _ := trackOnce(t, target); len(texts) != 0 {
		t.Errorf("new field sent %q", texts)
	}
	c.city = "Львів"
	setCars("cdn", c)
	if texts, _ := trackOnce(t, target); len(texts) != 1 || !strings.Contains(texts[0], "Київ → Львів") {
		t.Errorf("edit of the new field: got %q", texts)
	}
	target.TrackFields = []string{"b"} // dropped
	if texts, _ := trackOnce(t, target); len(texts) != 0 {
		t.Errorf("dropped field sent %q", texts)
	}
}

func TestKeyedStateFile(t *testing.T) {
	target, setCars := keyedCarTarget(t)
	setCars("cdn", car{id: "2", title: "B"}, car{id: "1", title: "A", price: "5 $"})
	trackOnce(t, target)
	data, err := os.ReadFile(target.statePath)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "1": {
    "b": "A",
    "i": "5 $"
  },
  "2": {
    "b": "B",
    "i": ""
  }
}`
	if string(data) != want {
		t.Errorf("state = %s\nwant %s", data, want)
	}

	// Either format under the other config fails and stays untouched.
	target.ItemKey = nil
	if err := trackTarget(t.Context(), target, (&recordingNotifier{}).notify); err == nil || !strings.Contains(err.Error(), "item_key") {
		t.Errorf("keyed state without item_key: err = %v", err)
	}
	target.ItemKey = []string{"@data-id"}
	if err := writeFileAtomic(target.statePath, []byte(`["A | 5 $"]`)); err != nil {
		t.Fatal(err)
	}
	if err := trackTarget(t.Context(), target, (&recordingNotifier{}).notify); err == nil || !strings.Contains(err.Error(), "without item_key") {
		t.Errorf("list state with item_key: err = %v", err)
	}
}

func TestKeyedTargetEmptiedFieldIsSuspicious(t *testing.T) {
	target, setCars := keyedCarTarget(t)
	setCars("cdn", car{id: "1", title: "A", price: "1"}, car{id: "2", title: "B", price: "2"})
	trackOnce(t, target)

	setCars("cdn", car{id: "1", title: "A"}, car{id: "2", title: "B"})
	texts, _ := trackOnce(t, target)
	if len(texts) != 1 || !strings.Contains(texts[0], `field "i" is empty in every item`) {
		t.Errorf("first run: got %q, want one warning", texts)
	}
	if texts, _ = trackOnce(t, target); len(texts) != 2 || !strings.Contains(texts[0], "1 → —") {
		t.Errorf("confirmed: got %q, want both edits", texts)
	}
}

func TestKeyedPartialScan(t *testing.T) {
	disablePageDelay(t)
	card := func(id, price string) string {
		return fmt.Sprintf(`<div class="card" data-id=%q><i>%s</i></div>`, id, price)
	}
	var page0 atomic.Value
	page0.Store(card("1", "10"))
	srv, _ := pagedServer(t, func(page int) (string, bool) {
		return page0.Load().(string), page == 0
	})
	target := newTestTarget(t, srv.URL, ".card")
	target.TrackFields, target.ItemKey = []string{"i"}, []string{"@data-id"}
	target.Pagination = &Pagination{Max: 3, Param: "page", ItemPath: ".card@data-id"}
	saved := map[string]trackedItem{"1": {fields: map[string]string{"i": "9"}}, "2": {fields: map[string]string{"i": "5"}}}
	if err := saveState(target, saved); err != nil {
		t.Fatal(err)
	}

	texts, _ := trackOnce(t, target)
	if len(texts) != 1 || !strings.Contains(texts[0], "9 → 10") || strings.Contains(texts[0], "Removed") {
		t.Errorf("got %q, want the edit without removals", texts)
	}
	if got := savedValues(t, target); !slices.Equal(got, []string{"1", "2"}) {
		t.Errorf("state keys = %q, want union", got)
	}

	page0.Store(`<div class="card" data-id="1"><i></i><b>x</b></div>`)
	target.TrackFields = []string{"i", "b"}
	if err := trackTarget(t.Context(), target, (&recordingNotifier{}).notify); err == nil || !strings.Contains(err.Error(), "empty in every item") {
		t.Errorf("emptied field in a partial scan: err = %v", err)
	}
}

func TestExtractItemKeys(t *testing.T) {
	html := document{html: parseHTML(t, `
<div class="card"><p class="seller"><s class="id">7</s></p><a data-vin="A">One</a></div>
<div class="card"><p class="seller"><s class="id">7</s></p><a data-vin="B">Two</a></div>`)}
	xml := document{xml: parseXML(t, `<l><car><title>One</title><seller id="7"><vin>A</vin></seller></car></l>`)}
	json := document{json: []byte(`{"data":{"cars":[
		{"title":"One","price":{"usd":100},"seller":{"id":7},"car":{"vin":"A"},"tags":[{"name":"x"},{"name":"y"}],"photos":[{"url":"/1.jpg"},{"url":"/2.jpg"}]},
		{"title":"Two","price":{"usd":null},"seller":{"id":7},"car":{"vin":"B"}}
	]}}`)}

	tests := []struct {
		name string
		doc  *document
		q    itemQuery
		want []trackedItem
	}{
		{
			name: "html", doc: &html,
			q: itemQuery{path: ".card", fields: []string{"a"}, key: []string{".seller .id", "a@data-vin"}},
			want: []trackedItem{
				{key: "7 | A", value: "One", fields: map[string]string{"a": "One"}},
				{key: "7 | B", value: "Two", fields: map[string]string{"a": "Two"}},
			},
		},
		{
			name: "xml", doc: &xml,
			q:    itemQuery{path: "//car", fields: []string{"title"}, key: []string{"seller/@id", "seller/vin"}},
			want: []trackedItem{{key: "7 | A", value: "One", fields: map[string]string{"title": "One"}}},
		},
		{
			name: "json", doc: &json,
			q: itemQuery{path: "data.cars", fields: []string{"title", "price.usd", "tags.#.name"}, key: []string{"seller.id", "car.vin"}, imagePath: "photos.0.url"},
			want: []trackedItem{
				{key: "7 | A", value: "One | 100 | x y", imageURL: "https://e.com/1.jpg", fields: map[string]string{"title": "One", "price.usd": "100", "tags.#.name": "x y"}},
				{key: "7 | B", value: "Two", fields: map[string]string{"title": "Two", "price.usd": "", "tags.#.name": ""}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.doc.base = mustURL(t, "https://e.com/")
			got, err := tt.doc.extractItems(&tt.q)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}

			q := tt.q
			q.key = append(slices.Clone(q.key), "missing")
			if _, err := tt.doc.extractItems(&q); err == nil || !strings.Contains(err.Error(), `item_key "missing" has no value`) {
				t.Errorf("missing key part: err = %v", err)
			}
		})
	}
}

func TestAddPageRejectsSharedKey(t *testing.T) {
	first, second := trackedItem{key: "7", value: "One"}, trackedItem{key: "7", value: "Two"}
	r := newScanResult()
	if err := r.addPage([]trackedItem{first, second}); err == nil || !strings.Contains(err.Error(), "shared by") {
		t.Errorf("different records: err = %v", err)
	}
	r = newScanResult()
	if err := r.addPage([]trackedItem{first, first}); err != nil {
		t.Errorf("repeated record: %v", err)
	}
	if err := r.addPage([]trackedItem{second}); err != nil {
		t.Errorf("edited between pages: %v", err)
	}
	if got := slices.Collect(maps.Values(r.items)); len(got) != 1 || got[0].value != "Two" {
		t.Errorf("items = %v, want the later record", got)
	}
}

func TestNormalizeSpaceReplacesInvalidUTF8(t *testing.T) {
	if got := normalizeSpace("a\xff  b"); got != "a\uFFFD b" {
		t.Errorf("got %q", got)
	}
}
