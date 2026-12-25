package tracker

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"slices"
)

const (
	defaultPageParam   = "page"
	defaultConfirmRuns = 2
)

// targetNamePattern keeps names safe to use as state file names.
var targetNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)

// Format selects how a response body is parsed.
type Format string

// Supported formats.
const (
	FormatAuto Format = "" // detect from Content-Type
	FormatHTML Format = "html"
	FormatJSON Format = "json"
	FormatXML  Format = "xml"
)

// UnmarshalText rejects unknown formats at config load instead of at fetch.
func (f *Format) UnmarshalText(text []byte) error {
	switch parsed := Format(text); parsed {
	case FormatAuto, FormatHTML, FormatJSON, FormatXML:
		*f = parsed
		return nil
	case "auto":
		*f = FormatAuto
		return nil
	default:
		return fmt.Errorf("unknown format %q, want auto, html, json or xml", text)
	}
}

// Target is one tracked endpoint from targets.json.
type Target struct {
	Headers     map[string]string `json:"headers,omitempty"`
	Pagination  *Pagination       `json:"pagination,omitempty"` // nil = single page
	Enabled     *bool             `json:"enabled,omitempty"`    // nil = true; false keeps config and state, but is not run
	Name        string            `json:"name"`
	Endpoint    string            `json:"endpoint"`
	Format      Format            `json:"format,omitempty"`
	TrackPath   string            `json:"track_path"`
	ImagePath   string            `json:"image_path,omitempty"` // photo of each item, never part of the state
	statePath   string            // derived from Name by the loader, not configured
	TrackFields []string          `json:"track_fields,omitempty"`
	ItemKey     []string          `json:"item_key,omitempty"` // identifies an item, so edited fields are reported as changes
	Guard       Guard             `json:"guard,omitzero"`
}

// Pagination walks pages 0..Max-1 through the Param query parameter.
type Pagination struct {
	Param    string `json:"param,omitempty"`     // default "page"
	ItemPath string `json:"item_path,omitempty"` // default Target.TrackPath
	Max      int    `json:"max"`
}

// Guard protects the saved state from scans that look broken rather than real.
type Guard struct {
	ConfirmRuns     int     `json:"confirm_runs,omitzero"`      // default 2
	MaxRemovedRatio float64 `json:"max_removed_ratio,omitzero"` // 0 = disabled
}

func (t *Target) isEnabled() bool {
	return t.Enabled == nil || *t.Enabled
}

func (t *Target) applyDefaults() {
	if t.Pagination != nil {
		t.Pagination.Param = cmp.Or(t.Pagination.Param, defaultPageParam)
		t.Pagination.ItemPath = cmp.Or(t.Pagination.ItemPath, t.TrackPath)
	}
	t.Guard.ConfirmRuns = cmp.Or(t.Guard.ConfirmRuns, defaultConfirmRuns)
}

// validate reports every problem at once, so one config edit can fix them all.
func (t *Target) validate() error {
	var errs []error
	if !targetNamePattern.MatchString(t.Name) {
		errs = append(errs, fmt.Errorf("name %q must match %s", t.Name, targetNamePattern))
	}
	if err := validateEndpoint(t.Endpoint); err != nil {
		errs = append(errs, err)
	}
	if t.TrackPath == "" {
		errs = append(errs, errors.New("track_path is required"))
	}
	if len(t.ItemKey) > 0 && len(t.TrackFields) == 0 {
		errs = append(errs, errors.New("item_key needs track_fields, since changes are compared field by field"))
	}
	if slices.Contains(t.ItemKey, "") || slices.Contains(t.TrackFields, "") {
		errs = append(errs, errors.New("item_key and track_fields must not contain empty paths"))
	}
	if _, attr := parseHTMLPath(t.ImagePath); t.Format == FormatHTML && t.ImagePath != "" && attr == "" {
		errs = append(errs, fmt.Errorf("image_path %q must end with @attr for html, e.g. img@src", t.ImagePath))
	}
	if t.Pagination != nil && t.Pagination.Max < 1 {
		errs = append(errs, fmt.Errorf("pagination.max must be >= 1, got %d", t.Pagination.Max))
	}
	if t.Guard.ConfirmRuns < 1 {
		errs = append(errs, fmt.Errorf("guard.confirm_runs must be >= 1, got %d", t.Guard.ConfirmRuns))
	}
	if ratio := t.Guard.MaxRemovedRatio; ratio < 0 || ratio >= 1 {
		errs = append(errs, fmt.Errorf("guard.max_removed_ratio must be in [0, 1), got %v", ratio))
	}
	return errors.Join(errs...)
}

func validateEndpoint(endpoint string) error {
	if endpoint == "" {
		return errors.New("endpoint is required")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("endpoint: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("endpoint %q must be an absolute http(s) URL", endpoint)
	}
	return nil
}

// validateTargets validates each target and checks names are unique, since
// two targets sharing a name would overwrite each other's state file.
func validateTargets(targets []Target) error {
	if len(targets) == 0 {
		return errors.New("no targets configured")
	}
	var errs []error
	seen := make(map[string]bool, len(targets))
	for i := range targets {
		t := &targets[i]
		if err := t.validate(); err != nil {
			errs = append(errs, fmt.Errorf("target %d (%s): %w", i, t.Name, err))
		}
		if seen[t.Name] {
			errs = append(errs, fmt.Errorf("target %d: duplicate name %q", i, t.Name))
		}
		seen[t.Name] = true
	}
	return errors.Join(errs...)
}

func (t *Target) logf(format string, args ...any) {
	log.Printf("[%s] "+format, append([]any{t.Name}, args...)...)
}
