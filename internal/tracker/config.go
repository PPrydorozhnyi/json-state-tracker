package tracker

import (
	"cmp"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	defaultTargetsFile = "targets.json"
	stateDir           = "state"
)

// placeholderPattern matches ${NAME} references to secrets in header values.
var placeholderPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// loadTargets reads TARGETS_FILE (default targets.json) and resolves secret
// placeholders from TARGET_SECRETS, then from env.
func loadTargets() ([]Target, error) {
	path := cmp.Or(os.Getenv("TARGETS_FILE"), defaultTargetsFile)
	data, err := os.ReadFile(filepath.Clean(path)) //nolint:gosec // G703: TARGETS_FILE is set by the operator running the tool
	if err != nil {
		return nil, fmt.Errorf("read targets: %w", err)
	}

	secrets, err := parseSecrets(os.Getenv("TARGET_SECRETS"))
	if err != nil {
		return nil, err
	}
	isMasking, err := shouldMaskSecrets(os.Getenv("MASK_SECRETS"))
	if err != nil {
		return nil, err
	}
	if isMasking {
		maskSecrets(os.Stdout, secrets)
	}
	return parseTargets(data, func(name string) (string, bool) {
		if val, ok := secrets[name]; ok {
			return val, true
		}
		return os.LookupEnv(name)
	})
}

func parseTargets(data []byte, lookupSecret func(string) (string, bool)) ([]Target, error) {
	var configs []targetConfig
	if err := json.Unmarshal(data, &configs, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("parse targets: %w", err)
	}
	if len(configs) == 0 {
		return nil, errors.New("no targets configured")
	}

	targets := make([]Target, 0, len(configs))
	seen := make(map[string]bool, len(configs))
	var errs []error
	for i := range configs {
		cfg := &configs[i]
		if seen[cfg.Name] && cfg.Name != "" {
			errs = append(errs, fmt.Errorf("target %d: duplicate name %q", i, cfg.Name))
		}
		seen[cfg.Name] = true

		target, err := buildTarget(cfg)
		if err != nil {
			errs = append(errs, fmt.Errorf("target %d (%s): %w", i, cfg.Name, err))
			continue
		}
		if target.Enabled {
			expanded, secretErrs := expandHeaderSecrets(i, target.Name, target.Headers, lookupSecret)
			if len(secretErrs) > 0 {
				errs = append(errs, secretErrs...)
				continue
			}
			target.Headers = expanded
		}
		targets = append(targets, target)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return targets, nil
}

func expandHeaderSecrets(index int, targetName string, headers map[string]string, lookupSecret func(string) (string, bool)) (map[string]string, []error) {
	if len(headers) == 0 {
		return nil, nil
	}
	expanded := make(map[string]string, len(headers))
	var errs []error
	for key, val := range headers {
		resolved, err := expandPlaceholders(val, lookupSecret)
		if err != nil {
			errs = append(errs, fmt.Errorf("target %d (%s): header %s: %w", index, targetName, key, err))
			continue
		}
		expanded[key] = resolved
	}
	return expanded, errs
}

// parseSecrets reads TARGET_SECRETS, a flat JSON object of secret values.
func parseSecrets(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var secrets map[string]string
	if err := json.Unmarshal([]byte(raw), &secrets); err != nil {
		return nil, fmt.Errorf("invalid TARGET_SECRETS JSON object: %w", err)
	}
	return secrets, nil
}

// shouldMaskSecrets reads MASK_SECRETS; masking is on unless set to false.
func shouldMaskSecrets(raw string) (bool, error) {
	if raw == "" {
		return true, nil
	}
	isMasking, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("MASK_SECRETS must be true or false, got %q", raw)
	}
	return isMasking, nil
}

// maskSecrets registers each value with GitHub Actions log masking. GitHub
// masks only the whole TARGET_SECRETS string, so a single value from inside
// it would otherwise appear in logs unmasked. Outside Actions these lines
// print the values in plain text, hence MASK_SECRETS=false for local runs.
func maskSecrets(w io.Writer, secrets map[string]string) {
	for _, val := range slices.Sorted(maps.Values(secrets)) {
		for line := range strings.Lines(val) {
			if line = strings.TrimSpace(line); line != "" {
				_, _ = fmt.Fprintf(w, "::add-mask::%s\n", line)
			}
		}
	}
}

// expandPlaceholders replaces ${NAME} with secret values and fails on any
// undefined name, so a typo can't silently send a literal "${NAME}" header.
func expandPlaceholders(s string, lookupSecret func(string) (string, bool)) (string, error) {
	var missing []string
	expanded := placeholderPattern.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		if val, ok := lookupSecret(name); ok {
			return val
		}
		missing = append(missing, name)
		return match
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("undefined secret %s", strings.Join(missing, ", "))
	}
	return expanded, nil
}
