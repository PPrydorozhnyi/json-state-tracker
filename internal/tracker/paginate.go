package tracker

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// pageDelay is a var only so tests can disable it.
var pageDelay = 500 * time.Millisecond

// scanResult is the merged set of items from one target.
type scanResult struct {
	items map[string]trackedItem // by trackedItem.key
	// partialErr is set when a page after the first one failed, so items
	// are missing whatever the remaining pages hold.
	partialErr error
}

func newScanResult() scanResult {
	return scanResult{items: map[string]trackedItem{}}
}

// addPage merges the items of one page. Two items on the same page sharing a
// key with different tracked values are an error, since one would silently hide
// the other. Between pages they are not: an item may move or change during scan.
func (r *scanResult) addPage(items []trackedItem, tracked []Field) error {
	page := make(map[string]trackedItem, len(items))
	for _, item := range items {
		if other, ok := page[item.key]; ok && !sameTrackedFields(other.fields, item.fields, tracked) {
			return fmt.Errorf("item_key %q is shared by %q and %q, add another part to item_key", item.key, other.value, item.value)
		}
		page[item.key] = item
		if item.imageURL == "" {
			item.imageURL = r.items[item.key].imageURL
		}
		r.items[item.key] = item
	}
	return nil
}

func sameTrackedFields(a, b map[string]string, tracked []Field) bool {
	for _, f := range tracked {
		if a[f.Name] != b[f.Name] {
			return false
		}
	}
	return true
}

// addDocument extracts and merges the items of one fetched page.
func (r *scanResult) addDocument(doc *document, t *Target) (matches int, err error) {
	items, err := doc.extractItems(t)
	if err != nil {
		return 0, err
	}
	return len(items), r.addPage(items, t.Fields.tracked)
}

func scanTarget(ctx context.Context, t *Target) (scanResult, error) {
	if t.Pagination != nil {
		return fetchAllPages(ctx, t)
	}
	doc, err := fetchDocument(ctx, t.Endpoint, t)
	if err != nil {
		return scanResult{}, err
	}
	result := newScanResult()
	if _, err := result.addDocument(doc, t); err != nil {
		return scanResult{}, err
	}
	return result, nil
}

// fetchAllPages walks MaxPages pages starting at Start sequentially and merges
// item_path matches from every page. End of pagination is decided by
// page_items_path (unfiltered items), because item_path may filter out everything
// on a page that is not the last one.
func fetchAllPages(ctx context.Context, t *Target) (scanResult, error) {
	p := t.Pagination
	merged := newScanResult()
	var prevMarkers []string

	for offset := range p.MaxPages {
		if offset > 0 {
			if err := sleepContext(ctx, pageDelay); err != nil {
				return scanResult{}, err
			}
		}
		page := p.Start + offset
		pageURL, err := withPage(t.Endpoint, p.Param, page)
		if err != nil {
			return scanResult{}, err
		}

		doc, err := fetchDocument(ctx, pageURL, t)
		if err != nil {
			// Cancellation or first-request failure must not produce a partial scan.
			if offset == 0 || ctx.Err() != nil {
				return scanResult{}, err
			}
			t.logf("page %d: fetch failed, stopping pagination: %v", page, err)
			merged.partialErr = fmt.Errorf("page %d: %w", page, err)
			return merged, nil
		}

		markers, err := doc.extract(p.PageItemsPath)
		if err != nil {
			return scanResult{}, err
		}
		if len(markers) == 0 {
			t.logf("page %d: no items, end of pagination", page)
			break
		}
		if slices.Equal(markers, prevMarkers) {
			// Sites often serve the last page again for out-of-range numbers.
			t.logf("page %d: same items as previous page, end of pagination", page)
			break
		}
		prevMarkers = markers

		matches, err := merged.addDocument(doc, t)
		if err != nil {
			return scanResult{}, err
		}
		t.logf("page %d: %d items, %d matches", page, len(markers), matches)

		if offset == p.MaxPages-1 {
			t.logf("page %d: pagination.max_pages=%d reached, stopping pagination", page, p.MaxPages)
		}
	}
	return merged, nil
}

// sleepContext waits d but returns early on cancellation, so Ctrl+C or
// SIGTERM doesn't wait out the page delay.
func sleepContext(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// withPage sets (or adds) the page query parameter on the endpoint URL.
func withPage(endpoint, pageParam string, page int) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("parse endpoint: %w", err)
	}
	q := u.Query()
	q.Set(pageParam, strconv.Itoa(page))
	u.RawQuery = q.Encode()
	return u.String(), nil
}
