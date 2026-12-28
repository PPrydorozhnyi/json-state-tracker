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

// Format selects how a response body is parsed and which path syntax applies.
type Format string

// Supported formats.
const (
	FormatHTML Format = "html"
	FormatJSON Format = "json"
	FormatXML  Format = "xml"
)

// UnmarshalText rejects unknown or implicit formats at config load.
func (f *Format) UnmarshalText(text []byte) error {
	switch parsed := Format(text); parsed {
	case FormatHTML, FormatJSON, FormatXML:
		*f = parsed
		return nil
	default:
		return fmt.Errorf("unknown format %q, want html, json or xml", text)
	}
}

// FieldMode controls whether a field participates in change tracking, message
// display, or both.
type FieldMode string

// Supported field modes.
const (
	FieldModeBoth        FieldMode = "both"
	FieldModeDisplayOnly FieldMode = "display_only"
	FieldModeTrackOnly   FieldMode = "track_only"
)

// UnmarshalText rejects unknown field modes at config load.
func (m *FieldMode) UnmarshalText(text []byte) error {
	switch parsed := FieldMode(text); parsed {
	case "", FieldModeBoth:
		*m = FieldModeBoth
		return nil
	case FieldModeDisplayOnly, FieldModeTrackOnly:
		*m = parsed
		return nil
	default:
		return fmt.Errorf("unknown field mode %q, want both, display_only or track_only", text)
	}
}

// targetConfig is the strict JSON schema decoded from targets.json before
// validation and resolution into a runtime Target.
type targetConfig struct {
	Headers    map[string]string `json:"headers,omitempty"`
	Pagination *paginationConfig `json:"pagination,omitempty"`
	Enabled    *bool             `json:"enabled,omitempty"`
	Name       string            `json:"name"`
	Endpoint   string            `json:"endpoint"`
	Format     Format            `json:"format"`
	ItemPath   string            `json:"item_path"`
	ImagePath  string            `json:"image_path,omitempty"`
	ItemKey    []string          `json:"item_key,omitempty"`
	Fields     []fieldConfig     `json:"fields"`
	Guard      Guard             `json:"guard,omitzero"`
}

type fieldConfig struct {
	Threshold *thresholdConfig `json:"threshold,omitempty"`
	Name      string           `json:"name"`
	Path      string           `json:"path"`
	Mode      FieldMode        `json:"mode,omitempty"`
}

type paginationConfig struct {
	Param         string `json:"param,omitempty"`
	PageItemsPath string `json:"page_items_path,omitempty"`
	Start         int    `json:"start,omitzero"`
	MaxPages      int    `json:"max_pages"`
}

// Field is a validated, resolved extraction rule belonging to a Target.
type Field struct {
	Threshold *Threshold
	Name      string
	Path      string
	Mode      FieldMode
}

func (f Field) isTracked() bool   { return f.Mode != FieldModeDisplayOnly }
func (f Field) isDisplayed() bool { return f.Mode != FieldModeTrackOnly }

// Target is a validated, ready-to-run endpoint with all defaults and field
// subsets resolved at load time.
type Target struct {
	Headers    map[string]string
	Pagination *Pagination
	Name       string
	Endpoint   string
	Format     Format
	ItemPath   string
	ImagePath  string
	ItemKey    []string
	Fields     fieldSet
	Guard      Guard
	Enabled    bool
}

// Pagination walks MaxPages pages starting at Start through the Param query
// parameter, using PageItemsPath to detect empty or repeated pages.
type Pagination struct {
	Param         string
	PageItemsPath string
	Start         int
	MaxPages      int
}

// Guard protects the saved state from scans that look broken rather than real.
type Guard struct {
	ConfirmRuns     int     `json:"confirm_runs,omitzero"`      // default 2
	MaxRemovedRatio float64 `json:"max_removed_ratio,omitzero"` // 0 = disabled
}

// buildTarget validates cfg and resolves defaults once so runtime code never
// has to re-interpret missing config fields.
func buildTarget(cfg *targetConfig) (Target, error) {
	var errs []error
	if !targetNamePattern.MatchString(cfg.Name) {
		errs = append(errs, fmt.Errorf("name %q must match %s", cfg.Name, targetNamePattern))
	}
	if err := validateEndpoint(cfg.Endpoint); err != nil {
		errs = append(errs, err)
	}
	if cfg.Format == "" {
		errs = append(errs, errors.New("format is required (html, json or xml)"))
	}
	if cfg.ItemPath == "" {
		errs = append(errs, errors.New("item_path is required"))
	}
	if slices.Contains(cfg.ItemKey, "") {
		errs = append(errs, errors.New("item_key must not contain empty paths"))
	}
	if _, attr := parseHTMLPath(cfg.ImagePath); cfg.Format == FormatHTML && cfg.ImagePath != "" && attr == "" {
		errs = append(errs, fmt.Errorf("image_path %q must end with @attr for html, e.g. img@src", cfg.ImagePath))
	}

	fields, fieldErrs := buildFields(cfg.Fields, cfg.ItemKey)
	errs = append(errs, fieldErrs...)

	pagination, pageErrs := buildPagination(cfg.Pagination, cfg.ItemPath)
	errs = append(errs, pageErrs...)

	guard := cfg.Guard
	if guard.ConfirmRuns == 0 {
		guard.ConfirmRuns = defaultConfirmRuns
	}
	if guard.ConfirmRuns < 1 {
		errs = append(errs, fmt.Errorf("guard.confirm_runs must be >= 1, got %d", guard.ConfirmRuns))
	}
	if guard.MaxRemovedRatio < 0 || guard.MaxRemovedRatio >= 1 {
		errs = append(errs, fmt.Errorf("guard.max_removed_ratio must be in [0, 1), got %v", guard.MaxRemovedRatio))
	}

	if err := errors.Join(errs...); err != nil {
		return Target{}, err
	}
	return Target{
		Name:       cfg.Name,
		Enabled:    cfg.Enabled == nil || *cfg.Enabled,
		Endpoint:   cfg.Endpoint,
		Format:     cfg.Format,
		ItemPath:   cfg.ItemPath,
		ImagePath:  cfg.ImagePath,
		ItemKey:    slices.Clone(cfg.ItemKey),
		Fields:     fields,
		Headers:    cfg.Headers,
		Pagination: pagination,
		Guard:      guard,
	}, nil
}

func buildPagination(cfg *paginationConfig, itemPath string) (*Pagination, []error) {
	if cfg == nil {
		return nil, nil
	}
	var errs []error
	if cfg.Start < 0 {
		errs = append(errs, fmt.Errorf("pagination.start must be >= 0, got %d", cfg.Start))
	}
	if cfg.MaxPages < 1 {
		errs = append(errs, fmt.Errorf("pagination.max_pages must be >= 1, got %d", cfg.MaxPages))
	}
	return &Pagination{
		Param:         cmp.Or(cfg.Param, defaultPageParam),
		PageItemsPath: cmp.Or(cfg.PageItemsPath, itemPath),
		Start:         cfg.Start,
		MaxPages:      cfg.MaxPages,
	}, errs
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

func (t *Target) logf(format string, args ...any) {
	log.Printf("[%s] "+format, append([]any{t.Name}, args...)...)
}
