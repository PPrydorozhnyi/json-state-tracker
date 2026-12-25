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

// scanResult is the merged set of values from one target.
type scanResult struct {
	values map[string]bool
	// images maps a record, exactly as in values, to its photo URL. It is
	// never saved: CDN hosts rotate, which would look like changed records.
	images map[string]string
	// partialErr is set when a page after the first one failed, so values
	// are missing whatever the remaining pages hold.
	partialErr error
}

func newScanResult() scanResult {
	return scanResult{values: map[string]bool{}, images: map[string]string{}}
}

func (r *scanResult) add(items []trackedItem) {
	for _, item := range items {
		r.values[item.value] = true
		if item.imageURL != "" {
			r.images[item.value] = item.imageURL
		}
	}
}

func scanTarget(ctx context.Context, t *Target) (scanResult, error) {
	if t.Pagination != nil {
		return fetchAllPages(ctx, t)
	}
	doc, err := fetchDocument(ctx, t.Endpoint, t)
	if err != nil {
		return scanResult{}, err
	}
	items, err := doc.extractItems(t.TrackPath, t.TrackFields, t.ImagePath)
	if err != nil {
		return scanResult{}, err
	}
	result := newScanResult()
	result.add(items)
	return result, nil
}

// fetchAllPages walks pages 0..Max-1 sequentially and merges track_path
// matches from every page. The end of pagination is decided by item_path
// (unfiltered items), because track_path may filter out everything on a page
// that is not the last one.
func fetchAllPages(ctx context.Context, t *Target) (scanResult, error) {
	p := t.Pagination
	merged := newScanResult()
	var prevItems []string

	for page := range p.Max {
		if page > 0 {
			if err := sleepContext(ctx, pageDelay); err != nil {
				return scanResult{}, err
			}
		}
		pageURL, err := withPage(t.Endpoint, p.Param, page)
		if err != nil {
			return scanResult{}, err
		}

		doc, err := fetchDocument(ctx, pageURL, t)
		if err != nil {
			// Cancellation is not a page failure: report it, don't save a partial set.
			if page == 0 || ctx.Err() != nil {
				return scanResult{}, err
			}
			t.logf("page %d: fetch failed, stopping pagination: %v", page, err)
			merged.partialErr = fmt.Errorf("page %d: %w", page, err)
			return merged, nil
		}

		items, err := doc.extract(p.ItemPath, nil)
		if err != nil {
			return scanResult{}, err
		}
		if len(items) == 0 {
			t.logf("page %d: no items, end of pagination", page)
			break
		}
		if slices.Equal(items, prevItems) {
			// Sites numbered from 1 often serve page 1 for page=0 as well, so a
			// repeat at page 1 is skipped rather than taken as the end.
			if page == 1 {
				t.logf("page 1: same items as page 0, assuming pages start at 1")
				continue
			}
			// Sites often serve the last page again for out-of-range numbers.
			t.logf("page %d: same items as previous page, end of pagination", page)
			break
		}
		prevItems = items

		matches, err := doc.extractItems(t.TrackPath, t.TrackFields, t.ImagePath)
		if err != nil {
			return scanResult{}, err
		}
		t.logf("page %d: %d items, %d matches", page, len(items), len(matches))
		merged.add(matches)

		if page == p.Max-1 {
			t.logf("page %d: pagination.max=%d reached, stopping pagination", page, p.Max)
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
