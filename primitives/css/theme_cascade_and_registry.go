package css

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	// ThemeSchemaV1 identifies the portable RawGo Dual-Persona theme manifest format.
	ThemeSchemaV1 = "rawgo-theme.v1"

	MaxThemeZipArchiveBytes     = 8 << 20 // 8 MiB compressed archive cap
	MaxThemeZipEntries          = 256
	MaxThemeSingleFileBytes     = 1 << 20 // 1 MiB single file cap
	MaxThemeDecompressedBytes   = 8 << 20 // 8 MiB cumulative stream cap
	MaxThemeInheritanceDepth    = 4
	MaxRetainedThemeRevisions   = 32
	MaxSanitizedStylesheetBytes = 256 << 10 // 256 KiB custom CSS cap
)

var (
	ErrUnsafeStylesheet  = errors.New("rawgo-css: unsafe or disallowed stylesheet construct")
	ErrInvalidThemePack  = errors.New("rawgo-css: invalid or unsafe theme package")
	ErrThemeNotFound     = errors.New("rawgo-css: theme not found")
	ErrThemeCycle        = errors.New("rawgo-css: cyclic or excessive parent theme inheritance")
	ErrThemeRevisionMiss = errors.New("rawgo-css: theme revision not found")
)

var deterministicZipEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// DecodeCSSEscapes decodes CSS Syntax Level 3 backslash escape sequences (\XXXXXX + optional
// single whitespace, or \<char>) into plain UTF-8 so security scanners cannot be bypassed
// via obfuscations like u\72l(...) or @\69mport.
func DecodeCSSEscapes(input string) string {
	if !strings.ContainsRune(input, '\\') {
		return input
	}
	var sb strings.Builder
	sb.Grow(len(input))
	for i := 0; i < len(input); {
		if input[i] != '\\' {
			sb.WriteByte(input[i])
			i++
			continue
		}
		i++ // consume '\'
		if i >= len(input) {
			sb.WriteRune('\uFFFD')
			break
		}
		// Line continuation (\ + newline)
		if input[i] == '\n' {
			i++
			continue
		}
		if input[i] == '\r' {
			i++
			if i < len(input) && input[i] == '\n' {
				i++
			}
			continue
		}
		if isHexDigitByte(input[i]) {
			start := i
			for i < len(input) && (i-start) < 6 && isHexDigitByte(input[i]) {
				i++
			}
			val, err := strconv.ParseUint(input[start:i], 16, 32)
			// Per CSS Syntax Level 3 §4.3.7, consume one optional trailing whitespace after hex escape
			if i < len(input) {
				switch input[i] {
				case ' ', '\t', '\n':
					i++
				case '\r':
					i++
					if i < len(input) && input[i] == '\n' {
						i++
					}
				}
			}
			if err != nil || val == 0 || val > 0x10FFFF || (val >= 0xD800 && val <= 0xDFFF) {
				sb.WriteRune('\uFFFD')
			} else {
				sb.WriteRune(rune(val))
			}
			continue
		}
		r, width := utf8.DecodeRuneInString(input[i:])
		sb.WriteRune(r)
		i += width
	}
	return sb.String()
}

func isHexDigitByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func stripCSSCommentsForScan(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			i += end + 4
			continue
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

// SanitizeStylesheetCSS validates and sanitizes an untrusted theme or Customizer stylesheet.
// It enforces balanced lexical delimiters, decodes CSS hex backslash escapes before scanning,
// blocks external/script/data resource loads (@import, url(), image-set(), expression(),
// -moz-binding, behavior:, javascript:, vbscript:, HTML breakouts), and permits modern native
// CSS (@layer, @container, @media, @supports, @scope, light-dark(), color-mix(), oklch(), clamp()).
func SanitizeStylesheetCSS(input string) (string, error) {
	if len(input) > MaxSanitizedStylesheetBytes {
		return "", fmt.Errorf("%w: exceeds %d bytes", ErrInputTooLarge, MaxSanitizedStylesheetBytes)
	}
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c == 0 || (c < 0x20 && c != '\t' && c != '\n' && c != '\r') || c == 0x7f {
			return "", fmt.Errorf("%w: contains disallowed control byte 0x%02x", ErrUnsafeStylesheet, c)
		}
	}
	rawLower := strings.ToLower(input)
	for _, htmlBreakout := range []string{"</style", "<script", "<!--", "-->"} {
		if strings.Contains(rawLower, htmlBreakout) {
			return "", fmt.Errorf("%w: contains HTML breakout sequence %q", ErrUnsafeStylesheet, htmlBreakout)
		}
	}
	if err := ValidateCSS(input); err != nil {
		return "", err
	}

	// Strip comments first, then decode CSS backslash escapes so tricks like u/**/rl( or u\72l( are caught.
	decoded := strings.ToLower(DecodeCSSEscapes(stripCSSCommentsForScan(input)))
	// Collapse ASCII whitespace around '(' or ':' only where needed via normalized token scan
	compact := collapseWhitespaceBeforeParenOrColon(decoded)

	forbiddenConstructs := []string{
		"@import",
		"@charset",
		"@namespace",
		"url(",
		"image-set(",
		"-webkit-image-set(",
		"expression(",
		"-moz-binding:",
		"behavior:",
		"javascript:",
		"vbscript:",
		"data:",
		"</style",
		"<script",
	}
	for _, bad := range forbiddenConstructs {
		if strings.Contains(compact, bad) {
			return "", fmt.Errorf("%w: contains forbidden construct %q", ErrUnsafeStylesheet, bad)
		}
	}
	return strings.TrimSpace(input), nil
}

func collapseWhitespaceBeforeParenOrColon(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			j := i
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
				j++
			}
			if j < len(s) && (s[j] == '(' || s[j] == ':') {
				i = j - 1
				continue
			}
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// ParseCSSColorRGB parses #RGB, #RGBA, #RRGGBB, #RRGGBBAA, rgb(...), and hsl(...) into 8-bit sRGB channels.
func ParseCSSColorRGB(colorStr string) (uint8, uint8, uint8, error) {
	trimmed := strings.TrimSpace(colorStr)
	if trimmed == "" {
		return 0, 0, 0, errors.New("rawgo-css: empty color value")
	}
	if strings.HasPrefix(trimmed, "#") {
		s := trimmed[1:]
		switch len(s) {
		case 3, 4:
			s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
		case 6:
		case 8:
			s = s[:6]
		default:
			return 0, 0, 0, fmt.Errorf("rawgo-css: invalid hex color %q", colorStr)
		}
		r8, err := strconv.ParseUint(s[0:2], 16, 8)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("rawgo-css: invalid hex color %q", colorStr)
		}
		g8, err := strconv.ParseUint(s[2:4], 16, 8)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("rawgo-css: invalid hex color %q", colorStr)
		}
		b8, err := strconv.ParseUint(s[4:6], 16, 8)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("rawgo-css: invalid hex color %q", colorStr)
		}
		return uint8(r8), uint8(g8), uint8(b8), nil
	}

	lower := strings.ToLower(trimmed)
	if (strings.HasPrefix(lower, "rgb(") || strings.HasPrefix(lower, "rgba(")) && strings.HasSuffix(lower, ")") {
		inner := lower[strings.IndexByte(lower, '(')+1 : len(lower)-1]
		if slash := strings.IndexByte(inner, '/'); slash >= 0 {
			inner = inner[:slash]
		}
		parts := splitCSSFuncArgs(inner)
		if len(parts) < 3 {
			return 0, 0, 0, fmt.Errorf("rawgo-css: invalid rgb() color %q", colorStr)
		}
		r, err := parseRGBChannel(parts[0])
		if err != nil {
			return 0, 0, 0, err
		}
		g, err := parseRGBChannel(parts[1])
		if err != nil {
			return 0, 0, 0, err
		}
		b, err := parseRGBChannel(parts[2])
		if err != nil {
			return 0, 0, 0, err
		}
		return r, g, b, nil
	}

	if (strings.HasPrefix(lower, "hsl(") || strings.HasPrefix(lower, "hsla(")) && strings.HasSuffix(lower, ")") {
		inner := lower[strings.IndexByte(lower, '(')+1 : len(lower)-1]
		if slash := strings.IndexByte(inner, '/'); slash >= 0 {
			inner = inner[:slash]
		}
		parts := splitCSSFuncArgs(inner)
		if len(parts) < 3 {
			return 0, 0, 0, fmt.Errorf("rawgo-css: invalid hsl() color %q", colorStr)
		}
		hDeg, err := parseHueDegrees(parts[0])
		if err != nil {
			return 0, 0, 0, err
		}
		sat, err := parseUnitPercent(parts[1])
		if err != nil {
			return 0, 0, 0, err
		}
		lig, err := parseUnitPercent(parts[2])
		if err != nil {
			return 0, 0, 0, err
		}
		r, g, b := hslToSRGB(hDeg, sat, lig)
		return r, g, b, nil
	}

	if r, g, b, matched, err := parseOklchOrOklabSRGB(lower); matched {
		if err != nil {
			return 0, 0, 0, err
		}
		return r, g, b, nil
	}

	return 0, 0, 0, fmt.Errorf("rawgo-css: unsupported color format %q", colorStr)
}

func splitCSSFuncArgs(inner string) []string {
	cleaned := strings.ReplaceAll(inner, ",", " ")
	return strings.Fields(cleaned)
}

func parseRGBChannel(tok string) (uint8, error) {
	if strings.HasSuffix(tok, "%") {
		pct, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
		if err != nil {
			return 0, err
		}
		pct = math.Max(0, math.Min(100, pct))
		return uint8(math.Round((pct / 100.0) * 255.0)), nil
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0, err
	}
	v = math.Max(0, math.Min(255, v))
	return uint8(math.Round(v)), nil
}

