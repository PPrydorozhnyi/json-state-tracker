package tracker

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type fileStore struct {
	statePath   string
	pendingPath string
}

func newFileStore(dir, name string) fileStore {
	return fileStore{statePath: filepath.Join(dir, name+".json"), pendingPath: filepath.Join(dir, name+".pending.json")}
}

// loadState reads the keyed item snapshots saved by saveState. A missing file
// returns fs.ErrNotExist.
func (s fileStore) loadState() (map[string]trackedItem, error) {
	data, err := os.ReadFile(filepath.Clean(s.statePath))
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		return nil, errors.New("state file uses legacy list format; convert it to keyed snapshots or delete it to start from a new baseline")
	}
	var saved map[string]map[string]string
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("parse state file: %w", err)
	}
	items := make(map[string]trackedItem, len(saved))
	for key, fields := range saved {
		items[key] = trackedItem{key: key, fields: fields}
	}
	return items, nil
}

// saveState writes a deterministic JSON object of accepted field values by item
// key. Empty state writes "{}".
func (s fileStore) saveState(items map[string]trackedItem) error {
	fieldsByKey := make(map[string]map[string]string, len(items))
	for key, item := range items {
		fieldsByKey[key] = item.fields
	}
	// Invalid UTF-8 is replaced rather than rejected: failing here, after the
	// notification, would resend it on every run.
	data, err := json.Marshal(fieldsByKey, jsontext.WithIndent("  "), jsontext.AllowInvalidUTF8(true), json.Deterministic(true))
	if err != nil {
		return err
	}
	return writeFileAtomic(s.statePath, data)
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
