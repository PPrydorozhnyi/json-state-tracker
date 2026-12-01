package tracker

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func noSecrets(string) (string, bool) { return "", false }

func TestParseTargets(t *testing.T) {
	data := []byte(`[{
		"name": "opera",
		"endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
		"format": "html",
		"track_path": ".item",
		"track_fields": [".date", ".title a"],
		"headers": {"Cookie": "session=${OPERA_COOKIE}", "Referer": "https://opera.com.ua/"},
		"pagination": {"max": 3, "item_path": ".right_part .title a"},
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
	want := Target{
		Name:        "opera",
		Endpoint:    "https://opera.com.ua/afisha?month=01-12-2026",
		Format:      FormatHTML,
		TrackPath:   ".item",
		TrackFields: []string{".date", ".title a"},
		Headers:     map[string]string{"Cookie": "session=abc", "Referer": "https://opera.com.ua/"},
		Pagination:  &Pagination{Max: 3, Param: "page", ItemPath: ".right_part .title a"},
		Guard:       Guard{ConfirmRuns: 3, MaxRemovedRatio: 0.8},
		statePath:   filepath.Join("state", "opera.json"),
	}
	if len(targets) != 1 || !reflect.DeepEqual(targets[0], want) {
		t.Errorf("got %+v\nwant %+v", targets, want)
	}
}

func TestParseTargetsErrors(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		wantErr string
	}{
		{name: "unknown field", data: `[{"name":"a","endpoint":"https://e.com","track_path":"x","trak_path":"y"}]`, wantErr: "trak_path"},
		{name: "bad format", data: `[{"name":"a","endpoint":"https://e.com","track_path":"x","format":"yaml"}]`, wantErr: "unknown format"},
		{name: "not an array", data: `{"name":"a"}`, wantErr: "parse targets"},
		{name: "empty", data: `[]`, wantErr: "no targets"},
		{name: "undefined secret", data: `[{"name":"a","endpoint":"https://e.com","track_path":"x","headers":{"Cookie":"${NOPE}"}}]`, wantErr: "undefined secret NOPE"},
		{name: "validation", data: `[{"name":"a","endpoint":"https://e.com"}]`, wantErr: "track_path"},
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

func TestCommittedTargetsFileIsValid(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", defaultTargetsFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseTargets(data, noSecrets); err != nil {
		t.Errorf("committed %s: %v", defaultTargetsFile, err)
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
	data := `[{"name":"a","endpoint":"https://e.com","track_path":"x","headers":{"Cookie":"${FROM_SECRETS}","X-Env":"${FROM_ENV}"}}]`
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
