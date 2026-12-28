package tracker

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

type fieldSet struct{ all, tracked, displayed []Field }

func (set *fieldSet) add(field Field) {
	set.all = append(set.all, field)
	if field.isTracked() {
		set.tracked = append(set.tracked, field)
	}
	if field.isDisplayed() {
		set.displayed = append(set.displayed, field)
	}
}

func buildFields(cfgs []fieldConfig, itemKey []string) (fields fieldSet, errs []error) {
	if len(cfgs) == 0 {
		return fieldSet{}, []error{errors.New("fields is required and must not be empty")}
	}
	fields.all = make([]Field, 0, len(cfgs))
	seen := make(map[string]bool, len(cfgs))
	for i, fc := range cfgs {
		label := fmt.Sprintf("field %d (%s)", i, fc.Name)
		if fc.Name == "" {
			errs = append(errs, fmt.Errorf("field %d: name is required", i))
		} else if seen[fc.Name] {
			errs = append(errs, fmt.Errorf("%s: duplicate field name", label))
		}
		seen[fc.Name] = true

		if fc.Path == "" {
			errs = append(errs, fmt.Errorf("%s: path is required (use \".\" for the matched value)", label))
		}
		mode := cmp.Or(fc.Mode, FieldModeBoth)
		if mode != FieldModeBoth && mode != FieldModeDisplayOnly && mode != FieldModeTrackOnly {
			errs = append(errs, fmt.Errorf("%s: unknown mode %q", label, mode))
		}

		th, err := parseThreshold(fc.Threshold)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
		}
		if th != nil {
			if mode == FieldModeDisplayOnly {
				errs = append(errs, fmt.Errorf("%s: threshold is not allowed on a display_only field", label))
			}
			if len(itemKey) == 0 {
				errs = append(errs, fmt.Errorf("%s: threshold requires an explicit item_key", label))
			} else if slices.Contains(itemKey, fc.Path) {
				errs = append(errs, fmt.Errorf("%s: threshold field path %q must not be part of item_key", label, fc.Path))
			}
		}

		field := Field{Name: fc.Name, Path: fc.Path, Mode: mode, Threshold: th}
		fields.add(field)
	}
	if len(fields.tracked) == 0 {
		errs = append(errs, errors.New("fields must include at least one tracked field"))
	}
	if len(fields.displayed) == 0 {
		errs = append(errs, errors.New("fields must include at least one displayed field"))
	}
	return fields, errs
}
