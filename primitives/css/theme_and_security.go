package css

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrInvalidTokenName is returned when a custom property name does not follow
	// the --raw-[a-z0-9-]+ or --label-[0-9]+ naming contract.
	ErrInvalidTokenName = errors.New("rawgo-css: invalid custom property name")

	// ErrUnsafeTokenValue is returned when a custom property value contains
	// disallowed characters or CSS injection constructs (e.g. ';', '{', '}', '\', 'url(', '@import').
	ErrUnsafeTokenValue = errors.New("rawgo-css: unsafe or malformed custom property value")

	// ErrInvalidSelector is returned when a theme scope selector contains unsafe syntax.
	ErrInvalidSelector = errors.New("rawgo-css: invalid or unsafe theme scope selector")

	// ErrInputTooLarge is returned when an input stylesheet exceeds MaxInputBytes.
	ErrInputTooLarge = errors.New("rawgo-css: input exceeds maximum allowed byte size")

	// ErrSyntaxError is returned when CSS lexical validation detects unbalanced delimiters or quotes.
	ErrSyntaxError = errors.New("rawgo-css: stylesheet syntax error")
)

// MaxTokenValueBytes bounds the length of any single custom property value.
const MaxTokenValueBytes = 512

// ThemeConfig defines a validated brand/theme custom property override configuration.
type ThemeConfig struct {
	// Selector specifies the CSS scope selector for the theme (defaults to ":root, :host").
	Selector string
	// Layer specifies the cascade layer for the theme (defaults to LayerThemes).
	Layer LayerName
	// SharedTokens defines non-color or shared tokens (e.g. "--raw-radius-md": "0.625rem").
	SharedTokens map[string]string
	// LightTokens defines light-mode token values (e.g. "--raw-primary": "#0f766e" or "--raw-primary-light": "#0f766e").
	LightTokens map[string]string
	// DarkTokens defines dark-mode token values (e.g. "--raw-primary": "#2dd4bf" or "--raw-primary-dark": "#2dd4bf").
	DarkTokens map[string]string
}

// ValidateTokenName verifies that name is a safe custom property identifier in the
// --raw-* or --label-* namespace.
func ValidateTokenName(name string) error {
	if len(name) < 7 || len(name) > 96 {
		return fmt.Errorf("%w: %q length out of bounds", ErrInvalidTokenName, name)
	}
	if !strings.HasPrefix(name, "--raw-") && !strings.HasPrefix(name, "--label-") {
		return fmt.Errorf("%w: %q must start with --raw- or --label-", ErrInvalidTokenName, name)
	}
	for i := 2; i < len(name); i++ {
		c := name[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' {
			return fmt.Errorf("%w: %q contains disallowed byte %q", ErrInvalidTokenName, name, c)
		}
	}
	if strings.HasSuffix(name, "-") || strings.Contains(name, "--raw--") {
		return fmt.Errorf("%w: %q has trailing or consecutive hyphens", ErrInvalidTokenName, name)
	}
	return nil
}

// ValidateTokenValue strictly validates a CSS custom property value against CSS injection
// and breakout vectors. It rejects semicolons, braces, backslashes, comments, newlines,
// HTML angle brackets, url(...), @-rules, and legacy script expressions.
func ValidateTokenValue(val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return fmt.Errorf("%w: empty token value", ErrUnsafeTokenValue)
	}
	if len(trimmed) > MaxTokenValueBytes {
		return fmt.Errorf("%w: exceeds %d bytes", ErrUnsafeTokenValue, MaxTokenValueBytes)
	}

	lower := strings.ToLower(trimmed)
	disallowedSubstrings := []string{
		"/*", "*/", "//", "url(", "expression(", "javascript:", "vbscript:", "data:", "@import", "@charset",
	}
	for _, bad := range disallowedSubstrings {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("%w: contains disallowed construct %q", ErrUnsafeTokenValue, bad)
		}
	}

	parenDepth := 0
	inDoubleQuote := false
	inSingleQuote := false

	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c < 0x20 || c == 0x7f {
			return fmt.Errorf("%w: contains control character 0x%02x", ErrUnsafeTokenValue, c)
		}
		switch c {
		case ';', '{', '}', '\\', '<', '>', '`', '@':
			return fmt.Errorf("%w: contains disallowed character %q", ErrUnsafeTokenValue, c)
		case '"':
			if !inSingleQuote {
				inDoubleQuote = !inDoubleQuote
			}
		case '\'':
			if !inDoubleQuote {
				inSingleQuote = !inSingleQuote
			}
		case '(':
			if !inDoubleQuote && !inSingleQuote {
				parenDepth++
				if parenDepth > 6 {
					return fmt.Errorf("%w: excessive parenthesis nesting", ErrUnsafeTokenValue)
				}
			}
		case ')':
			if !inDoubleQuote && !inSingleQuote {
				parenDepth--
				if parenDepth < 0 {
					return fmt.Errorf("%w: unbalanced closing parenthesis", ErrUnsafeTokenValue)
				}
			}
		default:
			if !inDoubleQuote && !inSingleQuote {
				// Allow ASCII alphanumerics, whitespace, and safe CSS value punctuation (#, %, ., ,, -, +, /)
				isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
				isDigit := c >= '0' && c <= '9'
				isSafePunct := c == ' ' || c == '#' || c == '%' || c == '.' || c == ',' || c == '-' || c == '+' || c == '/'
				if !isAlpha && !isDigit && !isSafePunct {
					return fmt.Errorf("%w: contains unexpected character %q", ErrUnsafeTokenValue, c)
				}
			}
		}
	}

	if inDoubleQuote || inSingleQuote {
		return fmt.Errorf("%w: unterminated string literal", ErrUnsafeTokenValue)
	}
	if parenDepth != 0 {
		return fmt.Errorf("%w: unbalanced parentheses", ErrUnsafeTokenValue)
	}
	return nil
}