func parseHueDegrees(tok string) (float64, error) {
	mult := 1.0
	switch {
	case strings.HasSuffix(tok, "deg"):
		tok = strings.TrimSuffix(tok, "deg")
	case strings.HasSuffix(tok, "turn"):
		tok = strings.TrimSuffix(tok, "turn")
		mult = 360.0
	case strings.HasSuffix(tok, "rad"):
		tok = strings.TrimSuffix(tok, "rad")
		mult = 180.0 / math.Pi
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0, err
	}
	deg := math.Mod(v*mult, 360.0)
	if deg < 0 {
		deg += 360.0
	}
	return deg, nil
}

func parseUnitPercent(tok string) (float64, error) {
	if !strings.HasSuffix(tok, "%") {
		return 0, fmt.Errorf("rawgo-css: expected percentage in %q", tok)
	}
	v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
	if err != nil {
		return 0, err
	}
	return math.Max(0, math.Min(100, v)) / 100.0, nil
}

func hslToSRGB(h, s, l float64) (uint8, uint8, uint8) {
	c := (1.0 - math.Abs(2.0*l-1.0)) * s
	x := c * (1.0 - math.Abs(math.Mod(h/60.0, 2.0)-1.0))
	m := l - c/2.0
	var r1, g1, b1 float64
	switch {
	case h < 60:
		r1, g1, b1 = c, x, 0
	case h < 120:
		r1, g1, b1 = x, c, 0
	case h < 180:
		r1, g1, b1 = 0, c, x
	case h < 240:
		r1, g1, b1 = 0, x, c
	case h < 300:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	toByte := func(v float64) uint8 {
		clamped := math.Max(0, math.Min(1, v+m))
		return uint8(math.Round(clamped * 255.0))
	}
	return toByte(r1), toByte(g1), toByte(b1)
}

// AuditThemeContrast evaluates a ThemeConfig's light and dark color tokens (merged over built-in
// defaults) against WCAG 2.1 AA thresholds (4.5:1 normal text, 3.0:1 UI component boundaries).
func AuditThemeContrast(cfg ThemeConfig) ([]ContrastAuditItem, bool) {
	lightDefaults := map[string]string{
		"--raw-bg":               "#f8fafc",
		"--raw-surface":          "#ffffff",
		"--raw-text":             "#0f172a",
		"--raw-muted":            "#475569",
		"--raw-primary":          "#1d4ed8",
		"--raw-primary-contrast": "#ffffff",
		"--raw-border":           "#64748b",
	}
	darkDefaults := map[string]string{
		"--raw-bg":               "#0b0f19",
		"--raw-surface":          "#111827",
		"--raw-text":             "#f8fafc",
		"--raw-muted":            "#cbd5e1",
		"--raw-primary":          "#60a5fa",
		"--raw-primary-contrast": "#090d16",
		"--raw-border":           "#64748b",
	}
	resolveMode := func(defaults, overrides map[string]string, suffix string) map[string]string {
		out := make(map[string]string, len(defaults))
		for k, v := range defaults {
			out[k] = v
		}
		for k, v := range overrides {
			base := strings.TrimSuffix(strings.TrimSpace(k), suffix)
			out[base] = strings.TrimSpace(v)
		}
		return out
	}
	light := resolveMode(lightDefaults, cfg.LightTokens, "-light")
	dark := resolveMode(darkDefaults, cfg.DarkTokens, "-dark")

	type pairSpec struct {
		mode string
		m    map[string]string
		fg   string
		bg   string
		min  float64
	}
	pairs := []pairSpec{
		{"light", light, "--raw-text", "--raw-bg", 4.5},
		{"light", light, "--raw-text", "--raw-surface", 4.5},
		{"light", light, "--raw-muted", "--raw-surface", 4.5},
		{"light", light, "--raw-primary-contrast", "--raw-primary", 4.5},
		{"light", light, "--raw-border", "--raw-surface", 3.0},
		{"dark", dark, "--raw-text", "--raw-bg", 4.5},
		{"dark", dark, "--raw-text", "--raw-surface", 4.5},
		{"dark", dark, "--raw-muted", "--raw-surface", 4.5},
		{"dark", dark, "--raw-primary-contrast", "--raw-primary", 4.5},
		{"dark", dark, "--raw-border", "--raw-surface", 3.0},
	}

	items := make([]ContrastAuditItem, 0, len(pairs))
	allPass := true
	for _, p := range pairs {
		fgCol := p.m[p.fg]
		bgCol := p.m[p.bg]
		ratio, err := ContrastRatio(fgCol, bgCol)
		if err != nil {
			// Dynamic CSS expression (e.g. var() or color-mix()): record explicit manual_review item without false hard failure
			items = append(items, ContrastAuditItem{
				Mode:           p.mode,
				ForegroundName: p.fg + "-" + p.mode,
				ForegroundHex:  fgCol,
				BackgroundName: p.bg + "-" + p.mode,
				BackgroundHex:  bgCol,
				Ratio:          0,
				MinRequired:    p.min,
				Passes:         true,
				ManualReview:   true,
			})
			continue
		}
		pass := ratio >= p.min
		if !pass {
			allPass = false
		}
		items = append(items, ContrastAuditItem{
			Mode:           p.mode,
			ForegroundName: p.fg + "-" + p.mode,
			ForegroundHex:  fgCol,
			BackgroundName: p.bg + "-" + p.mode,
			BackgroundHex:  bgCol,
			Ratio:          ratio,
			MinRequired:    p.min,
			Passes:         pass,
		})
	}
	return items, allPass
}

// stringsTrimHelper avoids method typo above
func init() {}

// ThemeTokenSet groups shared, light, and dark CSS custom property maps in theme.json.
type ThemeTokenSet struct {
	Shared map[string]string `json:"shared,omitempty"`
	Light  map[string]string `json:"light,omitempty"`
	Dark   map[string]string `json:"dark,omitempty"`
}

// ThemeRawGoMeta holds RawGo-extended metadata inside theme.json while remaining 100%
// compatible with WordPress v3 theme.json settings/styles blocks.
type ThemeRawGoMeta struct {
	Schema       string        `json:"schema"`
	ID           string        `json:"id"`
	Title        string        `json:"title,omitempty"`
	Description  string        `json:"description,omitempty"`
	ThemeVersion string        `json:"version,omitempty"`
	Author       string        `json:"author,omitempty"`
	Parent       string        `json:"parent,omitempty"`
	PaletteTone  string        `json:"palette_tone,omitempty"`
	Tags         []string      `json:"tags,omitempty"`
	Tokens       ThemeTokenSet `json:"tokens,omitempty"`
}

// WPColorPaletteItem mirrors a WordPress v3 theme.json color palette entry.
type WPColorPaletteItem struct {
	Slug  string `json:"slug"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// WPFontFamilyItem mirrors a WordPress v3 theme.json typography fontFamily entry.
type WPFontFamilyItem struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	FontFamily string `json:"fontFamily"`
}

// ThemeManifest represents the canonical portable theme.json contract understood identically
// by primitives/css, primitives/admin, mvc, and the rawgo CLI.
type ThemeManifest struct {
	Schema   string         `json:"$schema,omitempty"`
	Version  int            `json:"version"`
	RawGo    ThemeRawGoMeta `json:"$rawgo,omitempty"`
	Settings struct {
		Layout struct {
			ContentSize string `json:"contentSize,omitempty"`
			WideSize    string `json:"wideSize,omitempty"`
		} `json:"layout,omitempty"`
		Color struct {
			Palette []WPColorPaletteItem `json:"palette,omitempty"`
		} `json:"color,omitempty"`
		Typography struct {
			FontFamilies []WPFontFamilyItem `json:"fontFamilies,omitempty"`
		} `json:"typography,omitempty"`
	} `json:"settings,omitempty"`
	Styles struct {
		Color struct {
			Background string `json:"background,omitempty"`
			Text       string `json:"text,omitempty"`
		} `json:"color,omitempty"`
		Typography struct {
			FontSize   string `json:"fontSize,omitempty"`
			LineHeight string `json:"lineHeight,omitempty"`
		} `json:"typography,omitempty"`
	} `json:"styles,omitempty"`
}

// Clone returns a deep copy of the ThemeManifest.
func (m ThemeManifest) Clone() ThemeManifest {
	cp := m
	cp.RawGo.Tags = append([]string(nil), m.RawGo.Tags...)
	cp.RawGo.Tokens = ThemeTokenSet{
		Shared: cloneStringMap(m.RawGo.Tokens.Shared),
		Light:  cloneStringMap(m.RawGo.Tokens.Light),
		Dark:   cloneStringMap(m.RawGo.Tokens.Dark),
	}
	cp.Settings.Color.Palette = append([]WPColorPaletteItem(nil), m.Settings.Color.Palette...)
	cp.Settings.Typography.FontFamilies = append([]WPFontFamilyItem(nil), m.Settings.Typography.FontFamilies...)
	return cp
}

// ParseThemeManifest parses a theme.json payload (WordPress v3 and/or $rawgo v1) and normalizes
// WP presets into canonical --raw-* tokens when not already populated.
func ParseThemeManifest(raw []byte) (ThemeManifest, error) {
	if len(raw) > MaxThemeSingleFileBytes {
		return ThemeManifest{}, fmt.Errorf("%w: theme.json exceeds %d bytes", ErrInvalidThemePack, MaxThemeSingleFileBytes)
	}
	var m ThemeManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return ThemeManifest{}, fmt.Errorf("%w: parse theme.json: %v", ErrInvalidThemePack, err)
	}
	m.NormalizeAndSync()
	if err := m.ValidateTokens(); err != nil {
		return ThemeManifest{}, err
	}
	return m, nil
}

// NormalizeAndSync bidirectionally synchronizes WordPress v3 settings/styles and $rawgo.tokens
// so both non-technical WP theme imports and developer --raw-* manifests remain consistent.
func (m *ThemeManifest) NormalizeAndSync() {
	if m.Schema == "" {
		m.Schema = "https://schemas.wp.org/trunk/theme.json"
	}
	if m.Version == 0 {
		m.Version = 3
	}
	if m.RawGo.Schema == "" {
		m.RawGo.Schema = ThemeSchemaV1
	}
	if m.RawGo.Tokens.Shared == nil {
		m.RawGo.Tokens.Shared = make(map[string]string)
	}
	if m.RawGo.Tokens.Light == nil {
		m.RawGo.Tokens.Light = make(map[string]string)
	}
	if m.RawGo.Tokens.Dark == nil {
		m.RawGo.Tokens.Dark = make(map[string]string)
	}

	isDarkTone := strings.EqualFold(strings.TrimSpace(m.RawGo.PaletteTone), "dark")
	targetPaletteMap := m.RawGo.Tokens.Light
	if isDarkTone {
		targetPaletteMap = m.RawGo.Tokens.Dark
	}

	// Import WP v3 settings/styles into --raw-* tokens when missing
	wpColorToRaw := map[string]string{
		"base":          "--raw-bg",
		"background":    "--raw-bg",
		"surface":       "--raw-surface",
		"contrast":      "--raw-text",
		"foreground":    "--raw-text",
		"muted":         "--raw-muted",
		"primary":       "--raw-primary",
		"primary-hover": "--raw-primary-hover",
		"border":        "--raw-border",
	}
	for _, p := range m.Settings.Color.Palette {
		if rawKey, ok := wpColorToRaw[strings.ToLower(strings.TrimSpace(p.Slug))]; ok && strings.TrimSpace(p.Color) != "" {
			if _, exists := targetPaletteMap[rawKey]; !exists {
				targetPaletteMap[rawKey] = strings.TrimSpace(p.Color)
			}
		}
	}
	if bg := strings.TrimSpace(m.Styles.Color.Background); bg != "" && !strings.HasPrefix(bg, "var(") {
		if _, exists := targetPaletteMap["--raw-bg"]; !exists {
			targetPaletteMap["--raw-bg"] = bg
		}
	}
	if fg := strings.TrimSpace(m.Styles.Color.Text); fg != "" && !strings.HasPrefix(fg, "var(") {
		if _, exists := targetPaletteMap["--raw-text"]; !exists {
			targetPaletteMap["--raw-text"] = fg
		}
	}
	for _, ff := range m.Settings.Typography.FontFamilies {
		val := strings.TrimSpace(ff.FontFamily)
		if val == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(ff.Slug)) {
		case "body", "sans":
			if _, ok := m.RawGo.Tokens.Shared["--raw-font-sans"]; !ok {
				m.RawGo.Tokens.Shared["--raw-font-sans"] = val
			}
		case "heading", "display":
			if _, ok := m.RawGo.Tokens.Shared["--raw-font-heading"]; !ok {
				m.RawGo.Tokens.Shared["--raw-font-heading"] = val
			}
		case "mono", "monospace":
			if _, ok := m.RawGo.Tokens.Shared["--raw-font-mono"]; !ok {
				m.RawGo.Tokens.Shared["--raw-font-mono"] = val
			}
		}
	}
	if cs := strings.TrimSpace(m.Settings.Layout.ContentSize); cs != "" {
		if _, ok := m.RawGo.Tokens.Shared["--raw-container-md"]; !ok {
			m.RawGo.Tokens.Shared["--raw-container-md"] = cs
		}
	}
	if ws := strings.TrimSpace(m.Settings.Layout.WideSize); ws != "" {
		if _, ok := m.RawGo.Tokens.Shared["--raw-container-xl"]; !ok {
			m.RawGo.Tokens.Shared["--raw-container-xl"] = ws
		}
	}
	if fsVal := strings.TrimSpace(m.Styles.Typography.FontSize); fsVal != "" {
		if _, ok := m.RawGo.Tokens.Shared["--raw-text-base"]; !ok {
			m.RawGo.Tokens.Shared["--raw-text-base"] = fsVal
		}
	}
	if lhVal := strings.TrimSpace(m.Styles.Typography.LineHeight); lhVal != "" {
		if _, ok := m.RawGo.Tokens.Shared["--raw-leading-normal"]; !ok {
			m.RawGo.Tokens.Shared["--raw-leading-normal"] = lhVal
		}
	}

	// Sync --raw-* tokens back into WP v3 settings/styles so exported theme.json works in WP/Admin too
	if m.Settings.Layout.ContentSize == "" {
		m.Settings.Layout.ContentSize = m.RawGo.Tokens.Shared["--raw-container-md"]
	}
	if m.Settings.Layout.WideSize == "" {
		m.Settings.Layout.WideSize = m.RawGo.Tokens.Shared["--raw-container-xl"]
	}
	if m.Styles.Typography.FontSize == "" {
		m.Styles.Typography.FontSize = m.RawGo.Tokens.Shared["--raw-text-base"]
	}
	if m.Styles.Typography.LineHeight == "" {
		m.Styles.Typography.LineHeight = m.RawGo.Tokens.Shared["--raw-leading-normal"]
	}
	if len(m.Settings.Color.Palette) == 0 && len(targetPaletteMap) > 0 {
		orderedSlugs := []struct {
			slug string
			name string
			key  string
		}{
			{"base", "Base", "--raw-bg"},
			{"surface", "Surface", "--raw-surface"},
			{"contrast", "Contrast", "--raw-text"},
			{"muted", "Muted", "--raw-muted"},
			{"primary", "Primary", "--raw-primary"},
			{"primary-hover", "Primary Hover", "--raw-primary-hover"},
			{"border", "Border", "--raw-border"},
		}
		for _, item := range orderedSlugs {
			if col := strings.TrimSpace(targetPaletteMap[item.key]); col != "" {
				m.Settings.Color.Palette = append(m.Settings.Color.Palette, WPColorPaletteItem{
					Slug:  item.slug,
					Name:  item.name,
					Color: col,
				})
			}
		}
	}
}

// ValidateTokens verifies every shared/light/dark custom property name and value in the manifest.
func (m ThemeManifest) ValidateTokens() error {
	checkMap := func(src map[string]string, suffix string) error {
		for k, v := range src {
			cleanKey := strings.TrimSpace(k)
			if suffix != "" && strings.HasPrefix(cleanKey, "--raw-") && !strings.HasSuffix(cleanKey, "-light") && !strings.HasSuffix(cleanKey, "-dark") {
				cleanKey += suffix
			}
			if err := ValidateTokenName(cleanKey); err != nil {
				return err
			}
			if err := ValidateTokenValue(v); err != nil {
				return fmt.Errorf("%s: %w", cleanKey, err)
			}
		}
		return nil
	}
	if err := checkMap(m.RawGo.Tokens.Shared, ""); err != nil {
		return err
	}
	if err := checkMap(m.RawGo.Tokens.Light, "-light"); err != nil {
		return err
	}
	return checkMap(m.RawGo.Tokens.Dark, "-dark")
}

// MarshalDeterministicJSON serializes the manifest with normalized fields and 2-space indentation.
func (m ThemeManifest) MarshalDeterministicJSON() ([]byte, error) {
	cp := m.Clone()
	cp.NormalizeAndSync()
	if err := cp.ValidateTokens(); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// ThemePackage represents a complete, self-contained theme loaded from embed.FS, disk, or .zip.
type ThemePackage struct {
	Manifest  ThemeManifest
	StyleCSS  string
	Templates map[string]string // e.g. "index.html", "layout.blade.html"
	Parts     map[string]string // e.g. "header.html", "footer.html"
	Patterns  map[string]string // e.g. "hero.json"
	Assets    map[string][]byte // e.g. "logo.svg"
}

// Clone returns a deep copy of the ThemePackage.
func (tp *ThemePackage) Clone() *ThemePackage {
	if tp == nil {
		return nil
	}
	out := &ThemePackage{
		Manifest:  tp.Manifest.Clone(),
		StyleCSS:  tp.StyleCSS,
		Templates: cloneStringMap(tp.Templates),
		Parts:     cloneStringMap(tp.Parts),
		Patterns:  cloneStringMap(tp.Patterns),
		Assets:    make(map[string][]byte, len(tp.Assets)),
	}
	for k, v := range tp.Assets {
		out.Assets[k] = append([]byte(nil), v...)
	}
	return out
}

// ParseWPStyleHeader extracts standard WordPress style.css header comment fields
// (Theme Name, Template -> Parent, Version, Author, Description) into Manifest.$rawgo when unset.
func ParseWPStyleHeader(styleCSS string) map[string]string {
	meta := make(map[string]string)
	start := strings.Index(styleCSS, "/*")
	if start < 0 {
		return meta
	}
	end := strings.Index(styleCSS[start+2:], "*/")
	if end < 0 {
		return meta
	}
	block := styleCSS[start+2 : start+2+end]
	for _, line := range strings.Split(block, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
		val := strings.TrimSpace(trimmed[colon+1:])
		if val != "" {
			meta[key] = val
		}
	}
	return meta
}

func slugifyThemeIdent(raw string) string {
	var sb strings.Builder
	prevHyphen := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			prevHyphen = false
		} else if !prevHyphen && sb.Len() > 0 {
			sb.WriteByte('-')
			prevHyphen = true
		}
	}
	return strings.Trim(sb.String(), "-")
}

// LoadThemeFS loads and validates a ThemePackage from any io/fs.FS (including embed.FS).
func LoadThemeFS(fsys fs.FS) (*ThemePackage, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: nil fs.FS", ErrInvalidThemePack)
	}
	pkg := &ThemePackage{
		Templates: make(map[string]string),
		Parts:     make(map[string]string),
		Patterns:  make(map[string]string),
		Assets:    make(map[string][]byte),
	}
	var totalBytes int64
	var entryCount int

	err := fs.WalkDir(fsys, ".", func(relPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if relPath == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink entry %q denied", ErrInvalidThemePack, relPath)
		}
		if d.IsDir() {
			base := path.Base(relPath)
			if strings.HasPrefix(base, ".") && base != "." {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(path.Base(relPath), ".") || strings.HasSuffix(relPath, ".go") {
			return nil
		}
		entryCount++
		if entryCount > MaxThemeZipEntries {
			return fmt.Errorf("%w: exceeds %d files", ErrInvalidThemePack, MaxThemeZipEntries)
		}
		f, err := fsys.Open(relPath)
		if err != nil {
			return err
		}
		data, readErr := readBoundedBytes(f, MaxThemeSingleFileBytes)
		_ = f.Close()
		if readErr != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidThemePack, relPath, readErr)
		}
		totalBytes += int64(len(data))
		if totalBytes > MaxThemeDecompressedBytes {
			return fmt.Errorf("%w: exceeds %d total bytes", ErrInvalidThemePack, MaxThemeDecompressedBytes)
		}
		return ingestThemeFile(pkg, relPath, data)
	})
	if err != nil {
		return nil, err
	}
	return finalizeLoadedThemePackage(pkg)
}

// LoadThemeDir loads and validates a ThemePackage from an OS directory, rejecting symlinks.
func LoadThemeDir(dir string) (*ThemePackage, error) {
	absDir, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidThemePack, err)
	}
	info, err := os.Stat(absDir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: theme directory %q not found", ErrInvalidThemePack, dir)
	}
	pkg, err := LoadThemeFS(os.DirFS(absDir))
	if err != nil {
		return nil, err
	}
	if pkg.Manifest.RawGo.ID == "" {
		pkg.Manifest.RawGo.ID = slugifyThemeIdent(filepath.Base(absDir))
	}
	return pkg, nil
}

// LoadThemeZip safely extracts and validates a ThemePackage from a .zip byte slice,
// enforcing zip-slip path checks, symlink rejection, per-file stream caps, and cumulative
// zip-bomb stream read limits (never trusting zip header UncompressedSize64).
func LoadThemeZip(raw []byte) (*ThemePackage, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty zip archive", ErrInvalidThemePack)
	}
	if len(raw) > MaxThemeZipArchiveBytes {
		return nil, fmt.Errorf("%w: zip archive exceeds %d bytes", ErrInvalidThemePack, MaxThemeZipArchiveBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid zip archive: %v", ErrInvalidThemePack, err)
	}
	if len(zr.File) > MaxThemeZipEntries {
		return nil, fmt.Errorf("%w: zip archive exceeds %d entries", ErrInvalidThemePack, MaxThemeZipEntries)
	}

	// Normalize optional common single top-level folder (e.g. "my-theme/theme.json" -> "theme.json")
	normalizedPaths := make([]string, 0, len(zr.File))
	for _, zf := range zr.File {
		rel, err := sanitizeZipEntryPath(zf.Name)
		if err != nil {
			return nil, err
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink entry %q denied in zip", ErrInvalidThemePack, zf.Name)
		}
		if zf.FileInfo().IsDir() || rel == "" {
			normalizedPaths = append(normalizedPaths, "")
			continue
		}
		normalizedPaths = append(normalizedPaths, rel)
	}
	commonRoot := detectCommonZipRootDir(normalizedPaths)

	pkg := &ThemePackage{
		Templates: make(map[string]string),
		Parts:     make(map[string]string),
		Patterns:  make(map[string]string),
		Assets:    make(map[string][]byte),
	}
	var totalBytes int64
	for idx, zf := range zr.File {
		rel := normalizedPaths[idx]
		if rel == "" {
			continue
		}
		if commonRoot != "" && strings.HasPrefix(rel, commonRoot+"/") {
			rel = strings.TrimPrefix(rel, commonRoot+"/")
		}
		if strings.HasPrefix(path.Base(rel), ".") || strings.Contains(rel, "/__MACOSX") || strings.HasPrefix(rel, "__MACOSX/") {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: open %q: %v", ErrInvalidThemePack, rel, err)
		}
		remainingBudget := int64(MaxThemeDecompressedBytes) - totalBytes
		fileCap := int64(MaxThemeSingleFileBytes)
		if remainingBudget < fileCap {
			fileCap = remainingBudget
		}
		data, readErr := readBoundedBytes(rc, fileCap)
		_ = rc.Close()
		if readErr != nil {
			return nil, fmt.Errorf("%w: %q exceeds size/decompression budget: %v", ErrInvalidThemePack, rel, readErr)
		}
		totalBytes += int64(len(data))
		if err := ingestThemeFile(pkg, rel, data); err != nil {
			return nil, err
		}
	}
	if pkg.Manifest.RawGo.ID == "" && commonRoot != "" {
		pkg.Manifest.RawGo.ID = slugifyThemeIdent(commonRoot)
	}
	return finalizeLoadedThemePackage(pkg)
}

func sanitizeZipEntryPath(rawName string) (string, error) {
	if strings.ContainsRune(rawName, 0) || strings.ContainsRune(rawName, '\\') {
		return "", fmt.Errorf("%w: unsafe path separator or null byte in %q", ErrInvalidThemePack, rawName)
	}
	trimmed := strings.TrimSpace(rawName)
	if strings.HasPrefix(trimmed, "/") || (len(trimmed) >= 2 && trimmed[1] == ':') {
		return "", fmt.Errorf("%w: absolute or drive-qualified path %q denied", ErrInvalidThemePack, rawName)
	}
	trimmed = strings.TrimSuffix(trimmed, "/")
	if trimmed == "" {
		return "", nil
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: path traversal segment in %q", ErrInvalidThemePack, rawName)
		}
	}
	clean := path.Clean(trimmed)
	if clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", fmt.Errorf("%w: path traversal in %q", ErrInvalidThemePack, rawName)
	}
	return clean, nil
}

func detectCommonZipRootDir(paths []string) string {
	var root string
	for _, p := range paths {
		if p == "" || strings.HasPrefix(p, "__MACOSX/") {
			continue
		}
		slash := strings.IndexByte(p, '/')
		if slash <= 0 {
			return ""
		}
		first := p[:slash]
		if first == "templates" || first == "layouts" || first == "parts" || first == "patterns" || first == "assets" || first == "components" {
			return ""
		}
		if root == "" {
			root = first
		} else if root != first {
			return ""
		}
	}
	return root
}

func readBoundedBytes(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, ErrInputTooLarge
	}
	lr := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("exceeds limit of %d bytes", maxBytes)
	}
	return data, nil
}

func ingestThemeFile(pkg *ThemePackage, relPath string, data []byte) error {
	switch {
	case relPath == "theme.json":
		m, err := ParseThemeManifest(data)
		if err != nil {
			return err
		}
		pkg.Manifest = m
	case relPath == "style.css":
		sanitized, err := SanitizeThemePackageCSS(string(data))
		if err != nil {
			return fmt.Errorf("style.css: %w", err)
		}
		pkg.StyleCSS = sanitized
	case strings.HasPrefix(relPath, "templates/") || strings.HasPrefix(relPath, "layouts/") || strings.HasPrefix(relPath, "components/"):
		pkg.Templates[relPath] = string(data)
	case strings.HasPrefix(relPath, "parts/") || strings.HasPrefix(relPath, "partials/"):
		sub := strings.TrimPrefix(strings.TrimPrefix(relPath, "parts/"), "partials/")
		pkg.Parts[sub] = string(data)
	case strings.HasPrefix(relPath, "patterns/") && strings.HasSuffix(relPath, ".json"):
		sub := strings.TrimPrefix(relPath, "patterns/")
		pkg.Patterns[sub] = string(data)
	case strings.HasPrefix(relPath, "assets/"):
		sub := strings.TrimPrefix(relPath, "assets/")
		if err := ValidateThemeAssetBytes(sub, data); err != nil {
			return err
		}
		pkg.Assets[sub] = append([]byte(nil), data...)
	}
	return nil
}

func finalizeLoadedThemePackage(pkg *ThemePackage) (*ThemePackage, error) {
	if pkg.StyleCSS != "" {
		hdr := ParseWPStyleHeader(pkg.StyleCSS)
		if pkg.Manifest.RawGo.Title == "" && hdr["theme name"] != "" {
			pkg.Manifest.RawGo.Title = hdr["theme name"]
		}
		if pkg.Manifest.RawGo.ID == "" && hdr["text domain"] != "" {
			pkg.Manifest.RawGo.ID = slugifyThemeIdent(hdr["text domain"])
		}
		if pkg.Manifest.RawGo.ID == "" && pkg.Manifest.RawGo.Title != "" {
			pkg.Manifest.RawGo.ID = slugifyThemeIdent(pkg.Manifest.RawGo.Title)
		}
		if pkg.Manifest.RawGo.Parent == "" && hdr["template"] != "" {
			pkg.Manifest.RawGo.Parent = slugifyThemeIdent(hdr["template"])
		}
		if pkg.Manifest.RawGo.ThemeVersion == "" && hdr["version"] != "" {
			pkg.Manifest.RawGo.ThemeVersion = hdr["version"]
		}
		if pkg.Manifest.RawGo.Author == "" && hdr["author"] != "" {
			pkg.Manifest.RawGo.Author = hdr["author"]
		}
		if pkg.Manifest.RawGo.Description == "" && hdr["description"] != "" {
			pkg.Manifest.RawGo.Description = hdr["description"]
		}
	}
	pkg.Manifest.NormalizeAndSync()
	if err := pkg.Manifest.ValidateTokens(); err != nil {
		return nil, err
	}
	if pkg.Manifest.RawGo.ID == "" {
		pkg.Manifest.RawGo.ID = "custom-theme"
	}
	if pkg.Manifest.RawGo.Title == "" {
		pkg.Manifest.RawGo.Title = pkg.Manifest.RawGo.ID
	}
	return pkg, nil
}

// ExportThemeJSON serializes the package's normalized theme.json deterministically.
func (tp *ThemePackage) ExportThemeJSON() ([]byte, error) {
	if tp == nil {
		return nil, ErrInvalidThemePack
	}
	return tp.Manifest.MarshalDeterministicJSON()
}

// ExportZip packs the ThemePackage into a byte-for-byte deterministic .zip archive
// (sorted file paths, fixed UTC modification timestamp, standard Deflate level).
func (tp *ThemePackage) ExportZip() ([]byte, error) {
	if tp == nil {
		return nil, ErrInvalidThemePack
	}
	files, err := tp.collectVirtualFiles()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.DefaultCompression)
	})
	slug := slugifyThemeIdent(tp.Manifest.RawGo.ID)
	if slug == "" {
		slug = "theme"
	}

	for _, rel := range keys {
		hdr := &zip.FileHeader{
			Name:     slug + "/" + rel,
			Method:   zip.Deflate,
			Modified: deterministicZipEpoch,
		}
		hdr.SetMode(0o644)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := w.Write(files[rel]); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteToDir deterministically exports the ThemePackage to a version-controlled directory on disk.
func (tp *ThemePackage) WriteToDir(outDir string) error {
	if tp == nil {
		return ErrInvalidThemePack
	}
	absOut, err := filepath.Abs(strings.TrimSpace(outDir))
	if err != nil {
		return err
	}
	files, err := tp.collectVirtualFiles()
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		dest := filepath.Join(absOut, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, files[rel], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// FS returns an immutable in-memory fs.ReadDirFS representing the ThemePackage so
// primitives/view and primitives/assets can mount it directly via standard io/fs contracts.
func (tp *ThemePackage) FS() fs.FS {
	if tp == nil {
		return &themeMemFS{}
	}
	files, err := tp.collectVirtualFiles()
	if err != nil {
		return &themeMemFS{}
	}
	return newThemeMemFS(files)
}

func (tp *ThemePackage) collectVirtualFiles() (map[string][]byte, error) {
	manifestBytes, err := tp.ExportThemeJSON()
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{
		"theme.json": manifestBytes,
	}
	if strings.TrimSpace(tp.StyleCSS) != "" {
		sanitized, err := SanitizeThemePackageCSS(tp.StyleCSS)
		if err != nil {
			return nil, err
		}
		out["style.css"] = []byte(sanitized + "\n")
	}
	for k, v := range tp.Templates {
		clean, err := sanitizeZipEntryPath(k)
		if err != nil || clean == "" {
			continue
		}
		if !strings.HasPrefix(clean, "templates/") && !strings.HasPrefix(clean, "layouts/") && !strings.HasPrefix(clean, "components/") {
			clean = "templates/" + clean
		}
		out[clean] = []byte(v)
	}
	for k, v := range tp.Parts {
		clean, err := sanitizeZipEntryPath(strings.TrimPrefix(k, "parts/"))
		if err != nil || clean == "" {
			continue
		}
		out["parts/"+clean] = []byte(v)
	}
	for k, v := range tp.Patterns {
		clean, err := sanitizeZipEntryPath(strings.TrimPrefix(k, "patterns/"))
		if err != nil || clean == "" {
			continue
		}
		out["patterns/"+clean] = []byte(v)
	}
	for k, v := range tp.Assets {
		clean, err := sanitizeZipEntryPath(strings.TrimPrefix(k, "assets/"))
		if err != nil || clean == "" {
			continue
		}
		out["assets/"+clean] = append([]byte(nil), v...)
	}
	return out, nil
}

// ThemeCustomizations models Layer 5 (Persisted Admin Customizations: Published or Draft Preview)
// or Layer 4 (Application/MVC Programmatic Overrides) in the 5-layer cascade.
type ThemeCustomizations struct {
	SharedTokens      map[string]string `json:"shared_tokens,omitempty"`
	LightTokens       map[string]string `json:"light_tokens,omitempty"`
	DarkTokens        map[string]string `json:"dark_tokens,omitempty"`
	AdditionalCSS     string            `json:"additional_css,omitempty"`
	TemplateOverrides map[string]string `json:"template_overrides,omitempty"`
	PartOverrides     map[string]string `json:"part_overrides,omitempty"`
}

// Clone returns a deep copy of ThemeCustomizations.
func (tc ThemeCustomizations) Clone() ThemeCustomizations {
	return ThemeCustomizations{
		SharedTokens:      cloneStringMap(tc.SharedTokens),
		LightTokens:       cloneStringMap(tc.LightTokens),
		DarkTokens:        cloneStringMap(tc.DarkTokens),
		AdditionalCSS:     tc.AdditionalCSS,
		TemplateOverrides: cloneStringMap(tc.TemplateOverrides),
		PartOverrides:     cloneStringMap(tc.PartOverrides),
	}
}

// Validate checks all custom property tokens and AdditionalCSS in ThemeCustomizations.
func (tc ThemeCustomizations) Validate() error {
	m := ThemeManifest{
		Version: 3,
		RawGo: ThemeRawGoMeta{
			Schema: ThemeSchemaV1,
			Tokens: ThemeTokenSet{
				Shared: tc.SharedTokens,
				Light:  tc.LightTokens,
				Dark:   tc.DarkTokens,
			},
		},
	}
	if err := m.ValidateTokens(); err != nil {
		return err
	}
	if strings.TrimSpace(tc.AdditionalCSS) != "" {
		if _, err := SanitizeStylesheetCSS(tc.AdditionalCSS); err != nil {
			return err
		}
	}
	return nil
}

// ThemeRevision captures an immutable historical point-in-time snapshot of Layer 5 customizations.
type ThemeRevision struct {
	RevisionID     string              `json:"revision_id"`
	ThemeID        string              `json:"theme_id"`
	CreatedAt      time.Time           `json:"created_at"`
	Author         string              `json:"author"`
	Summary        string              `json:"summary"`
	Customizations ThemeCustomizations `json:"customizations"`
}

// CompiledThemeSnapshot is an immutable, precompiled theme artifact served lock-free via atomic.Pointer.
type CompiledThemeSnapshot struct {
	TenantID          string              `json:"tenant_id"`
	ThemeID           string              `json:"theme_id"`
	ParentThemeID     string              `json:"parent_theme_id,omitempty"`
	InheritanceChain  []string            `json:"inheritance_chain"`
	IsDraft           bool                `json:"is_draft"`
	Bundle            *Bundle             `json:"bundle"`
	VersionHash       string              `json:"version_hash"`
	ResolvedManifest  ThemeManifest       `json:"resolved_manifest"`
	ResolvedTemplates map[string]string   `json:"-"`
	ResolvedParts     map[string]string   `json:"-"`
	ResolvedPatterns  map[string]string   `json:"-"`
	ResolvedAssets    map[string][]byte   `json:"-"`
	ContrastAudit     []ContrastAuditItem `json:"contrast_audit"`
	ContrastPasses    bool                `json:"contrast_passes"`
	CompiledAt        time.Time           `json:"compiled_at"`
}

type tenantThemeState struct {
	activeThemeID string
	installed     map[string]*ThemePackage
	published     map[string]ThemeCustomizations
	drafts        map[string]*ThemeCustomizations
	revisions     map[string][]ThemeRevision
}

// ThemeRegistry coordinates the 5-layer Dual-Persona Theme Cascade across tenants and serves
// precompiled immutable snapshots via sync/atomic.Pointer with zero hot-path locks.
type ThemeRegistry struct {
	mu             sync.Mutex
	profile        Profile
	assetURLPrefix string
	defaultID      string
	globalThemes   map[string]*ThemePackage
	appOverrides   ThemeCustomizations // Layer 4: programmatic application/MVC overrides
	tenants        map[string]*tenantThemeState
	revSeq         atomic.Uint64
	snapshotCache  atomic.Pointer[map[string]*CompiledThemeSnapshot]
}

// SetAssetURLPrefix configures the base URL prefix (e.g. "/assets/_themes") used to rewrite
// relative url('./assets/...') references inside theme stylesheets at snapshot compile time.
func (r *ThemeRegistry) SetAssetURLPrefix(prefix string) {
	r.mu.Lock()
	r.assetURLPrefix = strings.TrimRight(strings.TrimSpace(prefix), "/")
	r.invalidateSnapshotsLocked("")
	r.mu.Unlock()
}

// NewThemeRegistry creates an initialized ThemeRegistry with built-in ProfileFull CSS layers.
func NewThemeRegistry(profile ...Profile) *ThemeRegistry {
	p := ProfileFull
	if len(profile) > 0 && profile[0] != "" {
		p = profile[0]
	}
	reg := &ThemeRegistry{
		profile:      p,
		globalThemes: make(map[string]*ThemePackage),
		tenants:      make(map[string]*tenantThemeState),
	}
	empty := make(map[string]*CompiledThemeSnapshot)
	reg.snapshotCache.Store(&empty)
	return reg
}

// RegisterTheme registers a base/developer ThemePackage (Layer 2/3) available to all tenants.
func (r *ThemeRegistry) RegisterTheme(pkg *ThemePackage) error {
	if pkg == nil {
		return ErrInvalidThemePack
	}
	cp := pkg.Clone()
	cp.Manifest.NormalizeAndSync()
	if err := cp.Manifest.ValidateTokens(); err != nil {
		return err
	}
	if strings.TrimSpace(cp.StyleCSS) != "" {
		sanitized, err := SanitizeThemePackageCSS(cp.StyleCSS)
		if err != nil {
			return err
		}
		cp.StyleCSS = sanitized
	}
	id := slugifyThemeIdent(cp.Manifest.RawGo.ID)
	if id == "" {
		return fmt.Errorf("%w: empty theme ID", ErrInvalidThemePack)
	}
	cp.Manifest.RawGo.ID = id

	r.mu.Lock()
	r.globalThemes[id] = cp
	if r.defaultID == "" {
		r.defaultID = id
	}
	r.invalidateSnapshotsLocked("")
	r.mu.Unlock()
	return nil
}

// InstallTenantTheme installs an uploaded or tenant-specific ThemePackage strictly isolated to tenantID.
func (r *ThemeRegistry) InstallTenantTheme(tenantID string, pkg *ThemePackage) error {
	if pkg == nil {
		return ErrInvalidThemePack
	}
	cp := pkg.Clone()
	cp.Manifest.NormalizeAndSync()
	if err := cp.Manifest.ValidateTokens(); err != nil {
		return err
	}
	if strings.TrimSpace(cp.StyleCSS) != "" {
		sanitized, err := SanitizeThemePackageCSS(cp.StyleCSS)
		if err != nil {
			return err
		}
		cp.StyleCSS = sanitized
	}
	id := slugifyThemeIdent(cp.Manifest.RawGo.ID)
	if id == "" {
		return fmt.Errorf("%w: empty theme ID", ErrInvalidThemePack)
	}
	cp.Manifest.RawGo.ID = id
	tid := normalizeTenantKey(tenantID)

	r.mu.Lock()
	ts := r.ensureTenantLocked(tid)
	ts.installed[id] = cp
	r.invalidateSnapshotsLocked(tid)
	r.mu.Unlock()
	return nil
}

// SetAppOverrides configures Layer 4 (Application/MVC Programmatic Overrides) applied after
// Parent and Child themes and before Persisted Admin Customizations.
func (r *ThemeRegistry) SetAppOverrides(overrides ThemeCustomizations) error {
	if err := overrides.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	r.appOverrides = overrides.Clone()
	r.invalidateSnapshotsLocked("")
	r.mu.Unlock()
	return nil
}

// SetActiveTheme activates themeID for tenantID and invalidates cached snapshots for that tenant.
func (r *ThemeRegistry) SetActiveTheme(tenantID, themeID string) error {
	tid := normalizeTenantKey(tenantID)
	id := slugifyThemeIdent(themeID)

	r.mu.Lock()
	defer r.mu.Unlock()
	ts := r.ensureTenantLocked(tid)
	if _, ok := ts.installed[id]; !ok {
		if _, okGlobal := r.globalThemes[id]; !okGlobal {
			return fmt.Errorf("%w: %q", ErrThemeNotFound, id)
		}
	}
	ts.activeThemeID = id
	r.invalidateSnapshotsLocked(tid)
	return nil
}

// ActiveThemeID returns the active theme slug for tenantID without mutating other tenants.
func (r *ThemeRegistry) ActiveThemeID(tenantID string) string {
	tid := normalizeTenantKey(tenantID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if ts, ok := r.tenants[tid]; ok && ts.activeThemeID != "" {
		return ts.activeThemeID
	}
	return r.defaultID
}

// SaveCustomizations saves Layer 5 customizations as either a safe Draft Preview (publish=false)
// or live Published state (publish=true, appending to bounded revision history).
func (r *ThemeRegistry) SaveCustomizations(tenantID, themeID string, cust ThemeCustomizations, publish bool, author, summary string) (*ThemeRevision, error) {
	if err := cust.Validate(); err != nil {
		return nil, err
	}
	tid := normalizeTenantKey(tenantID)
	id := slugifyThemeIdent(themeID)

	r.mu.Lock()
	defer r.mu.Unlock()
	ts := r.ensureTenantLocked(tid)
	if id == "" {
		id = ts.activeThemeID
		if id == "" {
			id = r.defaultID
		}
	}
	cp := cust.Clone()
	if !publish {
		ts.drafts[id] = &cp
		r.invalidateSnapshotsLocked(tid)
		return nil, nil
	}

	ts.published[id] = cp
	delete(ts.drafts, id)
	seq := r.revSeq.Add(1)
	rev := ThemeRevision{
		RevisionID:     fmt.Sprintf("rev-%d", seq),
		ThemeID:        id,
		CreatedAt:      time.Now().UTC(),
		Author:         strings.TrimSpace(author),
		Summary:        strings.TrimSpace(summary),
		Customizations: cp.Clone(),
	}
	revs := append(ts.revisions[id], rev)
	if len(revs) > MaxRetainedThemeRevisions {
		revs = append([]ThemeRevision(nil), revs[len(revs)-MaxRetainedThemeRevisions:]...)
	}
	ts.revisions[id] = revs
	r.invalidateSnapshotsLocked(tid)
	revCopy := rev
	revCopy.Customizations = rev.Customizations.Clone()
	return &revCopy, nil
}

// ResetCustomizations clears both Published and Draft Layer 5 customizations for (tenantID, themeID),
// restoring the clean Layer 1..4 developer theme state in 1 click while recording a reset revision.
func (r *ThemeRegistry) ResetCustomizations(tenantID, themeID, author string) error {
	tid := normalizeTenantKey(tenantID)
	id := slugifyThemeIdent(themeID)

	r.mu.Lock()
	defer r.mu.Unlock()
	ts := r.ensureTenantLocked(tid)
	if id == "" {
		id = ts.activeThemeID
		if id == "" {
			id = r.defaultID
		}
	}
	delete(ts.published, id)
	delete(ts.drafts, id)
	seq := r.revSeq.Add(1)
	revs := append(ts.revisions[id], ThemeRevision{
		RevisionID:     fmt.Sprintf("rev-%d", seq),
		ThemeID:        id,
		CreatedAt:      time.Now().UTC(),
		Author:         strings.TrimSpace(author),
		Summary:        "Reset to theme defaults",
		Customizations: ThemeCustomizations{},
	})
	if len(revs) > MaxRetainedThemeRevisions {
		revs = append([]ThemeRevision(nil), revs[len(revs)-MaxRetainedThemeRevisions:]...)
	}
	ts.revisions[id] = revs
	r.invalidateSnapshotsLocked(tid)
	return nil
}

// Revisions returns the chronological revision history for (tenantID, themeID).
func (r *ThemeRegistry) Revisions(tenantID, themeID string) []ThemeRevision {
	tid := normalizeTenantKey(tenantID)
	id := slugifyThemeIdent(themeID)

	r.mu.Lock()
	defer r.mu.Unlock()
	ts, ok := r.tenants[tid]
	if !ok {
		return nil
	}
	if id == "" {
		id = ts.activeThemeID
	}
	src := ts.revisions[id]
	out := make([]ThemeRevision, len(src))
	for i, rev := range src {
		out[i] = rev
		out[i].Customizations = rev.Customizations.Clone()
	}
	return out
}

// RollbackRevision restores Published Layer 5 customizations to the specified revisionID.
func (r *ThemeRegistry) RollbackRevision(tenantID, themeID, revisionID, author string) (ThemeRevision, error) {
	tid := normalizeTenantKey(tenantID)
	id := slugifyThemeIdent(themeID)

	r.mu.Lock()
	defer r.mu.Unlock()
	ts := r.ensureTenantLocked(tid)
	if id == "" {
		id = ts.activeThemeID
		if id == "" {
			id = r.defaultID
		}
	}
	var target *ThemeRevision
	for i := range ts.revisions[id] {
		if ts.revisions[id][i].RevisionID == revisionID {
			target = &ts.revisions[id][i]
			break
		}
	}
	if target == nil {
		return ThemeRevision{}, fmt.Errorf("%w: %q", ErrThemeRevisionMiss, revisionID)
	}

	restored := target.Customizations.Clone()
	ts.published[id] = restored
	delete(ts.drafts, id)
	seq := r.revSeq.Add(1)
	rev := ThemeRevision{
		RevisionID:     fmt.Sprintf("rev-%d", seq),
		ThemeID:        id,
		CreatedAt:      time.Now().UTC(),
		Author:         strings.TrimSpace(author),
		Summary:        "Rollback to " + revisionID,
		Customizations: restored.Clone(),
	}
	revs := append(ts.revisions[id], rev)
	if len(revs) > MaxRetainedThemeRevisions {
		revs = append([]ThemeRevision(nil), revs[len(revs)-MaxRetainedThemeRevisions:]...)
	}
	ts.revisions[id] = revs
	r.invalidateSnapshotsLocked(tid)
	return rev, nil
}

// ResolveSnapshot returns the immutable CompiledThemeSnapshot for (tenantID, themeID, includeDraft).
// On cache hit, it performs a single atomic.Pointer.Load() + map read with zero mutex locks and zero allocations.
func (r *ThemeRegistry) ResolveSnapshot(tenantID, themeID string, includeDraft bool) (*CompiledThemeSnapshot, error) {
	tid := normalizeTenantKey(tenantID)
	reqTheme := slugifyThemeIdent(themeID)
	cacheKey := snapshotLookupKey(tid, reqTheme, includeDraft)

	if curMap := r.snapshotCache.Load(); curMap != nil {
		if snap, ok := (*curMap)[cacheKey]; ok {
			return snap, nil
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if curMap := r.snapshotCache.Load(); curMap != nil {
		if snap, ok := (*curMap)[cacheKey]; ok {
			return snap, nil
		}
	}

	resolvedThemeID := reqTheme
	if resolvedThemeID == "" {
		if ts, ok := r.tenants[tid]; ok && ts.activeThemeID != "" {
			resolvedThemeID = ts.activeThemeID
		} else {
			resolvedThemeID = r.defaultID
		}
	}

	snap, err := r.compileSnapshotLocked(tid, resolvedThemeID, includeDraft)
	if err != nil {
		return nil, err
	}

	oldMap := r.snapshotCache.Load()
	nextMap := make(map[string]*CompiledThemeSnapshot, len(*oldMap)+2)
	for k, v := range *oldMap {
		nextMap[k] = v
	}
	nextMap[cacheKey] = snap
	nextMap[snapshotLookupKey(tid, resolvedThemeID, includeDraft)] = snap
	r.snapshotCache.Store(&nextMap)
	return snap, nil
}

// ExportResolvedPackage materializes the active 5-layer cascade (including Published customizations)
// into a clean, version-controllable ThemePackage ready for ExportThemeJSON, ExportZip, or WriteToDir.
func (r *ThemeRegistry) ExportResolvedPackage(tenantID, themeID string) (*ThemePackage, error) {
	snap, err := r.ResolveSnapshot(tenantID, themeID, false)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	tid := normalizeTenantKey(tenantID)
	chain, err := r.resolveThemeChainLocked(tid, snap.ThemeID)
	var pubCSS string
	if ts, ok := r.tenants[tid]; ok {
		pubCSS = ts.published[snap.ThemeID].AdditionalCSS
	}
	appCSS := r.appOverrides.AdditionalCSS
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}

	var styleParts []string
	mergedAssets := make(map[string][]byte)
	for _, pkg := range chain {
		if strings.TrimSpace(pkg.StyleCSS) != "" {
			styleParts = append(styleParts, pkg.StyleCSS)
		}
		for k, v := range pkg.Assets {
			mergedAssets[k] = append([]byte(nil), v...)
		}
	}
	if strings.TrimSpace(appCSS) != "" {
		styleParts = append(styleParts, "@layer themes {\n"+strings.TrimSpace(appCSS)+"\n}")
	}
	if strings.TrimSpace(pubCSS) != "" {
		styleParts = append(styleParts, "@layer overrides {\n"+strings.TrimSpace(pubCSS)+"\n}")
	}

	out := &ThemePackage{
		Manifest:  snap.ResolvedManifest.Clone(),
		StyleCSS:  strings.Join(styleParts, "\n\n"),
		Templates: cloneStringMap(snap.ResolvedTemplates),
		Parts:     cloneStringMap(snap.ResolvedParts),
		Patterns:  cloneStringMap(snap.ResolvedPatterns),
		Assets:    mergedAssets,
	}
	// Exported standalone package already flattens parent inheritance unless child keeps explicit parent
	out.Manifest.NormalizeAndSync()
	return out, nil
}

// ServeStylesheetHTTP serves the tenant's precompiled theme stylesheet with strong SHA-256 ETag,
// conditional 304 Not Modified, gzip negotiation, and zero per-request CSS compilation.
func (r *ThemeRegistry) ServeStylesheetHTTP(w http.ResponseWriter, req *http.Request, tenantID, themeID string, includeDraft bool) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	snap, err := r.ResolveSnapshot(tenantID, themeID, includeDraft)
	if err != nil {
		http.Error(w, "theme not found", http.StatusNotFound)
		return
	}
	b := snap.Bundle
	h := w.Header()
	h.Set("Content-Type", "text/css; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Vary", "Accept-Encoding")
	h.Set("ETag", b.ETag)
	if includeDraft {
		h.Set("Cache-Control", "private, no-store")
	} else if req.URL.Query().Get("ver") == snap.VersionHash && snap.VersionHash != "" {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=300, must-revalidate")
	}

	if inm := strings.TrimSpace(req.Header.Get("If-None-Match")); inm != "" && etagMatchesHeader(inm, b.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	useGzip := strings.Contains(req.Header.Get("Accept-Encoding"), "gzip") && len(b.GzipBytes) > 0
	payload := b.Bytes
	if useGzip {
		h.Set("Content-Encoding", "gzip")
		payload = b.GzipBytes
	}
	h.Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(http.StatusOK)
	if req.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
}

func etagMatchesHeader(inm, etag string) bool {
	if inm == "*" {
		return true
	}
	for _, tok := range strings.Split(inm, ",") {
		cand := strings.TrimPrefix(strings.TrimSpace(tok), "W/")
		if cand == etag {
			return true
		}
	}
	return false
}

func (r *ThemeRegistry) compileSnapshotLocked(tid, themeID string, includeDraft bool) (*CompiledThemeSnapshot, error) {
	var chain []*ThemePackage
	if themeID != "" {
		var err error
		chain, err = r.resolveThemeChainLocked(tid, themeID)
		if err != nil {
			return nil, err
		}
	}

	sharedTokens := make(map[string]string)
	lightTokens := make(map[string]string)
	darkTokens := make(map[string]string)
	templates := make(map[string]string)
	parts := make(map[string]string)
	patterns := make(map[string]string)
	var resolvedAssets map[string][]byte
	var customBlocks []string

	resolvedManifest := ThemeManifest{
		Version: 3,
		RawGo: ThemeRawGoMeta{
			Schema: ThemeSchemaV1,
			ID:     themeID,
		},
	}

	// Layers 2 -> 3: Parent Theme -> Child Theme
	chainIDs := make([]string, 0, len(chain))
	var parentID string
	for idx, pkg := range chain {
		chainIDs = append(chainIDs, pkg.Manifest.RawGo.ID)
		if idx == len(chain)-2 {
			parentID = pkg.Manifest.RawGo.ID
		}
		resolvedManifest.RawGo.ID = pkg.Manifest.RawGo.ID
		if pkg.Manifest.RawGo.Title != "" {
			resolvedManifest.RawGo.Title = pkg.Manifest.RawGo.Title
		}
		if pkg.Manifest.RawGo.Description != "" {
			resolvedManifest.RawGo.Description = pkg.Manifest.RawGo.Description
		}
		if pkg.Manifest.RawGo.ThemeVersion != "" {
			resolvedManifest.RawGo.ThemeVersion = pkg.Manifest.RawGo.ThemeVersion
		}
		if pkg.Manifest.RawGo.Author != "" {
			resolvedManifest.RawGo.Author = pkg.Manifest.RawGo.Author
		}
		if pkg.Manifest.RawGo.PaletteTone != "" {
			resolvedManifest.RawGo.PaletteTone = pkg.Manifest.RawGo.PaletteTone
		}
		resolvedManifest.RawGo.Parent = pkg.Manifest.RawGo.Parent
		mergeTokenMapNormalized(sharedTokens, pkg.Manifest.RawGo.Tokens.Shared, "")
		mergeTokenMapNormalized(lightTokens, pkg.Manifest.RawGo.Tokens.Light, "-light")
		mergeTokenMapNormalized(darkTokens, pkg.Manifest.RawGo.Tokens.Dark, "-dark")
		mergeStringMap(templates, pkg.Templates)
		mergeStringMap(parts, pkg.Parts)
		mergeStringMap(patterns, pkg.Patterns)
		if len(pkg.Assets) > 0 {
			if resolvedAssets == nil {
				resolvedAssets = make(map[string][]byte, len(pkg.Assets))
			}
			for ak, av := range pkg.Assets {
				resolvedAssets[ak] = append([]byte(nil), av...)
			}
		}
		if strings.TrimSpace(pkg.StyleCSS) != "" {
			sheet := pkg.StyleCSS
			if r.assetURLPrefix != "" {
				assetBase := r.assetURLPrefix + "/" + pkg.Manifest.RawGo.ID
				if tid != "default" && tid != "" {
					assetBase = r.assetURLPrefix + "/" + slugifyThemeIdent(tid) + "/" + pkg.Manifest.RawGo.ID
				}
				if rewritten, rwErr := RewriteThemeAssetURLs(sheet, assetBase); rwErr == nil {
					sheet = rewritten
				}
			}
			customBlocks = append(customBlocks, "@layer themes {\n"+sheet+"\n}")
		}
	}

	// Layer 4: Application / MVC Programmatic Overrides
	mergeTokenMapNormalized(sharedTokens, r.appOverrides.SharedTokens, "")
	mergeTokenMapNormalized(lightTokens, r.appOverrides.LightTokens, "-light")
	mergeTokenMapNormalized(darkTokens, r.appOverrides.DarkTokens, "-dark")
	mergeStringMap(templates, r.appOverrides.TemplateOverrides)
	mergeStringMap(parts, r.appOverrides.PartOverrides)
	if strings.TrimSpace(r.appOverrides.AdditionalCSS) != "" {
		customBlocks = append(customBlocks, "@layer themes {\n"+strings.TrimSpace(r.appOverrides.AdditionalCSS)+"\n}")
	}

	// Layer 5: Persisted Admin Customizations (Published + optional Draft Preview)
	var overShared, overLight, overDark map[string]string
	if ts, ok := r.tenants[tid]; ok {
		if pub, hasPub := ts.published[themeID]; hasPub {
			overShared = mergeCloneTokenMap(overShared, pub.SharedTokens, "")
			overLight = mergeCloneTokenMap(overLight, pub.LightTokens, "-light")
			overDark = mergeCloneTokenMap(overDark, pub.DarkTokens, "-dark")
			mergeStringMap(templates, pub.TemplateOverrides)
			mergeStringMap(parts, pub.PartOverrides)
			if strings.TrimSpace(pub.AdditionalCSS) != "" {
				customBlocks = append(customBlocks, "@layer overrides {\n"+strings.TrimSpace(pub.AdditionalCSS)+"\n}")
			}
		}
		if includeDraft {
			if dr, hasDraft := ts.drafts[themeID]; hasDraft && dr != nil {
				overShared = mergeCloneTokenMap(overShared, dr.SharedTokens, "")
				overLight = mergeCloneTokenMap(overLight, dr.LightTokens, "-light")
				overDark = mergeCloneTokenMap(overDark, dr.DarkTokens, "-dark")
				mergeStringMap(templates, dr.TemplateOverrides)
				mergeStringMap(parts, dr.PartOverrides)
				if strings.TrimSpace(dr.AdditionalCSS) != "" {
					customBlocks = append(customBlocks, "@layer overrides {\n"+strings.TrimSpace(dr.AdditionalCSS)+"\n}")
				}
			}
		}
	}

	// Build @layer overrides token block if Layer 5 tokens exist
	if len(overShared) > 0 || len(overLight) > 0 || len(overDark) > 0 {
		overCSS, err := BuildThemeCSS(ThemeConfig{
			Layer:        LayerOverrides,
			SharedTokens: overShared,
			LightTokens:  overLight,
			DarkTokens:   overDark,
		})
		if err != nil {
			return nil, err
		}
		customBlocks = append([]string{overCSS}, customBlocks...)
		// Reflect final effective tokens into ResolvedManifest for export & contrast audit
		mergeTokenMapNormalized(sharedTokens, overShared, "")
		mergeTokenMapNormalized(lightTokens, overLight, "-light")
		mergeTokenMapNormalized(darkTokens, overDark, "-dark")
	}

	// Reflect <meta name="color-scheme"> override in CSS (per modern-web-guidance dark-mode-toggle)
	metaSchemeBridge := "@layer themes {\n  :root:has(> head > meta[name=\"color-scheme\"][content=\"dark\"]) {\n    color-scheme: dark;\n  }\n  :root:has(> head > meta[name=\"color-scheme\"][content=\"light\"]) {\n    color-scheme: light;\n  }\n}"
	allCustomCSS := "@layer overrides;\n" + metaSchemeBridge
	if len(customBlocks) > 0 {
		allCustomCSS += "\n" + strings.Join(customBlocks, "\n")
	}

	baseThemeCfg := &ThemeConfig{
		Layer:        LayerThemes,
		SharedTokens: stripModeSuffixMap(sharedTokens, ""),
		LightTokens:  lightTokens,
		DarkTokens:   darkTokens,
	}
	bundle, err := BuildBundle(BundleOptions{
		Profile:         r.profile,
		Theme:           baseThemeCfg,
		AppendCustomCSS: allCustomCSS,
	})
	if err != nil {
		return nil, err
	}

	resolvedManifest.RawGo.Tokens = ThemeTokenSet{
		Shared: cloneStringMap(sharedTokens),
		Light:  stripModeSuffixMap(lightTokens, "-light"),
		Dark:   stripModeSuffixMap(darkTokens, "-dark"),
	}
	resolvedManifest.NormalizeAndSync()

	auditItems, passes := AuditThemeContrast(ThemeConfig{
		LightTokens: resolvedManifest.RawGo.Tokens.Light,
		DarkTokens:  resolvedManifest.RawGo.Tokens.Dark,
	})
	verHash := bundle.SHA256Hex
	if len(verHash) > 12 {
		verHash = verHash[:12]
	}

	return &CompiledThemeSnapshot{
		TenantID:          tid,
		ThemeID:           themeID,
		ParentThemeID:     parentID,
		InheritanceChain:  chainIDs,
		IsDraft:           includeDraft,
		Bundle:            bundle,
		VersionHash:       verHash,
		ResolvedManifest:  resolvedManifest,
		ResolvedTemplates: templates,
		ResolvedParts:     parts,
		ResolvedPatterns:  patterns,
		ResolvedAssets:    resolvedAssets,
		ContrastAudit:     auditItems,
		ContrastPasses:    passes,
		CompiledAt:        time.Now().UTC(),
	}, nil
}

func (r *ThemeRegistry) resolveThemeChainLocked(tid, leafID string) ([]*ThemePackage, error) {
	var revChain []*ThemePackage
	seen := make(map[string]bool, MaxThemeInheritanceDepth+1)
	curID := leafID
	for depth := 0; depth <= MaxThemeInheritanceDepth; depth++ {
		if seen[curID] {
			return nil, fmt.Errorf("%w: %q", ErrThemeCycle, curID)
		}
		seen[curID] = true
		pkg := r.lookupThemeLocked(tid, curID)
		if pkg == nil {
			if depth == 0 {
				return nil, fmt.Errorf("%w: %q", ErrThemeNotFound, curID)
			}
			return nil, fmt.Errorf("%w: parent theme %q missing for %q", ErrThemeNotFound, curID, leafID)
		}
		revChain = append(revChain, pkg)
		parent := slugifyThemeIdent(pkg.Manifest.RawGo.Parent)
		if parent == "" {
			// Reverse to Parent -> Child order
			for i, j := 0, len(revChain)-1; i < j; i, j = i+1, j-1 {
				revChain[i], revChain[j] = revChain[j], revChain[i]
			}
			return revChain, nil
		}
		curID = parent
	}
	return nil, fmt.Errorf("%w: inheritance depth exceeds %d at %q", ErrThemeCycle, MaxThemeInheritanceDepth, leafID)
}

func (r *ThemeRegistry) lookupThemeLocked(tid, id string) *ThemePackage {
	if ts, ok := r.tenants[tid]; ok {
		if pkg, okInst := ts.installed[id]; okInst {
			return pkg
		}
	}
	return r.globalThemes[id]
}

func (r *ThemeRegistry) ensureTenantLocked(tid string) *tenantThemeState {
	ts, ok := r.tenants[tid]
	if !ok {
		ts = &tenantThemeState{
			installed: make(map[string]*ThemePackage),
			published: make(map[string]ThemeCustomizations),
			drafts:    make(map[string]*ThemeCustomizations),
			revisions: make(map[string][]ThemeRevision),
		}
		r.tenants[tid] = ts
	}
	return ts
}

func (r *ThemeRegistry) invalidateSnapshotsLocked(tenantID string) {
	oldMap := r.snapshotCache.Load()
	if oldMap == nil || len(*oldMap) == 0 {
		return
	}
	if tenantID == "" {
		empty := make(map[string]*CompiledThemeSnapshot)
		r.snapshotCache.Store(&empty)
		return
	}
	prefix := tenantID + "|"
	nextMap := make(map[string]*CompiledThemeSnapshot, len(*oldMap))
	for k, v := range *oldMap {
		if !strings.HasPrefix(k, prefix) {
			nextMap[k] = v
		}
	}
	r.snapshotCache.Store(&nextMap)
}

func normalizeTenantKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "default"
	}
	return tid
}

func snapshotLookupKey(tid, themeID string, includeDraft bool) string {
	d := "0"
	if includeDraft {
		d = "1"
	}
	return tid + "|" + themeID + "|" + d
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func mergeStringMap(dst, src map[string]string) {
	for k, v := range src {
		dst[k] = v
	}
}

func mergeTokenMapNormalized(dst, src map[string]string, suffix string) {
	for k, v := range src {
		cleanKey := strings.TrimSpace(k)
		if suffix != "" && strings.HasPrefix(cleanKey, "--raw-") && !strings.HasSuffix(cleanKey, "-light") && !strings.HasSuffix(cleanKey, "-dark") {
			cleanKey += suffix
		}
		dst[cleanKey] = strings.TrimSpace(v)
	}
}

func mergeCloneTokenMap(dst, src map[string]string, suffix string) map[string]string {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string]string, len(src))
	}
	mergeTokenMapNormalized(dst, src, suffix)
	return dst
}

func stripModeSuffixMap(src map[string]string, suffix string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		if suffix != "" {
			k = strings.TrimSuffix(k, suffix)
		}
		out[k] = v
	}
	return out
}

// Minimal immutable in-memory fs.ReadDirFS for (*ThemePackage).FS()
type themeMemFS struct {
	files    map[string][]byte
	children map[string][]string
	dirs     map[string]bool
}

func newThemeMemFS(files map[string][]byte) *themeMemFS {
	m := &themeMemFS{
		files:    make(map[string][]byte, len(files)),
		children: make(map[string][]string),
		dirs:     map[string]bool{".": true},
	}
	sets := make(map[string]map[string]struct{})
	for rel, b := range files {
		m.files[rel] = append([]byte(nil), b...)
		cur := rel
		for {
			parent := path.Dir(cur)
			base := path.Base(cur)
			if parent == "" {
				parent = "."
			}
			m.dirs[parent] = true
			if sets[parent] == nil {
				sets[parent] = make(map[string]struct{})
			}
			sets[parent][base] = struct{}{}
			if parent == "." {
				break
			}
			cur = parent
		}
	}
	for d, s := range sets {
		names := make([]string, 0, len(s))
		for n := range s {
			names = append(names, n)
		}
		sort.Strings(names)
		m.children[d] = names
	}
	return m
}

func (m *themeMemFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok := m.files[name]; ok {
		return &themeMemFile{name: path.Base(name), data: data, r: bytes.NewReader(data)}, nil
	}
	if m.dirs[name] {
		entries, _ := m.ReadDir(name)
		dirName := path.Base(name)
		if name == "." {
			dirName = "."
		}
		return &themeMemDir{name: dirName, entries: entries}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func (m *themeMemFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) || !m.dirs[name] {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	names := m.children[name]
	out := make([]fs.DirEntry, 0, len(names))
	for _, n := range names {
		full := n
		if name != "." {
			full = name + "/" + n
		}
		if data, ok := m.files[full]; ok {
			out = append(out, fs.FileInfoToDirEntry(themeMemInfo{name: n, size: int64(len(data)), mode: 0o444}))
		} else if m.dirs[full] {
			out = append(out, fs.FileInfoToDirEntry(themeMemInfo{name: n, mode: fs.ModeDir | 0o555, isDir: true}))
		}
	}
	return out, nil
}

type themeMemInfo struct {
	name  string
	size  int64
	mode  fs.FileMode
	isDir bool
}

func (i themeMemInfo) Name() string       { return i.name }
func (i themeMemInfo) Size() int64        { return i.size }
func (i themeMemInfo) Mode() fs.FileMode  { return i.mode }
func (i themeMemInfo) ModTime() time.Time { return deterministicZipEpoch }
func (i themeMemInfo) IsDir() bool        { return i.isDir }
func (i themeMemInfo) Sys() any           { return nil }

type themeMemFile struct {
	name string
	data []byte
	r    *bytes.Reader
}

func (f *themeMemFile) Stat() (fs.FileInfo, error) {
	return themeMemInfo{name: f.name, size: int64(len(f.data)), mode: 0o444}, nil
}
func (f *themeMemFile) Read(p []byte) (int, error)         { return f.r.Read(p) }
func (f *themeMemFile) Seek(o int64, w int) (int64, error) { return f.r.Seek(o, w) }
func (f *themeMemFile) Close() error                       { return nil }

type themeMemDir struct {
	name    string
	entries []fs.DirEntry
	off     int
}

func (d *themeMemDir) Stat() (fs.FileInfo, error) {
	return themeMemInfo{name: d.name, mode: fs.ModeDir | 0o555, isDir: true}, nil
}
func (d *themeMemDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}
func (d *themeMemDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		rem := d.entries[d.off:]
		d.off = len(d.entries)
		return rem, nil
	}
	if d.off >= len(d.entries) {
		return nil, io.EOF
	}
	end := d.off + n
	if end > len(d.entries) {
		end = len(d.entries)
	}
	out := d.entries[d.off:end]
	d.off = end
	if d.off >= len(d.entries) && len(out) < n {
		return out, io.EOF
	}
	return out, nil
}
func (d *themeMemDir) Close() error { return nil }
