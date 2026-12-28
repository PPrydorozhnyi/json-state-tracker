package tracker

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

type thresholdKind uint8

const (
	thresholdAbsolute thresholdKind = iota + 1
	thresholdPercent
)

// Threshold suppresses numeric field edits whose magnitude does not exceed
// limit. Both increases and decreases are compared against the last accepted
// value so small per-poll moves still accumulate into one alert.
type Threshold struct {
	limit *big.Rat
	kind  thresholdKind
}

type thresholdConfig struct {
	Absolute *jsontext.Value `json:"absolute,omitempty"`
	Percent  *jsontext.Value `json:"percent,omitempty"`
}

func parseThreshold(cfg *thresholdConfig) (*Threshold, error) {
	if cfg == nil {
		return nil, nil
	}
	hasAbs, hasPct := cfg.Absolute != nil, cfg.Percent != nil
	if hasAbs == hasPct {
		return nil, errors.New("threshold must set exactly one of absolute or percent")
	}
	if hasAbs {
		limit, err := parseNonNegativeRat(*cfg.Absolute)
		if err != nil {
			return nil, fmt.Errorf("threshold.absolute: %w", err)
		}
		return &Threshold{kind: thresholdAbsolute, limit: limit}, nil
	}
	limit, err := parseNonNegativeRat(*cfg.Percent)
	if err != nil {
		return nil, fmt.Errorf("threshold.percent: %w", err)
	}
	return &Threshold{kind: thresholdPercent, limit: limit}, nil
}

func parseNonNegativeRat(raw jsontext.Value) (*big.Rat, error) {
	if raw.Kind() != '0' {
		return nil, fmt.Errorf("must be a number, got %s", raw)
	}
	r, ok := new(big.Rat).SetString(string(raw))
	if !ok {
		return nil, fmt.Errorf("invalid number %s", raw)
	}
	if r.Sign() < 0 {
		return nil, fmt.Errorf("must be >= 0, got %s", raw)
	}
	return r, nil
}

var hundredRat = big.NewRat(100, 1)

// isSignificant reports whether changing from oldVal to newVal should trigger
// an alert. Ambiguous numbers or unit changes fall back to plain text diff.
func (th *Threshold) isSignificant(oldVal, newVal string) bool {
	if oldVal == newVal {
		return false
	}
	if th == nil {
		return true
	}
	oldNum, oldUnit, isOldOK := parseNumericValue(oldVal)
	newNum, newUnit, isNewOK := parseNumericValue(newVal)
	if !isOldOK || !isNewOK || oldUnit != newUnit {
		return true
	}
	diff := new(big.Rat).Sub(newNum, oldNum)
	diff.Abs(diff)
	if th.kind == thresholdAbsolute {
		return diff.Cmp(th.limit) > 0
	}
	if oldNum.Sign() == 0 {
		return newNum.Sign() != 0
	}
	lhs := new(big.Rat).Mul(hundredRat, diff)
	rhs := new(big.Rat).Mul(th.limit, new(big.Rat).Abs(oldNum))
	return lhs.Cmp(rhs) > 0
}

// parseNumericValue extracts a single number and its surrounding unit text.
// Spaces and commas are thousands separators only (comma groups must be 3
// digits so European decimals like "19,99" fall back to text diff); "." is
// the decimal separator only.
func parseNumericValue(s string) (num *big.Rat, unit string, isOK bool) {
	start, end, isSingle := findSingleNumberSpan(s)
	if !isSingle {
		return nil, "", false
	}
	parsed, isValid := parseDecimalToken(s[start:end])
	if !isValid {
		return nil, "", false
	}
	prefix := strings.TrimSpace(s[:start])
	suffix := strings.TrimSpace(s[end:])
	return parsed, prefix + "\x00" + suffix, true
}

// findSingleNumberSpan returns the byte range of the only numeric token in s.
func findSingleNumberSpan(s string) (start, end int, isSingle bool) {
	found := false
	for i := 0; i < len(s); {
		if !isASCIIDigit(s[i]) {
			i++
			continue
		}
		if found {
			return 0, 0, false
		}
		tokStart := i
		if tokStart > 0 && (s[tokStart-1] == '-' || s[tokStart-1] == '.' || s[tokStart-1] == ',') {
			tokStart--
		}
		tokEnd := i + 1
		for tokEnd < len(s) {
			if isASCIIDigit(s[tokEnd]) {
				tokEnd++
				continue
			}
			if (s[tokEnd] == ' ' || s[tokEnd] == ',' || s[tokEnd] == '.') && tokEnd+1 < len(s) && isASCIIDigit(s[tokEnd+1]) {
				tokEnd++
				continue
			}
			break
		}
		start, end, found = tokStart, tokEnd, true
		i = tokEnd
	}
	return start, end, found
}

// parseDecimalToken validates and parses one number token using space or comma
// as thousands separator and dot as decimal separator.
func parseDecimalToken(tok string) (*big.Rat, bool) {
	sign := ""
	if rest, isNeg := strings.CutPrefix(tok, "-"); isNeg {
		sign = "-"
		tok = rest
	}
	if tok == "" || !isASCIIDigit(tok[0]) {
		return nil, false
	}
	intPart, fracPart, hasDot := strings.Cut(tok, ".")
	if hasDot {
		if fracPart == "" || !isAllDigits(fracPart) {
			return nil, false
		}
	}
	digits, isIntOK := parseGroupedInt(intPart)
	if !isIntOK {
		return nil, false
	}
	canonical := sign + digits
	if hasDot {
		canonical += "." + fracPart
	}
	r, ok := new(big.Rat).SetString(canonical)
	return r, ok
}

// parseGroupedInt accepts plain digits, space-grouped thousands, or
// comma-grouped thousands, rejecting mixed or malformed groups.
func parseGroupedInt(s string) (string, bool) {
	hasSpace := strings.ContainsRune(s, ' ')
	hasComma := strings.ContainsRune(s, ',')
	if hasSpace && hasComma {
		return "", false
	}
	sep := ""
	switch {
	case hasSpace:
		sep = " "
	case hasComma:
		sep = ","
	default:
		return s, isAllDigits(s)
	}
	var out strings.Builder
	for i, group := range strings.Split(s, sep) {
		if !isAllDigits(group) {
			return "", false
		}
		if i == 0 {
			if group == "" || len(group) > 3 {
				return "", false
			}
		} else if len(group) != 3 {
			return "", false
		}
		out.WriteString(group)
	}
	return out.String(), true
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}