// ValidateScopeSelector validates a CSS selector used to scope a theme block.
func ValidateScopeSelector(sel string) error {
	trimmed := strings.TrimSpace(sel)
	if trimmed == "" || len(trimmed) > 160 {
		return fmt.Errorf("%w: empty or oversized selector", ErrInvalidSelector)
	}
	if strings.Contains(trimmed, "/*") || strings.Contains(trimmed, "*/") || strings.Contains(trimmed, "//") {
		return fmt.Errorf("%w: comments not allowed in selector", ErrInvalidSelector)
	}
	bracketDepth := 0
	inQuote := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c < 0x20 || c == 0x7f {
			return fmt.Errorf("%w: control character in selector", ErrInvalidSelector)
		}
		switch c {
		case ';', '{', '}', '\\', '<', '>', '@', '(', ')':
			return fmt.Errorf("%w: disallowed character %q in selector", ErrInvalidSelector, c)
		case '"':
			inQuote = !inQuote
		case '[':
			if !inQuote {
				bracketDepth++
			}
		case ']':
			if !inQuote {
				bracketDepth--
				if bracketDepth < 0 {
					return fmt.Errorf("%w: unbalanced bracket in selector", ErrInvalidSelector)
				}
			}
		}
	}
	if inQuote || bracketDepth != 0 {
		return fmt.Errorf("%w: unbalanced quotes or brackets in selector", ErrInvalidSelector)
	}
	return nil
}

