package tracker

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveLoadStateRoundTrip(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	saved := map[string]trackedItem{
		"2": {key: "2", fields: map[string]string{"title": "Audi", "price": "9 000 $"}},
		"1": {key: "1", fields: map[string]string{"title": "MINI", "price": "14 800 $"}},
	}

	if err := store.saveState(saved); err != nil {
		t.Fatalf("saveState: %v", err)
	}

	data, err := os.ReadFile(store.statePath)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "1": {
    "price": "14 800 $",
    "title": "MINI"
  },
  "2": {
    "price": "9 000 $",
    "title": "Audi"
  }
}`
	if string(data) != want {
		t.Errorf("file content =\n%s\nwant:\n%s", data, want)
	}

	loaded, err := store.loadState()
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if !reflect.DeepEqual(loaded, saved) {
		t.Errorf("round trip changed set:\ngot  %+v\nwant %+v", loaded, saved)
	}
}

func TestLoadStateReadsEscapedState(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	if err := os.MkdirAll(filepath.Dir(store.statePath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.statePath, []byte(`{"1":{"link":"https://e.com/?a=1\u0026b=2"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := store.loadState()
	if err != nil {
		t.Fatal(err)
	}
	const link = "https://e.com/?a=1&b=2"
	if len(set) != 1 || set["1"].fields["link"] != link {
		t.Errorf("set = %v, want %q", set, link)
	}
}

func TestSaveStateAcceptsInvalidUTF8(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	if err := store.saveState(itemsOf("a\xffb")); err != nil {
		t.Fatalf("saveState: %v", err)
	}
	set, err := store.loadState()
	if err != nil || set["a\uFFFDb"].key == "" {
		t.Errorf("set = %v, err = %v", set, err)
	}
}

func TestSaveStateEmptyWritesObject(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")
	if err := store.saveState(nil); err != nil {
		t.Fatalf("saveState: %v", err)
	}
	data, err := os.ReadFile(store.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{}" {
		t.Errorf("file content = %q, want %q", data, "{}")
	}
}

func TestSaveStateCreatesDirAndLeavesNoTempFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	store := newFileStore(dir, "opera")

	for _, values := range [][]string{{"a"}, {"a", "b"}} {
		if err := store.saveState(itemsOf(values...)); err != nil {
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
	info, err := os.Stat(store.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

func TestLoadStateErrors(t *testing.T) {
	store := newFileStore(t.TempDir(), "test")

	if _, err := store.loadState(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: err = %v, want fs.ErrNotExist", err)
	}

	if err := os.MkdirAll(filepath.Dir(store.statePath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.statePath, []byte(`["legacy"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.loadState(); err == nil || !strings.Contains(err.Error(), "legacy list") {
		t.Errorf("legacy list: err = %v", err)
	}

	if err := os.WriteFile(store.statePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.loadState(); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("corrupt file: err = %v, want parse error", err)
	}
}

func TestRemoveFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	if err := removeFile(path); err != nil {
		t.Errorf("missing file: %v", err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeFile(path); err != nil {
		t.Errorf("existing file: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("file still exists: %v", err)
	}
}
