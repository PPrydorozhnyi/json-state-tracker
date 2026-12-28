package tracker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noSecrets(string) (string, bool) { return "", false }

func TestParseTargets(t *testing.T) {
	data := []byte(`[{
		"name": "opera",
		"endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
		"format": "html",
		"item_path": ".item",
		"item_key": ["@data-id"],
		"fields": [
			{"name": "date", "path": ".date"},
			{"name": "price", "path": ".price", "threshold": {"absolute": 30}},
			{"name": "link", "path": "@href", "mode": "display_only"}
		],
		"headers": {"Cookie": "session=${OPERA_COOKIE}", "Referer": "https://opera.com.ua/"},
		"pagination": {"start": 1, "max_pages": 3, "page_items_path": ".right_part .title a"},
		"guard": {"confirm_runs": 3, "max_removed_ratio": 0.8}
	}]`)
	lookup := func(name string) (string, bool) {
		if name == "OPERA_COOKIE" {
			return "abc", true
		}
		return "", false
	}

	targets, err := parseTargets(data, lookup)
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("got %d targets", len(targets))
	}
	got := targets[0]
	if !got.Enabled || got.Name != "opera" || got.Format != FormatHTML || got.ItemPath != ".item" {
		t.Errorf("basic fields = %+v", got)
	}
	if len(got.Fields.all) != 3 || len(got.Fields.tracked) != 2 || len(got.Fields.displayed) != 3 {
		t.Errorf("field subsets = %d / %d / %d", len(got.Fields.all), len(got.Fields.tracked), len(got.Fields.displayed))
	}
	if got.Fields.all[1].Threshold == nil || got.Fields.all[1].Threshold.kind != thresholdAbsolute {
		t.Errorf("threshold = %+v", got.Fields.all[1].Threshold)
	}
	if got.Headers["Cookie"] != "session=abc" || got.Pagination.Start != 1 || got.Pagination.MaxPages != 3 || got.Pagination.PageItemsPath != ".right_part .title a" {
		t.Errorf("headers/pagination = %+v %+v", got.Headers, got.Pagination)
	}
}