// BuildThemeCSS validates cfg and generates a deterministic, cascade-layered CSS
// stylesheet overriding the specified design tokens.
func BuildThemeCSS(cfg ThemeConfig) (string, error) {
	selector := strings.TrimSpace(cfg.Selector)
	if selector == "" {
		selector = ":root, :host"
	}
	if err := ValidateScopeSelector(selector); err != nil {
		return "", err
	}

	layer := cfg.Layer
	if layer == "" {
		layer = LayerThemes
	}
	switch layer {
	case LayerReset, LayerTokens, LayerBase, LayerThemes, LayerLayouts, LayerComponents, LayerUtilities:
	default:
		return "", fmt.Errorf("rawgo-css: invalid theme target layer %q", layer)
	}

	normalizeKey := func(k, modeSuffix string) string {
		k = strings.TrimSpace(k)
		if modeSuffix != "" && strings.HasPrefix(k, "--raw-") && !strings.HasSuffix(k, "-light") && !strings.HasSuffix(k, "-dark") {
			return k + modeSuffix
		}
		return k
	}

	sharedKeys := make([]string, 0, len(cfg.SharedTokens))
	for k, v := range cfg.SharedTokens {
		if err := ValidateTokenName(k); err != nil {
			return "", err
		}
		if err := ValidateTokenValue(v); err != nil {
			return "", fmt.Errorf("%s: %w", k, err)
		}
		sharedKeys = append(sharedKeys, k)
	}
	sort.Strings(sharedKeys)

	lightMap := make(map[string]string, len(cfg.LightTokens))
	basePairedNames := make(map[string]bool)
	for rawKey, v := range cfg.LightTokens {
		k := normalizeKey(rawKey, "-light")
		if err := ValidateTokenName(k); err != nil {
			return "", err
		}
		if err := ValidateTokenValue(v); err != nil {
			return "", fmt.Errorf("%s: %w", k, err)
		}
		lightMap[k] = strings.TrimSpace(v)
		basePairedNames[strings.TrimSuffix(k, "-light")] = true
	}

	darkMap := make(map[string]string, len(cfg.DarkTokens))
	for rawKey, v := range cfg.DarkTokens {
		k := normalizeKey(rawKey, "-dark")
		if err := ValidateTokenName(k); err != nil {
			return "", err
		}
		if err := ValidateTokenValue(v); err != nil {
			return "", fmt.Errorf("%s: %w", k, err)
		}
		darkMap[k] = strings.TrimSpace(v)
		basePairedNames[strings.TrimSuffix(k, "-dark")] = true
	}

	lightKeys := make([]string, 0, len(lightMap))
	for k := range lightMap {
		lightKeys = append(lightKeys, k)
	}
	sort.Strings(lightKeys)

	darkKeys := make([]string, 0, len(darkMap))
	for k := range darkMap {
		darkKeys = append(darkKeys, k)
	}
	sort.Strings(darkKeys)

	pairedBases := make([]string, 0, len(basePairedNames))
	for b := range basePairedNames {
		pairedBases = append(pairedBases, b)
	}
	sort.Strings(pairedBases)

	var sb strings.Builder
	sb.WriteString("@layer ")
	sb.WriteString(string(layer))
	sb.WriteString(" {\n  ")
	sb.WriteString(selector)
	sb.WriteString(" {\n")

	for _, k := range sharedKeys {
		sb.WriteString("    ")
		sb.WriteString(k)
		sb.WriteString(": ")
		sb.WriteString(strings.TrimSpace(cfg.SharedTokens[k]))
		sb.WriteString(";\n")
	}
	for _, k := range lightKeys {
		sb.WriteString("    ")
		sb.WriteString(k)
		sb.WriteString(": ")
		sb.WriteString(lightMap[k])
		sb.WriteString(";\n")
	}
	for _, k := range darkKeys {
		sb.WriteString("    ")
		sb.WriteString(k)
		sb.WriteString(": ")
		sb.WriteString(darkMap[k])
		sb.WriteString(";\n")
	}
	for _, base := range pairedBases {
		sb.WriteString("    ")
		sb.WriteString(base)
		sb.WriteString(": var(")
		sb.WriteString(base)
		sb.WriteString("-light);\n")
	}
	sb.WriteString("  }\n")

	if len(pairedBases) > 0 {
		sb.WriteString("\n  @media (prefers-color-scheme: dark) {\n    ")
		sb.WriteString(selector)
		sb.WriteString(" {\n")
		for _, base := range pairedBases {
			sb.WriteString("      ")
			sb.WriteString(base)
			sb.WriteString(": var(")
			sb.WriteString(base)
			sb.WriteString("-dark);\n")
		}
		sb.WriteString("    }\n  }\n")

		sb.WriteString("\n  @supports (color: light-dark(white, black)) {\n    ")
		sb.WriteString(selector)
		sb.WriteString(" {\n")
		for _, base := range pairedBases {
			sb.WriteString("      ")
			sb.WriteString(base)
			sb.WriteString(": light-dark(var(")
			sb.WriteString(base)
			sb.WriteString("-light), var(")
			sb.WriteString(base)
			sb.WriteString("-dark));\n")
		}
		sb.WriteString("    }\n  }\n")
	}

	sb.WriteString("}\n")
	return sb.String(), nil
}

// ContrastAuditItem records the WCAG 2.1 contrast ratio between a foreground and background token pair.
type ContrastAuditItem struct {
	Mode           string  `json:"mode"`
	ForegroundName string  `json:"foreground_name"`
	ForegroundHex  string  `json:"foreground_hex"`
	BackgroundName string  `json:"background_name"`
	BackgroundHex  string  `json:"background_hex"`
	Ratio          float64 `json:"ratio"`
	MinRequired    float64 `json:"min_required"`
	Passes         bool    `json:"passes"`
}

// ContrastRatio calculates the WCAG 2.1 contrast ratio between two hex colors (#RRGGBB or #RGB).
func ContrastRatio(hexA, hexB string) (float64, error) {
	lumA, err := relativeLuminance(hexA)
	if err != nil {
		return 0, err
	}
	lumB, err := relativeLuminance(hexB)
	if err != nil {
		return 0, err
	}
	l1, l2 := lumA, lumB
	if l2 > l1 {
		l1, l2 = l2, l1
	}
	ratio := (l1 + 0.05) / (l2 + 0.05)
	return math.Round(ratio*100) / 100, nil
}

