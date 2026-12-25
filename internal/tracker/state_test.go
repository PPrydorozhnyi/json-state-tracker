package tracker

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSaveLoadStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	set := itemsOf("Кармен", "Баядерка", "Дон Кіхот")

	if err := saveState(&Target{statePath: path}, set); err != nil {
		t.Fatalf("saveState: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "[\n  \"Баядерка\",\n  \"Дон Кіхот\",\n  \"Кармен\"\n]"
	if string(data) != want {
		t.Errorf("file content = %s, want sorted %s", data, want)
	}

	loaded, err := loadState(&Target{statePath: path})
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if !reflect.DeepEqual(loaded, set) {
		t.Errorf("round trip changed set: got %v, want %v", loaded, set)
	}
}

func TestLoadStateReadsEscapedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	// Older versions escaped &, < and > when saving.
	if err := os.WriteFile(path, []byte(`["https://e.com/?a=1\u0026b=2"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := loadState(&Target{statePath: path})
	if err != nil {
		t.Fatal(err)
	}
	const link = "https://e.com/?a=1&b=2"
	if len(set) != 1 || set[link].value != link {
		t.Errorf("set = %v, want %q", set, link)
	}
}

func TestSaveStateAcceptsInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(&Target{statePath: path}, itemsOf("a\xffb")); err != nil {
		t.Fatalf("saveState: %v", err)
	}
	set, err := loadState(&Target{statePath: path})
	if err != nil || set["a\uFFFDb"].value == "" {
		t.Errorf("set = %v, err = %v", set, err)
	}
}

func TestSaveStateEmptyWritesArray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(&Target{statePath: path}, nil); err != nil {
		t.Fatalf("saveState: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "[]" {
		t.Errorf("file content = %q, want %q", data, "[]")
	}
}

func TestSaveStateCreatesDirAndLeavesNoTempFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "opera.json")

	for _, values := range [][]string{{"a"}, {"a", "b"}} {
		if err := saveState(&Target{statePath: path}, itemsOf(values...)); err != nil {
			t.Fatalf("saveState: %v", err)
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

func TestLoadStateErrors(t *testing.T) {
	dir := t.TempDir()

	_, err := loadState(&Target{statePath: filepath.Join(dir, "missing.json")})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: err = %v, want fs.ErrNotExist", err)
	}

	corrupt := filepath.Join(dir, "corrupt.json")
	if err = os.WriteFile(corrupt, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = loadState(&Target{statePath: corrupt})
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