func TestParseTargetsErrors(t *testing.T) {
	base := `"name":"a","endpoint":"https://e.com","format":"html","item_path":"x","fields":[{"name":"t","path":"."}]`
	tests := []struct {
		name    string
		data    string
		wantErr string
	}{
		{name: "unknown field", data: `[{` + base + `,"trak_path":"y"}]`, wantErr: "trak_path"},
		{name: "obsolete track_path", data: `[{"name":"a","endpoint":"https://e.com","format":"html","track_path":"x","fields":[{"name":"t","path":"."}]}]`, wantErr: "track_path"},
		{name: "obsolete track_fields", data: `[{` + base + `,"track_fields":["x"]}]`, wantErr: "track_fields"},
		{name: "obsolete pagination.max", data: `[{` + base + `,"pagination":{"max":2}}]`, wantErr: "max"},
		{name: "obsolete pagination.page_marker", data: `[{` + base + `,"pagination":{"max_pages":2,"page_marker":"x"}}]`, wantErr: "page_marker"},
		{name: "obsolete pagination.item_path", data: `[{` + base + `,"pagination":{"max_pages":2,"item_path":"x"}}]`, wantErr: "item_path"},
		{name: "auto format rejected", data: `[{"name":"a","endpoint":"https://e.com","format":"auto","item_path":"x","fields":[{"name":"t","path":"."}]}]`, wantErr: "unknown format"},
		{name: "missing format rejected", data: `[{"name":"a","endpoint":"https://e.com","item_path":"x","fields":[{"name":"t","path":"."}]}]`, wantErr: "format is required"},
		{name: "bad format", data: `[{"name":"a","endpoint":"https://e.com","format":"yaml","item_path":"x","fields":[{"name":"t","path":"."}]}]`, wantErr: "unknown format"},
		{name: "not an array", data: `{"name":"a"}`, wantErr: "parse targets"},
		{name: "empty", data: `[]`, wantErr: "no targets"},
		{name: "duplicate name", data: `[{` + base + `},{` + base + `}]`, wantErr: "duplicate name"},
		{name: "undefined secret", data: `[{` + base + `,"headers":{"Cookie":"${NOPE}"}}]`, wantErr: "undefined secret NOPE"},
		{name: "missing fields", data: `[{"name":"a","endpoint":"https://e.com","format":"html","item_path":"x"}]`, wantErr: "fields is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseTargets([]byte(tt.data), noSecrets)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestCommittedTargetsAndStateFilesAreValid(t *testing.T) {
	root := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(root, defaultTargetsFile))
	if err != nil {
		t.Fatal(err)
	}
	targets, err := parseTargets(data, noSecrets)
	if err != nil {
		t.Fatalf("committed %s: %v", defaultTargetsFile, err)
	}
	wantCounts := map[string]int{
		"opera-december-concerts": 3,
		"dynamo-tickets":          0,
		"mini-kyiv":               17,
	}
	for i := range targets {
		target := &targets[i]
		items, err := newFileStore(filepath.Join(root, stateDir), target.Name).loadState()
		if err != nil {
			t.Errorf("%s state load failed: %v", target.Name, err)
			continue
		}
		if want, ok := wantCounts[target.Name]; ok && len(items) != want {
			t.Errorf("%s state count = %d, want %d", target.Name, len(items), want)
		}
	}
}

func TestLoadTargetsMissingFileFails(t *testing.T) {
	t.Setenv("TARGETS_FILE", filepath.Join(t.TempDir(), "missing.json"))
	if _, err := loadTargets(); err == nil {
		t.Error("expected error for missing targets file")
	}
}

func TestLoadTargetsResolvesSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "targets.json")
	data := `[{"name":"a","endpoint":"https://e.com","format":"json","item_path":"x","fields":[{"name":"t","path":"."}],"headers":{"Cookie":"${FROM_SECRETS}","X-Env":"${FROM_ENV}"}}]`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARGETS_FILE", path)
	t.Setenv("TARGET_SECRETS", `{"FROM_SECRETS":"s3cret"}`)
	t.Setenv("FROM_ENV", "env-value")
	t.Setenv("MASK_SECRETS", "false")

	targets, err := loadTargets()
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if got := targets[0].Headers; got["Cookie"] != "s3cret" || got["X-Env"] != "env-value" {
		t.Errorf("headers = %v", got)
	}
}

func TestMaskSecrets(t *testing.T) {
	var out strings.Builder
	maskSecrets(&out, map[string]string{"B": "two", "A": "one", "EMPTY": "", "MULTI": "line1\nline2"})
	want := "::add-mask::line1\n::add-mask::line2\n::add-mask::one\n::add-mask::two\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestShouldMaskSecrets(t *testing.T) {
	tests := []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: true},
		{raw: "true", want: true},
		{raw: "false", want: false},
		{raw: "0", want: false},
		{raw: "nope", wantErr: true},
	}
	for _, tt := range tests {
		got, err := shouldMaskSecrets(tt.raw)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("%q: got (%v, %v), want (%v, err %v)", tt.raw, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestParseSecrets(t *testing.T) {
	if got, err := parseSecrets(""); err != nil || got != nil {
		t.Errorf("empty: got (%v, %v)", got, err)
	}
	if _, err := parseSecrets(`not json`); err == nil {
		t.Error("invalid: expected error")
	}
	if _, err := parseSecrets(`{"A": 1}`); err == nil {
		t.Error("non-string value: expected error")
	}
}

func TestExpandPlaceholders(t *testing.T) {
	lookup := func(name string) (string, bool) {
		val, ok := map[string]string{"A": "1", "B": "2"}[name]
		return val, ok
	}
	if got, err := expandPlaceholders("x=${A}; y=${B}; $C {D}", lookup); err != nil || got != "x=1; y=2; $C {D}" {
		t.Errorf("got (%q, %v)", got, err)
	}
	if _, err := expandPlaceholders("${A}${X}${Y}", lookup); err == nil || !strings.Contains(err.Error(), "X, Y") {
		t.Errorf("missing: err = %v", err)
	}
}