func relativeLuminance(hexColor string) (float64, error) {
	s := strings.TrimPrefix(strings.TrimSpace(hexColor), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return 0, fmt.Errorf("rawgo-css: invalid hex color %q", hexColor)
	}
	r8, err := strconv.ParseUint(s[0:2], 16, 8)
	if err != nil {
		return 0, err
	}
	g8, err := strconv.ParseUint(s[2:4], 16, 8)
	if err != nil {
		return 0, err
	}
	b8, err := strconv.ParseUint(s[4:6], 16, 8)
	if err != nil {
		return 0, err
	}
	chanLum := func(v uint64) float64 {
		c := float64(v) / 255.0
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*chanLum(r8) + 0.7152*chanLum(g8) + 0.0722*chanLum(b8), nil
}

// VerifyDefaultTokenContrast audits all built-in light and dark semantic color pairings
// against WCAG AA minimums (4.5:1 for normal text, 3.0:1 for UI boundaries).
func VerifyDefaultTokenContrast() ([]ContrastAuditItem, error) {
	checks := []struct {
		mode   string
		fgName string
		fgHex  string
		bgName string
		bgHex  string
		min    float64
	}{
		// Light mode text pairs (>= 4.5:1)
		{"light", "--raw-text-light", "#0f172a", "--raw-bg-light", "#f8fafc", 4.5},
		{"light", "--raw-text-light", "#0f172a", "--raw-surface-light", "#ffffff", 4.5},
		{"light", "--raw-muted-light", "#475569", "--raw-bg-light", "#f8fafc", 4.5},
		{"light", "--raw-muted-light", "#475569", "--raw-surface-light", "#ffffff", 4.5},
		{"light", "--raw-primary-light", "#1d4ed8", "--raw-surface-light", "#ffffff", 4.5},
		{"light", "--raw-primary-contrast-light", "#ffffff", "--raw-primary-light", "#1d4ed8", 4.5},
		{"light", "--raw-danger-light", "#b91c1c", "--raw-danger-bg-light", "#fef2f2", 4.5},
		{"light", "--raw-success-light", "#15803d", "--raw-success-bg-light", "#f0fdf4", 4.5},
		{"light", "--raw-warning-light", "#92400e", "--raw-warning-bg-light", "#fffbeb", 4.5},
		{"light", "--raw-info-light", "#0369a1", "--raw-info-bg-light", "#f0f9ff", 4.5},
		// Light mode UI boundary (>= 3.0:1)
		{"light", "--raw-border-light", "#64748b", "--raw-surface-light", "#ffffff", 3.0},

		// Dark mode text pairs (>= 4.5:1)
		{"dark", "--raw-text-dark", "#f8fafc", "--raw-bg-dark", "#0b0f19", 4.5},
		{"dark", "--raw-text-dark", "#f8fafc", "--raw-surface-dark", "#111827", 4.5},
		{"dark", "--raw-muted-dark", "#cbd5e1", "--raw-bg-dark", "#0b0f19", 4.5},
		{"dark", "--raw-muted-dark", "#cbd5e1", "--raw-surface-dark", "#111827", 4.5},
		{"dark", "--raw-primary-dark", "#60a5fa", "--raw-surface-dark", "#111827", 4.5},
		{"dark", "--raw-primary-contrast-dark", "#090d16", "--raw-primary-dark", "#60a5fa", 4.5},
		{"dark", "--raw-danger-dark", "#f87171", "--raw-danger-bg-dark", "#3b1219", 4.5},
		{"dark", "--raw-success-dark", "#4ade80", "--raw-success-bg-dark", "#0d2e1b", 4.5},
		{"dark", "--raw-warning-dark", "#fbbf24", "--raw-warning-bg-dark", "#38240c", 4.5},
		{"dark", "--raw-info-dark", "#38bdf8", "--raw-info-bg-dark", "#0c273d", 4.5},
		// Dark mode UI boundary (>= 3.0:1)
		{"dark", "--raw-border-dark", "#64748b", "--raw-surface-dark", "#111827", 3.0},
	}

	out := make([]ContrastAuditItem, 0, len(checks))
	for _, c := range checks {
		ratio, err := ContrastRatio(c.fgHex, c.bgHex)
		if err != nil {
			return nil, err
		}
		out = append(out, ContrastAuditItem{
			Mode:           c.mode,
			ForegroundName: c.fgName,
			ForegroundHex:  c.fgHex,
			BackgroundName: c.bgName,
			BackgroundHex:  c.bgHex,
			Ratio:          ratio,
			MinRequired:    c.min,
			Passes:         ratio >= c.min,
		})
	}
	return out, nil
}
