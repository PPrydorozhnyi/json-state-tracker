package tracker

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// loadState reads the items saved by saveState. A missing file gives
// fs.ErrNotExist.
func loadState(t *Target) (map[string]trackedItem, error) {
	data, err := os.ReadFile(filepath.Clean(t.statePath))
	if err != nil {
		return nil, err
	}
	if len(t.ItemKey) == 0 {
		return parseRecords(data)
	}
	return parseKeyedItems(data, t.TrackFields)
}

func parseRecords(data []byte) (map[string]trackedItem, error) {
	var values []string
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("parse state file (an object means it was saved with item_key): %w", err)
	}
	items := make(map[string]trackedItem, len(values))
	for _, v := range values {
		items[v] = trackedItem{key: v, value: v}
	}
	return items, nil
}

func parseKeyedItems(data []byte, trackFields []string) (map[string]trackedItem, error) {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		return nil, errors.New("state file is a list saved without item_key, delete it to start from a new baseline or convert it")
	}
	var saved map[string]map[string]string
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("parse state file: %w", err)
	}
	items := make(map[string]trackedItem, len(saved))
	for key, fields := range saved {
		// The key is shown when no saved field is configured any more.
		items[key] = trackedItem{key: key, fields: fields, value: cmp.Or(joinRecord(trackFields, fields), key)}
	}
	return items, nil
}

// saveState writes a sorted list of records, or with item_key an object of
// fields by key. Fields are saved by path, so that editing track_fields doesn't
// turn every item into a changed one.
func saveState(t *Target, items map[string]trackedItem) error {
	var state any = slices.Sorted(maps.Keys(items))
	if len(t.ItemKey) > 0 {
		fieldsByKey := make(map[string]map[string]string, len(items))
		for key, item := range items {
			fieldsByKey[key] = item.fields
		}
		state = fieldsByKey
	}
	// Invalid UTF-8 is replaced rather than rejected: failing here, after the
	// notification, would resend it on every run.
	data, err := json.Marshal(state, jsontext.WithIndent("  "), jsontext.AllowInvalidUTF8(true), json.Deterministic(true))
	if err != nil {
		return err
	}
	return writeFileAtomic(t.statePath, data)
}

// writeFileAtomic writes through a temp file and rename: a crash mid-write
// must not leave a truncated state file that fails every later run. The temp
// file lives in the same directory because rename is atomic only within one
// filesystem.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op after a successful rename

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace state file: %w", err)
	}
	return nil
}

// removeFile deletes path, treating an already missing file as success.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
