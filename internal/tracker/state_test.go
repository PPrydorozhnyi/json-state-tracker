package tracker

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLoadSetRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	set := toSet([]string{"Кармен", "Баядерка", "Дон Кіхот"})

	if err := saveSet(path, set); err != nil {
		t.Fatalf("saveSet: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "[\n  \"Баядерка\",\n  \"Дон Кіхот\",\n  \"Кармен\"\n]"
	if string(data) != want {
		t.Errorf("file content = %s, want sorted %s", data, want)
	}

	loaded, err := loadSet(path)
	if err != nil {
		t.Fatalf("loadSet: %v", err)
	}
	if added, removed := diffSets(set, loaded); len(added)+len(removed) != 0 {
		t.Errorf("round trip changed set: added %q, removed %q", added, removed)
	}
}

func TestLoadSetReadsEscapedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	// Older versions escaped &, < and > when saving.
	if err := os.WriteFile(path, []byte(`["https://e.com/?a=1\u0026b=2"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := loadSet(path)
	if err != nil {
		t.Fatal(err)
	}
	const link = "https://e.com/?a=1&b=2"
	if len(set) != 1 || !set[link] {
		t.Errorf("set = %v, want %q", set, link)
	}
}

func TestSaveSetAcceptsInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveSet(path, toSet([]string{"a\xffb"})); err != nil {
		t.Fatalf("saveSet: %v", err)
	}
	set, err := loadSet(path)
	if err != nil || !set["a\uFFFDb"] {
		t.Errorf("set = %v, err = %v", set, err)
	}
}

func TestSaveSetEmptyWritesArray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveSet(path, map[string]bool{}); err != nil {
		t.Fatalf("saveSet: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "[]" {
		t.Errorf("file content = %q, want %q", data, "[]")
	}
}

func TestSaveSetCreatesDirAndLeavesNoTempFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "opera.json")

	for _, values := range [][]string{{"a"}, {"a", "b"}} {
		if err := saveSet(path, toSet(values)); err != nil {
			t.Fatalf("saveSet: %v", err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "opera.json" {
		t.Errorf("dir entries = %v, want only opera.json", entries)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

func TestLoadSetErrors(t *testing.T) {
	dir := t.TempDir()

	_, err := loadSet(filepath.Join(dir, "missing.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: err = %v, want fs.ErrNotExist", err)
	}

	corrupt := filepath.Join(dir, "corrupt.json")
	if err = os.WriteFile(corrupt, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = loadSet(corrupt)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("corrupt file: err = %v, want parse error", err)
	}
}

func TestRemoveFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	if err := removeFile(path); err != nil {
		t.Errorf("missing file: %v", err)
	}
	if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeFile(path); err != nil {
		t.Errorf("existing file: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("file still exists: %v", err)
	}
}
