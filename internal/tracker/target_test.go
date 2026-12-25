package tracker

import (
	"strings"
	"testing"
)

func validTarget() Target {
	t := Target{Name: "opera", Endpoint: "https://opera.com.ua/afisha", TrackPath: ".title a"}
	t.applyDefaults()
	return t
}

func TestApplyDefaults(t *testing.T) {
	target := Target{TrackPath: ".title a", Pagination: &Pagination{Max: 3}}
	target.applyDefaults()

	if target.Pagination.Param != "page" || target.Pagination.ItemPath != ".title a" {
		t.Errorf("pagination defaults = %+v", target.Pagination)
	}
	if target.Guard.ConfirmRuns != defaultConfirmRuns {
		t.Errorf("confirm_runs = %d, want %d", target.Guard.ConfirmRuns, defaultConfirmRuns)
	}

	custom := Target{TrackPath: ".x", Pagination: &Pagination{Max: 1, Param: "p", ItemPath: ".y"}, Guard: Guard{ConfirmRuns: 5}}
	custom.applyDefaults()
	if custom.Pagination.Param != "p" || custom.Pagination.ItemPath != ".y" || custom.Guard.ConfirmRuns != 5 {
		t.Errorf("explicit values overwritten: %+v %+v", custom.Pagination, custom.Guard)
	}
}

func TestTargetValidate(t *testing.T) {
	tests := []struct {
		modify  func(*Target)
		name    string
		wantErr string
	}{
		{name: "valid", modify: func(*Target) {}},
		{name: "empty name", modify: func(t *Target) { t.Name = "" }, wantErr: "name"},
		{name: "name with path chars", modify: func(t *Target) { t.Name = "../x" }, wantErr: "name"},
		{name: "uppercase name", modify: func(t *Target) { t.Name = "Opera" }, wantErr: "name"},
		{name: "missing endpoint", modify: func(t *Target) { t.Endpoint = "" }, wantErr: "endpoint is required"},
		{name: "relative endpoint", modify: func(t *Target) { t.Endpoint = "/afisha" }, wantErr: "absolute http(s) URL"},
		{name: "ftp endpoint", modify: func(t *Target) { t.Endpoint = "ftp://example.com" }, wantErr: "absolute http(s) URL"},
		{name: "missing track_path", modify: func(t *Target) { t.TrackPath = "" }, wantErr: "track_path"},
		{name: "track_fields with json", modify: func(t *Target) { t.Format = FormatJSON; t.TrackFields = []string{"a.b"} }},
		{name: "item_key without track_fields", modify: func(t *Target) { t.ItemKey = []string{"@id"} }, wantErr: "item_key needs track_fields"},
		{
			name:    "empty item_key part",
			modify:  func(t *Target) { t.TrackFields = []string{"b"}; t.ItemKey = []string{"@id", ""} },
			wantErr: "empty paths",
		},
		{name: "pagination max 0", modify: func(t *Target) { t.Pagination = &Pagination{Max: 0} }, wantErr: "pagination.max"},
		{name: "confirm_runs negative", modify: func(t *Target) { t.Guard.ConfirmRuns = -1 }, wantErr: "confirm_runs"},
		{name: "ratio 1", modify: func(t *Target) { t.Guard.MaxRemovedRatio = 1 }, wantErr: "max_removed_ratio"},
		{name: "ratio negative", modify: func(t *Target) { t.Guard.MaxRemovedRatio = -0.1 }, wantErr: "max_removed_ratio"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := validTarget()
			tt.modify(&target)
			err := target.validate()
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

func TestTargetValidateReportsAllProblems(t *testing.T) {
	target := Target{Guard: Guard{ConfirmRuns: 1}}
	err := target.validate()
	for _, want := range []string{"name", "endpoint", "track_path"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want containing %q", err, want)
		}
	}
}

func TestValidateTargets(t *testing.T) {
	if err := validateTargets(nil); err == nil {
		t.Error("empty list: expected error")
	}
	if err := validateTargets([]Target{validTarget(), validTarget()}); err == nil || !strings.Contains(err.Error(), "duplicate name") {
		t.Errorf("duplicate: err = %v", err)
	}
	other := validTarget()
	other.Name = "other"
	if err := validateTargets([]Target{validTarget(), other}); err != nil {
		t.Errorf("unique names: unexpected error %v", err)
	}
}

func TestFormatUnmarshalText(t *testing.T) {
	for raw, want := range map[string]Format{"": FormatAuto, "auto": FormatAuto, "html": FormatHTML, "json": FormatJSON, "xml": FormatXML} {
		var f Format
		if err := f.UnmarshalText([]byte(raw)); err != nil || f != want {
			t.Errorf("%q: got (%q, %v), want %q", raw, f, err, want)
		}
	}
	var f Format
	if err := f.UnmarshalText([]byte("yaml")); err == nil {
		t.Error("yaml: expected error")
	}
}
