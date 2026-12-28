package tracker

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
)

func validTargetConfig() targetConfig {
	return targetConfig{
		Name:     "opera",
		Endpoint: "https://opera.com.ua/afisha",
		Format:   FormatHTML,
		ItemPath: ".title a",
		Fields:   []fieldConfig{{Name: "title", Path: "."}},
	}
}

func jsonVal(s string) *jsontext.Value {
	v := jsontext.Value(s)
	return &v
}

func TestBuildTargetDefaults(t *testing.T) {
	cfg := validTargetConfig()
	cfg.Pagination = &paginationConfig{MaxPages: 3}
	target, err := buildTarget(&cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !target.Enabled {
		t.Error("expected Enabled=true by default")
	}
	if target.Pagination.Param != "page" || target.Pagination.PageItemsPath != ".title a" || target.Pagination.Start != 0 || target.Pagination.MaxPages != 3 {
		t.Errorf("pagination defaults = %+v", target.Pagination)
	}
	if target.Guard.ConfirmRuns != defaultConfirmRuns {
		t.Errorf("confirm_runs = %d, want %d", target.Guard.ConfirmRuns, defaultConfirmRuns)
	}
	if target.Fields.all[0].Mode != FieldModeBoth || len(target.Fields.tracked) != 1 || len(target.Fields.displayed) != 1 {
		t.Errorf("resolved fields = %+v %+v %+v", target.Fields.all, target.Fields.tracked, target.Fields.displayed)
	}

	custom := validTargetConfig()
	custom.Enabled = new(false)
	custom.Pagination = &paginationConfig{Start: 1, MaxPages: 2, Param: "p", PageItemsPath: ".y"}
	custom.Guard = Guard{ConfirmRuns: 5}
	got, err := buildTarget(&custom)
	if err != nil {
		t.Fatalf("custom: %v", err)
	}
	if got.Enabled || got.Pagination.Start != 1 || got.Pagination.Param != "p" || got.Pagination.PageItemsPath != ".y" || got.Guard.ConfirmRuns != 5 {
		t.Errorf("explicit values overwritten: %+v %+v", got.Pagination, got.Guard)
	}
}

func TestBuildTargetValidation(t *testing.T) {
	tests := []struct {
		modify  func(*targetConfig)
		name    string
		wantErr string
	}{
		{name: "valid", modify: func(*targetConfig) {}},
		{name: "empty name", modify: func(c *targetConfig) { c.Name = "" }, wantErr: "name"},
		{name: "name with path chars", modify: func(c *targetConfig) { c.Name = "../x" }, wantErr: "name"},
		{name: "uppercase name", modify: func(c *targetConfig) { c.Name = "Opera" }, wantErr: "name"},
		{name: "missing endpoint", modify: func(c *targetConfig) { c.Endpoint = "" }, wantErr: "endpoint is required"},
		{name: "relative endpoint", modify: func(c *targetConfig) { c.Endpoint = "/afisha" }, wantErr: "absolute http(s) URL"},
		{name: "ftp endpoint", modify: func(c *targetConfig) { c.Endpoint = "ftp://example.com" }, wantErr: "absolute http(s) URL"},
		{name: "missing format", modify: func(c *targetConfig) { c.Format = "" }, wantErr: "format is required"},
		{name: "missing item_path", modify: func(c *targetConfig) { c.ItemPath = "" }, wantErr: "item_path"},
		{name: "empty fields", modify: func(c *targetConfig) { c.Fields = nil }, wantErr: "fields is required"},
		{name: "empty field name", modify: func(c *targetConfig) { c.Fields = []fieldConfig{{Path: "."}} }, wantErr: "name is required"},
		{
			name:    "duplicate field name",
			modify:  func(c *targetConfig) { c.Fields = []fieldConfig{{Name: "a", Path: ".x"}, {Name: "a", Path: ".y"}} },
			wantErr: "duplicate field name",
		},
		{name: "missing field path", modify: func(c *targetConfig) { c.Fields = []fieldConfig{{Name: "a"}} }, wantErr: "path is required"},
		{
			name:    "no tracked fields",
			modify:  func(c *targetConfig) { c.Fields = []fieldConfig{{Name: "a", Path: ".", Mode: FieldModeDisplayOnly}} },
			wantErr: "at least one tracked field",
		},
		{
			name:    "no displayed fields",
			modify:  func(c *targetConfig) { c.Fields = []fieldConfig{{Name: "a", Path: ".", Mode: FieldModeTrackOnly}} },
			wantErr: "at least one displayed field",
		},
		{
			name:    "empty item_key part",
			modify:  func(c *targetConfig) { c.ItemKey = []string{"@id", ""} },
			wantErr: "item_key must not contain empty paths",
		},
		{
			name: "threshold without item_key",
			modify: func(c *targetConfig) {
				c.Fields = []fieldConfig{{Name: "price", Path: ".p", Threshold: &thresholdConfig{Absolute: jsonVal("30")}}}
			},
			wantErr: "requires an explicit item_key",
		},
		{
			name: "threshold on display_only",
			modify: func(c *targetConfig) {
				c.ItemKey = []string{"@id"}
				c.Fields = []fieldConfig{
					{Name: "name", Path: ".n"},
					{Name: "price", Path: ".p", Mode: FieldModeDisplayOnly, Threshold: &thresholdConfig{Absolute: jsonVal("30")}},
				}
			},
			wantErr: "display_only",
		},
		{
			name: "threshold path in item_key",
			modify: func(c *targetConfig) {
				c.ItemKey = []string{".p"}
				c.Fields = []fieldConfig{{Name: "price", Path: ".p", Threshold: &thresholdConfig{Absolute: jsonVal("30")}}}
			},
			wantErr: "must not be part of item_key",
		},
		{
			name: "threshold empty",
			modify: func(c *targetConfig) {
				c.ItemKey = []string{"@id"}
				c.Fields = []fieldConfig{{Name: "price", Path: ".p", Threshold: &thresholdConfig{}}}
			},
			wantErr: "exactly one of absolute or percent",
		},
		{
			name: "threshold both",
			modify: func(c *targetConfig) {
				c.ItemKey = []string{"@id"}
				c.Fields = []fieldConfig{{Name: "price", Path: ".p", Threshold: &thresholdConfig{Absolute: jsonVal("30"), Percent: jsonVal("1")}}}
			},
			wantErr: "exactly one of absolute or percent",
		},
		{
			name: "threshold negative",
			modify: func(c *targetConfig) {
				c.ItemKey = []string{"@id"}
				c.Fields = []fieldConfig{{Name: "price", Path: ".p", Threshold: &thresholdConfig{Percent: jsonVal("-0.5")}}}
			},
			wantErr: "must be >= 0",
		},
		{
			name: "threshold non-number",
			modify: func(c *targetConfig) {
				c.ItemKey = []string{"@id"}
				c.Fields = []fieldConfig{{Name: "price", Path: ".p", Threshold: &thresholdConfig{Absolute: jsonVal(`"30"`)}}}
			},
			wantErr: "must be a number",
		},
		{name: "html image_path without attr", modify: func(c *targetConfig) { c.ImagePath = "img" }, wantErr: "image_path"},
		{name: "html image_path valid", modify: func(c *targetConfig) { c.ImagePath = "img@src" }},
		{name: "pagination max_pages 0", modify: func(c *targetConfig) { c.Pagination = &paginationConfig{MaxPages: 0} }, wantErr: "pagination.max_pages"},
		{name: "pagination start negative", modify: func(c *targetConfig) { c.Pagination = &paginationConfig{Start: -1, MaxPages: 2} }, wantErr: "pagination.start"},
		{name: "confirm_runs negative", modify: func(c *targetConfig) { c.Guard.ConfirmRuns = -1 }, wantErr: "confirm_runs"},
		{name: "ratio 1", modify: func(c *targetConfig) { c.Guard.MaxRemovedRatio = 1 }, wantErr: "max_removed_ratio"},
		{name: "ratio negative", modify: func(c *targetConfig) { c.Guard.MaxRemovedRatio = -0.1 }, wantErr: "max_removed_ratio"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validTargetConfig()
			tt.modify(&cfg)
			_, err := buildTarget(&cfg)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestBuildTargetReportsAllProblems(t *testing.T) {
	_, err := buildTarget(&targetConfig{Guard: Guard{ConfirmRuns: 1}})
	for _, want := range []string{"name", "endpoint", "format", "item_path", "fields"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want containing %q", err, want)
		}
	}
}

func TestFormatUnmarshalText(t *testing.T) {
	for raw, want := range map[string]Format{"html": FormatHTML, "json": FormatJSON, "xml": FormatXML} {
		var f Format
		if err := f.UnmarshalText([]byte(raw)); err != nil || f != want {
			t.Errorf("%q: got (%q, %v), want %q", raw, f, err, want)
		}
	}
	for _, bad := range []string{"", "auto", "yaml"} {
		var f Format
		if err := f.UnmarshalText([]byte(bad)); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestFieldModeUnmarshalText(t *testing.T) {
	for raw, want := range map[string]FieldMode{"": FieldModeBoth, "both": FieldModeBoth, "display_only": FieldModeDisplayOnly, "track_only": FieldModeTrackOnly} {
		var m FieldMode
		if err := m.UnmarshalText([]byte(raw)); err != nil || m != want {
			t.Errorf("%q: got (%q, %v), want %q", raw, m, err, want)
		}
	}
	var m FieldMode
	if err := m.UnmarshalText([]byte("filter_only")); err == nil {
		t.Error("filter_only: expected error")
	}
}
