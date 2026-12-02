package admin

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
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
	"time"
	"unicode/utf8"
)

const (
	v16ThemeSchema          = "rawgo-theme.v1"
	v16MaxInheritDepth      = 4
	v16MaxRetainedRevisions = 32
	v16MaxCustomCSSBytes    = 128 * 1024
)

var v16DeterministicZipTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// AdminWhiteLabelConfig configures Admin back-office branding, white-labeling, accessibility
// mode defaults, and @layer overrides tokens for both programmatic (Config.WhiteLabel) and
// non-technical tenant operators (/admin/white-label).
type AdminWhiteLabelConfig struct {
	TenantID          string            `json:"tenant_id,omitempty"`
	BrandTitle        string            `json:"brand_title,omitempty"`
	LogoMonogram      string            `json:"logo_monogram,omitempty"`
	LogoSVG           string            `json:"logo_svg,omitempty"`
	LoginHeading      string            `json:"login_heading,omitempty"`
	FooterLeftText    string            `json:"footer_left_text,omitempty"`
	FooterRightText   string            `json:"footer_right_text,omitempty"`
	HideRawGoBranding bool              `json:"hide_rawgo_branding,omitempty"`
	DefaultThemeMode  string            `json:"default_theme_mode,omitempty"` // light | dark | system | high-contrast
	PrimaryColor      string            `json:"primary_color,omitempty"`
	PrimaryHoverColor string            `json:"primary_hover_color,omitempty"`
	ChromeBg          string            `json:"chrome_bg,omitempty"`
	ChromeSubBg       string            `json:"chrome_sub_bg,omitempty"`
	SurfaceColor      string            `json:"surface_color,omitempty"`
	CanvasColor       string            `json:"canvas_color,omitempty"`
	TextColor         string            `json:"text_color,omitempty"`
	BorderColor       string            `json:"border_color,omitempty"`
	CustomTokens      map[string]string `json:"custom_tokens,omitempty"`
	CustomAdminCSS    string            `json:"custom_admin_css,omitempty"`
	UpdatedAt         time.Time         `json:"updated_at,omitempty"`
}

// ThemeAppOverrides configures Layer 4 (Application/MVC Programmatic Overrides) in the
// 5-layer Public Theme Cascade:
// Base Defaults -> Parent Theme -> Child Theme -> App/MVC Overrides -> Persisted Admin Customizations.
type ThemeAppOverrides struct {
	BackgroundColor       string            `json:"background_color,omitempty"`
	SurfaceColor          string            `json:"surface_color,omitempty"`
	TextColor             string            `json:"text_color,omitempty"`
	MutedColor            string            `json:"muted_color,omitempty"`
	PrimaryColor          string            `json:"primary_color,omitempty"`
	PrimaryHoverColor     string            `json:"primary_hover_color,omitempty"`
	BorderColor           string            `json:"border_color,omitempty"`
	DarkBackgroundColor   string            `json:"dark_background_color,omitempty"`
	DarkSurfaceColor      string            `json:"dark_surface_color,omitempty"`
	DarkTextColor         string            `json:"dark_text_color,omitempty"`
	DarkMutedColor        string            `json:"dark_muted_color,omitempty"`
	DarkPrimaryColor      string            `json:"dark_primary_color,omitempty"`
	DarkPrimaryHoverColor string            `json:"dark_primary_hover_color,omitempty"`
	DarkBorderColor       string            `json:"dark_border_color,omitempty"`
	FontFamilyBody        string            `json:"font_family_body,omitempty"`
	FontFamilyHeading     string            `json:"font_family_heading,omitempty"`
	FontFamilyMono        string            `json:"font_family_mono,omitempty"`
	ContentSize           string            `json:"content_size,omitempty"`
	WideSize              string            `json:"wide_size,omitempty"`
	BaseFontSize          string            `json:"base_font_size,omitempty"`
	LineHeight            string            `json:"line_height,omitempty"`
	RadiusMd              string            `json:"radius_md,omitempty"`
	SharedTokens          map[string]string `json:"shared_tokens,omitempty"`
	LightTokens           map[string]string `json:"light_tokens,omitempty"`
	DarkTokens            map[string]string `json:"dark_tokens,omitempty"`
	AdditionalCSS         string            `json:"additional_css,omitempty"`
	Templates             map[string]string `json:"templates,omitempty"`
	Parts                 map[string]string `json:"parts,omitempty"`
}

// ThemeRevisionRecord captures a historical point-in-time snapshot of persisted Admin theme customizations.
type ThemeRevisionRecord struct {
	RevisionID    string            `json:"revision_id"`
	ThemeID       string            `json:"theme_id"`
	TenantID      string            `json:"tenant_id,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	AuthorID      string            `json:"author_id,omitempty"`
	AuthorName    string            `json:"author_name,omitempty"`
	Summary       string            `json:"summary"`
	GlobalStyles  ThemeGlobalStyles `json:"global_styles"`
	AdditionalCSS string            `json:"additional_css,omitempty"`
	FileOverrides map[string]string `json:"file_overrides,omitempty"`
}

// ThemeContrastCheck reports the WCAG 2.1 contrast ratio for a foreground/background token pair.
type ThemeContrastCheck struct {
	Mode            string  `json:"mode"`
	ForegroundName  string  `json:"foreground_name"`
	ForegroundColor string  `json:"foreground_color"`
	BackgroundName  string  `json:"background_name"`
	BackgroundColor string  `json:"background_color"`
	Ratio           float64 `json:"ratio"`
	MinRequired     float64 `json:"min_required"`
	Level           string  `json:"level"`
	Passes          bool    `json:"passes"`
}

// AdminThemeSnapshot is an immutable, precompiled public theme snapshot read lock-free via atomic.Pointer.
type AdminThemeSnapshot struct {
	TenantID           string               `json:"tenant_id"`
	ThemeID            string               `json:"theme_id"`
	ParentThemeID      string               `json:"parent_theme_id,omitempty"`
	InheritanceChain   []string             `json:"inheritance_chain"`
	IsDraft            bool                 `json:"is_draft"`
	CSS                string               `json:"-"`
	CSSBytes           []byte               `json:"-"`
	GzipBytes          []byte               `json:"-"`
	SHA256Hex          string               `json:"sha256_hex"`
	ETag               string               `json:"etag"`
	VersionHash        string               `json:"version_hash"`
	ResolvedStyles     ThemeGlobalStyles    `json:"resolved_styles"`
	ResolvedTemplates  map[string]string    `json:"-"`
	ResolvedParts      map[string]string    `json:"-"`
	ResolvedComponents map[string]string    `json:"-"`
	ResolvedPatterns   map[string]string    `json:"-"`
	ResolvedAssets     map[string][]byte    `json:"-"`
	ContrastChecks     []ThemeContrastCheck `json:"contrast_checks"`
	ContrastPasses     bool                 `json:"contrast_passes"`
	CompiledAt         time.Time            `json:"compiled_at"`
}

// AdminBackofficeSnapshot is an immutable, precompiled Admin UI white-label stylesheet snapshot.
type AdminBackofficeSnapshot struct {
	TenantID       string                `json:"tenant_id"`
	CSS            string                `json:"-"`
	CSSBytes       []byte                `json:"-"`
	ETag           string                `json:"etag"`
	VersionHash    string                `json:"version_hash"`
	WhiteLabel     AdminWhiteLabelConfig `json:"white_label"`
	ContrastChecks []ThemeContrastCheck  `json:"contrast_checks"`
	ContrastPasses bool                  `json:"contrast_passes"`
	CompiledAt     time.Time             `json:"compiled_at"`
}

func (p *Panel) initV16ThemeRuntime() {
	emptyPublic := make(map[string]*AdminThemeSnapshot)
	p.themeSnapshots.Store(&emptyPublic)
	emptyAdmin := make(map[string]*AdminBackofficeSnapshot)
	p.adminThemeSnapshots.Store(&emptyAdmin)
	p.appThemeOverrides = cloneThemeAppOverrides(p.cfg.AppThemeOverrides)
}

func (s *CMSState) ensureV16MapsLocked() {
	if s.AppearanceRevisions == nil {
		s.AppearanceRevisions = make(map[string][]ThemeRevisionRecord)
	}
	if s.AdminWhiteLabel == nil {
		s.AdminWhiteLabel = make(map[string]AdminWhiteLabelConfig)
	}
}

// OnThemeChanged registers an observer callback invoked synchronously whenever active theme,
// Global Styles, Customizer changesets, theme files/templates, or revisions change.
// MVC uses this hook to synchronize its AssetServer and ViewEngine with zero polling.
func (p *Panel) OnThemeChanged(fn func(tenantID, themeID string)) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	p.themeChangeHooks = append(p.themeChangeHooks, fn)
	p.mu.Unlock()
}

func (p *Panel) invalidateTenantThemeSnapshots(tenantID, themeID string) {
	tid := strings.TrimSpace(tenantID)
	oldMap := p.themeSnapshots.Load()
	if oldMap != nil && len(*oldMap) > 0 {
		if tid == "" {
			empty := make(map[string]*AdminThemeSnapshot)
			p.themeSnapshots.Store(&empty)
		} else {
			prefix := tid + "|"
			next := make(map[string]*AdminThemeSnapshot, len(*oldMap))
			for k, v := range *oldMap {
				// Also evict default "" entries if default tenant changed
				if !strings.HasPrefix(k, prefix) {
					next[k] = v
				}
			}
			p.themeSnapshots.Store(&next)
		}
	}
	p.mu.RLock()
	hooks := make([]func(string, string), len(p.themeChangeHooks))
	copy(hooks, p.themeChangeHooks)
	p.mu.RUnlock()
	for _, fn := range hooks {
		fn(tid, themeID)
	}
}

func (p *Panel) invalidateAdminBackofficeSnapshot(tenantID string) {
	tid := strings.TrimSpace(tenantID)
	oldMap := p.adminThemeSnapshots.Load()
	if oldMap == nil || len(*oldMap) == 0 {
		return
	}
	if tid == "" {
		empty := make(map[string]*AdminBackofficeSnapshot)
		p.adminThemeSnapshots.Store(&empty)
		return
	}
	next := make(map[string]*AdminBackofficeSnapshot, len(*oldMap))
	for k, v := range *oldMap {
		if k != tid {
			next[k] = v
		}
	}
	p.adminThemeSnapshots.Store(&next)
}

// ============================================================================
// 1. Escape-Aware CSS Lexical Sanitizer, SVG Sanitizer & Extended WCAG Contrast
// ============================================================================

// DecodeAdminCSSEscapes decodes CSS Syntax Level 3 hex backslash escapes (\XXXXXX + optional
// single whitespace, or \<char>) into plain UTF-8 so obfuscated payloads like u\72l( or @\69mport
// cannot evade security checks.
func DecodeAdminCSSEscapes(input string) string {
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
		i++
		if i >= len(input) {
			sb.WriteRune('\uFFFD')
			break
		}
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
		if isAdminHexByte(input[i]) {
			start := i
			for i < len(input) && (i-start) < 6 && isAdminHexByte(input[i]) {
				i++
			}
			val, err := strconv.ParseUint(input[start:i], 16, 32)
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
		r, w := utf8.DecodeRuneInString(input[i:])
		sb.WriteRune(r)
		i += w
	}
	return sb.String()
}

func isAdminHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func stripAdminCSSComments(s string) string {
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

// SanitizeAdminStylesheetCSS validates balanced braces/parens/quotes and blocks external/script
// vectors even when obfuscated with CSS comments or hex backslash escapes.
func SanitizeAdminStylesheetCSS(raw string) (string, error) {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	if len(s) > v16MaxCustomCSSBytes {
		return "", errors.New("admin: custom CSS exceeds 128 KiB limit")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == 0 || (c < 0x20 && c != '\t' && c != '\n' && c != '\r') || c == 0x7f {
			return "", errors.New("admin: custom CSS contains disallowed control bytes")
		}
	}
	lowRaw := strings.ToLower(s)
	for _, htmlTag := range []string{"</style", "<script", "<!--", "-->"} {
		if strings.Contains(lowRaw, htmlTag) {
			return "", fmt.Errorf("admin: custom CSS contains disallowed HTML sequence %q", htmlTag)
		}
	}

	// Lexical balance check over comments and string literals
	braces, parens, brackets := 0, 0, 0
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		if !inSingle && !inDouble && i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return "", errors.New("admin: custom CSS has unclosed /* comment")
			}
			i += end + 3
			continue
		}
		ch := s[i]
		if ch == '\\' {
			i++
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			continue
		}
		switch ch {
		case '{':
			braces++
		case '}':
			braces--
			if braces < 0 {
				return "", errors.New("admin: custom CSS has unbalanced closing brace '}'")
			}
		case '(':
			parens++
		case ')':
			parens--
			if parens < 0 {
				return "", errors.New("admin: custom CSS has unbalanced closing parenthesis ')'")
			}
		case '[':
			brackets++
		case ']':
			brackets--
			if brackets < 0 {
				return "", errors.New("admin: custom CSS has unbalanced closing bracket ']'")
			}
		}
	}
	if inSingle || inDouble {
		return "", errors.New("admin: custom CSS has unterminated string quote")
	}
	if braces != 0 || parens != 0 || brackets != 0 {
		return "", errors.New("admin: custom CSS has unbalanced delimiters")
	}

	decoded := strings.ToLower(DecodeAdminCSSEscapes(stripAdminCSSComments(s)))
	var compact strings.Builder
	compact.Grow(len(decoded))
	for i := 0; i < len(decoded); i++ {
		c := decoded[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			j := i
			for j < len(decoded) && (decoded[j] == ' ' || decoded[j] == '\t' || decoded[j] == '\n' || decoded[j] == '\r') {
				j++
			}
			if j < len(decoded) && (decoded[j] == '(' || decoded[j] == ':') {
				i = j - 1
				continue
			}
		}
		compact.WriteByte(c)
	}
	scanned := compact.String()

	forbidden := []string{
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
	for _, bad := range forbidden {
		if strings.Contains(scanned, bad) {
			return "", fmt.Errorf("admin: custom CSS contains disallowed construct %q", bad)
		}
	}
	return strings.TrimSpace(s), nil
}

func isSafeModernCSSToken(raw string, allowQuotesAndCommas bool) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 320 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return false
		}
		switch c {
		case ';', '{', '}', '\\', '<', '>', '`', '@':
			return false
		}
	}
	low := strings.ToLower(s)
	for _, bad := range []string{"/*", "*/", "//", "url(", "image-set(", "expression(", "javascript:", "vbscript:", "data:", "@import"} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	parens := 0
	inS, inD := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\'':
			if !allowQuotesAndCommas && parens == 0 {
				return false
			}
			if !inD {
				inS = !inS
			}
		case '"':
			if !allowQuotesAndCommas && parens == 0 {
				return false
			}
			if !inS {
				inD = !inD
			}
		case '(':
			if !inS && !inD {
				parens++
				if parens > 6 {
					return false
				}
			}
		case ')':
			if !inS && !inD {
				parens--
				if parens < 0 {
					return false
				}
			}
		default:
			if !inS && !inD {
				isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
				isDigit := c >= '0' && c <= '9'
				isPunct := c == ' ' || c == '#' || c == '-' || c == '_' || c == '.' || c == '%' || c == '+' || c == '/' || c == '*'
				isComma := c == ',' && (allowQuotesAndCommas || parens > 0)
				if !isAlpha && !isDigit && !isPunct && !isComma {
					return false
				}
			}
		}
	}
	return !inS && !inD && parens == 0
}

// SanitizeBrandSVG sanitizes a white-label brand emblem SVG via stdlib encoding/xml allowlist validation,
// rejecting scripts, event handlers (including onbegin/ontoggle), inline style=, <foreignObject>, and external URLs.
func SanitizeBrandSVG(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 16384 {
		return ""
	}
	if err := ValidateAdminSVGBytes([]byte(s)); err != nil {
		return ""
	}
	return s
}

// ComputeExtendedWCAGContrast computes WCAG 2.1 contrast ratio across #RGB, #RRGGBB, rgb(...), and hsl(...) colors.
func ComputeExtendedWCAGContrast(fgColor, bgColor string) (float64, bool) {
	r1, g1, b1, ok1 := parseAdminCSSColorSRGB(fgColor)
	r2, g2, b2, ok2 := parseAdminCSSColorSRGB(bgColor)
	if !ok1 || !ok2 {
		return 0, false
	}
	lum := func(r, g, b uint8) float64 {
		lin := func(v uint8) float64 {
			c := float64(v) / 255.0
			if c <= 0.04045 {
				return c / 12.92
			}
			return math.Pow((c+0.055)/1.055, 2.4)
		}
		return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
	}
	l1, l2 := lum(r1, g1, b1), lum(r2, g2, b2)
	if l2 > l1 {
		l1, l2 = l2, l1
	}
	ratio := math.Round(((l1+0.05)/(l2+0.05))*100) / 100
	return ratio, true
}

func parseAdminCSSColorSRGB(raw string) (uint8, uint8, uint8, bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		switch len(h) {
		case 3, 4:
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		case 6:
		case 8:
			h = h[:6]
		default:
			return 0, 0, 0, false
		}
		rv, err1 := strconv.ParseUint(h[0:2], 16, 8)
		gv, err2 := strconv.ParseUint(h[2:4], 16, 8)
		bv, err3 := strconv.ParseUint(h[4:6], 16, 8)
		if err1 != nil || err2 != nil || err3 != nil {
			return 0, 0, 0, false
		}
		return uint8(rv), uint8(gv), uint8(bv), true
	}
	low := strings.ToLower(s)
	if (strings.HasPrefix(low, "rgb(") || strings.HasPrefix(low, "rgba(")) && strings.HasSuffix(low, ")") {
		inner := low[strings.IndexByte(low, '(')+1 : len(low)-1]
		if sl := strings.IndexByte(inner, '/'); sl >= 0 {
			inner = inner[:sl]
		}
		parts := strings.Fields(strings.ReplaceAll(inner, ",", " "))
		if len(parts) < 3 {
			return 0, 0, 0, false
		}
		parseChan := func(tok string) (uint8, bool) {
			if strings.HasSuffix(tok, "%") {
				f, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
				if err != nil {
					return 0, false
				}
				return uint8(math.Round(math.Max(0, math.Min(100, f)) * 2.55)), true
			}
			f, err := strconv.ParseFloat(tok, 64)
			if err != nil {
				return 0, false
			}
			return uint8(math.Round(math.Max(0, math.Min(255, f)))), true
		}
		r, okR := parseChan(parts[0])
		g, okG := parseChan(parts[1])
		b, okB := parseChan(parts[2])
		return r, g, b, okR && okG && okB
	}
	if (strings.HasPrefix(low, "hsl(") || strings.HasPrefix(low, "hsla(")) && strings.HasSuffix(low, ")") {
		inner := low[strings.IndexByte(low, '(')+1 : len(low)-1]
		if sl := strings.IndexByte(inner, '/'); sl >= 0 {
			inner = inner[:sl]
		}
		parts := strings.Fields(strings.ReplaceAll(inner, ",", " "))
		if len(parts) < 3 || !strings.HasSuffix(parts[1], "%") || !strings.HasSuffix(parts[2], "%") {
			return 0, 0, 0, false
		}
		hTok := strings.TrimSuffix(parts[0], "deg")
		hv, errH := strconv.ParseFloat(hTok, 64)
		sv, errS := strconv.ParseFloat(strings.TrimSuffix(parts[1], "%"), 64)
		lv, errL := strconv.ParseFloat(strings.TrimSuffix(parts[2], "%"), 64)
		if errH != nil || errS != nil || errL != nil {
			return 0, 0, 0, false
		}
		hv = math.Mod(hv, 360)
		if hv < 0 {
			hv += 360
		}
		sat := math.Max(0, math.Min(100, sv)) / 100.0
		lig := math.Max(0, math.Min(100, lv)) / 100.0
		c := (1 - math.Abs(2*lig-1)) * sat
		x := c * (1 - math.Abs(math.Mod(hv/60.0, 2)-1))
		m := lig - c/2
		var r1, g1, b1 float64
		switch {
		case hv < 60:
			r1, g1, b1 = c, x, 0
		case hv < 120:
			r1, g1, b1 = x, c, 0
		case hv < 180:
			r1, g1, b1 = 0, c, x
		case hv < 240:
			r1, g1, b1 = 0, x, c
		case hv < 300:
			r1, g1, b1 = x, 0, c
		default:
			r1, g1, b1 = c, 0, x
		}
		conv := func(v float64) uint8 { return uint8(math.Round(math.Max(0, math.Min(1, v+m)) * 255.0)) }
		return conv(r1), conv(g1), conv(b1), true
	}
	if r, g, b, ok := parseAdminOklchOrOklabSRGB(low); ok {
		return r, g, b, true
	}
	return 0, 0, 0, false
}

func buildStyleContrastChecks(st ThemeGlobalStyles) ([]ThemeContrastCheck, bool) {
	darkBg := firstNonEmptyToken(st.DarkBackgroundColor, "#0b0f19")
	darkSurf := firstNonEmptyToken(st.DarkSurfaceColor, "#111827")
	darkTxt := firstNonEmptyToken(st.DarkTextColor, "#f8fafc")
	darkMuted := firstNonEmptyToken(st.DarkMutedColor, "#cbd5e1")
	darkPrim := firstNonEmptyToken(st.DarkPrimaryColor, "#60a5fa")

	specs := []struct {
		mode string
		fgN  string
		fg   string
		bgN  string
		bg   string
		min  float64
	}{
		{"light", "Text", st.TextColor, "Background", st.BackgroundColor, 4.5},
		{"light", "Text", st.TextColor, "Surface", st.SurfaceColor, 4.5},
		{"light", "Muted", st.MutedColor, "Background", st.BackgroundColor, 4.5},
		{"light", "Primary", st.PrimaryColor, "Background", st.BackgroundColor, 3.0},
		{"dark", "Dark Text", darkTxt, "Dark Background", darkBg, 4.5},
		{"dark", "Dark Text", darkTxt, "Dark Surface", darkSurf, 4.5},
		{"dark", "Dark Muted", darkMuted, "Dark Surface", darkSurf, 4.5},
		{"dark", "Dark Primary", darkPrim, "Dark Background", darkBg, 3.0},
	}
	checks := make([]ThemeContrastCheck, 0, len(specs))
	allPass := true
	for _, s := range specs {
		ratio, ok := ComputeExtendedWCAGContrast(s.fg, s.bg)
		if !ok {
			continue
		}
		pass := ratio >= s.min
		if !pass {
			allPass = false
		}
		checks = append(checks, ThemeContrastCheck{
			Mode:            s.mode,
			ForegroundName:  s.fgN,
			ForegroundColor: s.fg,
			BackgroundName:  s.bgN,
			BackgroundColor: s.bg,
			Ratio:           ratio,
			MinRequired:     s.min,
			Level:           WCAGContrastLevel(ratio),
			Passes:          pass,
		})
	}
	return checks, allPass
}

// AuditTenantThemeContrast evaluates the resolved public theme colors against WCAG 2.1 AA contrast ratios.
func (p *Panel) AuditTenantThemeContrast(tenantID, themeID string, includeDraft bool) ([]ThemeContrastCheck, bool) {
	snap := p.ResolveTenantThemeSnapshot(tenantID, themeID, includeDraft)
	return snap.ContrastChecks, snap.ContrastPasses
}

// ============================================================================
// 2. MountThemeFS, App Overrides & 5-Layer Public Theme Cascade + Snapshots
// ============================================================================

type rawgoPortableThemeJSON struct {
	Schema  string `json:"$schema,omitempty"`
	Version int    `json:"version"`
	Title   string `json:"title,omitempty"`
	RawGo   struct {
		Schema       string   `json:"schema,omitempty"`
		ID           string   `json:"id,omitempty"`
		Title        string   `json:"title,omitempty"`
		Description  string   `json:"description,omitempty"`
		ThemeVersion string   `json:"version,omitempty"`
		Author       string   `json:"author,omitempty"`
		Parent       string   `json:"parent,omitempty"`
		PaletteTone  string   `json:"palette_tone,omitempty"`
		Tags         []string `json:"tags,omitempty"`
		Tokens       struct {
			Shared map[string]string `json:"shared,omitempty"`
			Light  map[string]string `json:"light,omitempty"`
			Dark   map[string]string `json:"dark,omitempty"`
		} `json:"tokens,omitempty"`
	} `json:"$rawgo,omitempty"`
	Settings struct {
		Layout struct {
			ContentSize string `json:"contentSize,omitempty"`
			WideSize    string `json:"wideSize,omitempty"`
		} `json:"layout,omitempty"`
		Color struct {
			Palette []struct {
				Slug  string `json:"slug"`
				Name  string `json:"name"`
				Color string `json:"color"`
			} `json:"palette,omitempty"`
		} `json:"color,omitempty"`
		Typography struct {
			FontFamilies []struct {
				Slug       string `json:"slug"`
				Name       string `json:"name"`
				FontFamily string `json:"fontFamily"`
			} `json:"fontFamilies,omitempty"`
		} `json:"typography,omitempty"`
	} `json:"settings,omitempty"`
	Styles struct {
		Color struct {
			Background string `json:"background,omitempty"`
			Text       string `json:"text,omitempty"`
		} `json:"color,omitempty"`
		Typography struct {
			FontFamily string `json:"fontFamily,omitempty"`
			FontSize   string `json:"fontSize,omitempty"`
			LineHeight string `json:"lineHeight,omitempty"`
		} `json:"typography,omitempty"`
	} `json:"styles,omitempty"`
}

// MountThemeFS loads a developer theme directory or embed.FS (containing theme.json, style.css,
// templates/*.html, parts/*.html, patterns/*.json) onto the Panel with full child-theme support.
func (p *Panel) MountThemeFS(id string, fsys fs.FS) (ThemeSpec, error) {
	if fsys == nil {
		return ThemeSpec{}, errors.New("admin: nil theme fs.FS")
	}
	spec := ThemeSpec{
		ID:           ThemeSlugify(id),
		BlockTheme:   true,
		Files:        make(map[string]string),
		BinaryAssets: make(map[string][]byte),
		Meta:         make(map[string]string),
		ThemeFS:      fsys,
	}
	var extractedBladeCSS []string
	var total int64
	err := fs.WalkDir(fsys, ".", func(relPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if relPath == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("admin: symlink %q denied in theme FS", relPath)
		}
		if d.IsDir() {
			if strings.HasPrefix(path.Base(relPath), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(path.Base(relPath), ".") || strings.HasSuffix(relPath, ".go") {
			return nil
		}
		raw, err := fs.ReadFile(fsys, relPath)
		if err != nil {
			return err
		}
		maxFileLimit := 1024 * 1024
		if strings.HasPrefix(relPath, "assets/") {
			maxFileLimit = v16MaxThemeAssetBytes
		}
		if len(raw) > maxFileLimit {
			return fmt.Errorf("admin: theme file %q exceeds size limit", relPath)
		}
		total += int64(len(raw))
		if total > 12*1024*1024 {
			return errors.New("admin: mounted theme FS exceeds 12 MiB")
		}
		if strings.HasPrefix(relPath, "assets/") {
			if err := ValidateAdminThemeAssetBytes(relPath, raw); err != nil {
				return err
			}
			subKey := strings.TrimPrefix(relPath, "assets/")
			spec.BinaryAssets[subKey] = append([]byte(nil), raw...)
			return nil
		}
		if relPath == "style.css" {
			cleanCSS, err := SanitizeAndRewriteAdminThemeCSS(string(raw), "", "")
			if err != nil {
				return err
			}
			spec.Files["style.css"] = cleanCSS
			parseWPStyleCSSHeader(cleanCSS, &spec)
			return nil
		}
		if relPath == "theme.json" {
			spec.Files["theme.json"] = string(raw)
			var doc rawgoPortableThemeJSON
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("admin: invalid theme.json in %q: %w", id, err)
			}
			if spec.ID == "" && doc.RawGo.ID != "" {
				spec.ID = Slugify(doc.RawGo.ID)
			}
			if doc.RawGo.Title != "" {
				spec.Title = doc.RawGo.Title
			} else if doc.Title != "" && spec.Title == "" {
				spec.Title = doc.Title
			}
			if doc.RawGo.Description != "" {
				spec.Description = doc.RawGo.Description
			}
			if doc.RawGo.ThemeVersion != "" {
				spec.Version = doc.RawGo.ThemeVersion
			}
			if doc.RawGo.Author != "" {
				spec.Author = doc.RawGo.Author
			}
			if doc.RawGo.Parent != "" {
				spec.ChildOf = Slugify(doc.RawGo.Parent)
			}
			if doc.RawGo.PaletteTone != "" {
				spec.PaletteTone = doc.RawGo.PaletteTone
			}
			if len(doc.RawGo.Tags) > 0 {
				spec.Tags = append([]string(nil), doc.RawGo.Tags...)
			}
			return nil
		}
		if relPath == "layout.blade.html" || relPath == "index.blade.html" ||
			strings.HasPrefix(relPath, "templates/") || strings.HasPrefix(relPath, "layouts/") ||
			strings.HasPrefix(relPath, "parts/") || strings.HasPrefix(relPath, "components/") ||
			strings.HasPrefix(relPath, "patterns/") {
			extCSS, cleaned := ExtractAdminBladeThemeHeaderAndStyles(string(raw), &spec)
			if extCSS != "" {
				safeCSS, err := SanitizeAndRewriteAdminThemeCSS(extCSS, "", "")
				if err != nil {
					return err
				}
				extractedBladeCSS = append(extractedBladeCSS, safeCSS)
			}
			spec.Files[relPath] = cleaned
		}
		return nil
	})
	if err != nil {
		return ThemeSpec{}, err
	}
	if len(extractedBladeCSS) > 0 {
		joined := strings.Join(extractedBladeCSS, "\n")
		if spec.Files["style.css"] != "" {
			spec.Files["style.css"] = spec.Files["style.css"] + "\n" + joined
		} else {
			spec.Files["style.css"] = joined
		}
	}
	if spec.ID == "" {
		spec.ID = Slugify(spec.Title)
	}
	if spec.ID == "" {
		return ThemeSpec{}, errors.New("admin: mounted theme requires a non-empty ID or theme.json id")
	}
	spec = enrichThemeDefaults(spec)
	p.RegisterTheme(spec)
	return spec, nil
}

// SetAppThemeOverrides updates Layer 4 (Application/MVC Programmatic Overrides) and atomically
// invalidates all compiled public theme snapshots.
func (p *Panel) SetAppThemeOverrides(ov ThemeAppOverrides) error {
	if strings.TrimSpace(ov.AdditionalCSS) != "" {
		clean, err := SanitizeAdminStylesheetCSS(ov.AdditionalCSS)
		if err != nil {
			return err
		}
		ov.AdditionalCSS = clean
	}
	p.mu.Lock()
	p.appThemeOverrides = cloneThemeAppOverrides(ov)
	p.mu.Unlock()
	p.invalidateTenantThemeSnapshots("", "")
	return nil
}

// GetAppThemeOverrides returns a copy of Layer 4 Application/MVC Programmatic Overrides.
func (p *Panel) GetAppThemeOverrides() ThemeAppOverrides {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return cloneThemeAppOverrides(p.appThemeOverrides)
}

// ResolveTenantThemeSnapshot returns the immutable precompiled AdminThemeSnapshot for
// (tenantID, themeID, includeDraft). On hot-path cache hits, it performs a single atomic.Pointer.Load()
// with zero mutex locking, zero DB queries, and zero CSS string formatting.
func (p *Panel) ResolveTenantThemeSnapshot(tenantID, themeID string, includeDraft bool) *AdminThemeSnapshot {
	tid := strings.TrimSpace(tenantID)
	reqTheme := ThemeSlugify(themeID)
	key := v16SnapKey(tid, reqTheme, includeDraft)

	if cur := p.themeSnapshots.Load(); cur != nil {
		if snap, ok := (*cur)[key]; ok {
			return snap
		}
	}

	resolvedTheme := p.lookupThemeForTenant(tid, reqTheme)
	snap := p.compileTenantThemeSnapshot(tid, resolvedTheme.ID, includeDraft)

	p.mu.Lock()
	oldMap := p.themeSnapshots.Load()
	initCap := 2
	if oldMap != nil {
		initCap += len(*oldMap)
	}
	nextMap := make(map[string]*AdminThemeSnapshot, initCap)
	if oldMap != nil {
		for k, v := range *oldMap {
			nextMap[k] = v
		}
	}
	nextMap[key] = snap
	nextMap[v16SnapKey(tid, resolvedTheme.ID, includeDraft)] = snap
	p.themeSnapshots.Store(&nextMap)
	p.mu.Unlock()
	return snap
}

func v16SnapKey(tid, themeID string, includeDraft bool) string {
	d := "0"
	if includeDraft {
		d = "1"
	}
	return tid + "|" + themeID + "|" + d
}

func (p *Panel) lookupThemeForTenant(tid, reqThemeID string) ThemeSpec {
	installed := p.ListInstalledThemes(tid)
	if reqThemeID != "" {
		for _, th := range installed {
			if th.ID == reqThemeID {
				return th
			}
		}
		for _, cat := range CatalogThemes() {
			if cat.ID == reqThemeID {
				return enrichThemeDefaults(cat)
			}
		}
	}
	return p.ActiveThemeForTenant(tid)
}

func (p *Panel) resolveTenantThemeChain(tid, leafThemeID string) ([]ThemeSpec, string) {
	installed := p.ListInstalledThemes(tid)
	byID := make(map[string]ThemeSpec, len(installed)+8)
	for _, cat := range CatalogThemes() {
		byID[cat.ID] = enrichThemeDefaults(cat)
	}
	for _, th := range installed {
		byID[th.ID] = th
	}
	curID := ThemeSlugify(leafThemeID)
	if curID == "" {
		curID = p.ActiveThemeForTenant(tid).ID
	}
	seen := make(map[string]bool, v16MaxInheritDepth+1)
	var rev []ThemeSpec
	for depth := 0; depth <= v16MaxInheritDepth; depth++ {
		if seen[curID] {
			break
		}
		seen[curID] = true
		th, ok := byID[curID]
		if !ok {
			if depth == 0 {
				th = p.ActiveThemeForTenant(tid)
				rev = append(rev, th)
			}
			break
		}
		rev = append(rev, th)
		parent := Slugify(th.ChildOf)
		if parent == "" {
			break
		}
		curID = parent
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	parentID := ""
	if len(rev) >= 2 {
		parentID = rev[len(rev)-2].ID
	}
	return rev, parentID
}

func applyThemeJSONBytesToStyles(raw []byte, cur *ThemeGlobalStyles) {
	if len(raw) == 0 || cur == nil {
		return
	}
	var doc rawgoPortableThemeJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return
	}
	if doc.Settings.Layout.ContentSize != "" {
		cur.ContentSize = doc.Settings.Layout.ContentSize
	}
	if doc.Settings.Layout.WideSize != "" {
		cur.WideSize = doc.Settings.Layout.WideSize
	}
	for _, c := range doc.Settings.Color.Palette {
		switch Slugify(c.Slug) {
		case "base", "background":
			cur.BackgroundColor = c.Color
		case "surface":
			cur.SurfaceColor = c.Color
		case "contrast", "text", "foreground":
			cur.TextColor = c.Color
		case "muted", "secondary":
			cur.MutedColor = c.Color
		case "primary", "accent":
			cur.PrimaryColor = c.Color
		case "primary-hover", "accent-hover":
			cur.PrimaryHoverColor = c.Color
		case "border":
			cur.BorderColor = c.Color
		}
	}
	if doc.Styles.Color.Background != "" && !strings.HasPrefix(doc.Styles.Color.Background, "var(") {
		cur.BackgroundColor = doc.Styles.Color.Background
	}
	if doc.Styles.Color.Text != "" && !strings.HasPrefix(doc.Styles.Color.Text, "var(") {
		cur.TextColor = doc.Styles.Color.Text
	}
	for _, ff := range doc.Settings.Typography.FontFamilies {
		switch Slugify(ff.Slug) {
		case "body", "system", "sans":
			cur.FontFamilyBody = ff.FontFamily
		case "heading", "serif", "display":
			cur.FontFamilyHeading = ff.FontFamily
		case "monospace", "mono":
			cur.FontFamilyMono = ff.FontFamily
		}
	}
	if doc.Styles.Typography.FontSize != "" && !strings.HasPrefix(doc.Styles.Typography.FontSize, "var(") {
		cur.BaseFontSize = doc.Styles.Typography.FontSize
	}
	if doc.Styles.Typography.LineHeight != "" {
		cur.LineHeight = doc.Styles.Typography.LineHeight
	}

	// Apply $rawgo extended tokens (light, dark, shared)
	applyTokenPair := func(m map[string]string, isDark bool) {
		for k, v := range m {
			key := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(k), "-light"), "-dark")
			val := strings.TrimSpace(v)
			if val == "" {
				continue
			}
			switch key {
			case "--raw-bg":
				if isDark {
					cur.DarkBackgroundColor = val
				} else {
					cur.BackgroundColor = val
				}
			case "--raw-surface":
				if isDark {
					cur.DarkSurfaceColor = val
				} else {
					cur.SurfaceColor = val
				}
			case "--raw-text":
				if isDark {
					cur.DarkTextColor = val
				} else {
					cur.TextColor = val
				}
			case "--raw-muted":
				if isDark {
					cur.DarkMutedColor = val
				} else {
					cur.MutedColor = val
				}
			case "--raw-primary":
				if isDark {
					cur.DarkPrimaryColor = val
				} else {
					cur.PrimaryColor = val
				}
			case "--raw-primary-hover":
				if isDark {
					cur.DarkPrimaryHoverColor = val
				} else {
					cur.PrimaryHoverColor = val
				}
			case "--raw-border":
				if isDark {
					cur.DarkBorderColor = val
				} else {
					cur.BorderColor = val
				}
			default:
				if strings.HasPrefix(key, "--raw-") {
					if cur.CustomTokens == nil {
						cur.CustomTokens = make(map[string]string)
					}
					cur.CustomTokens[strings.TrimSpace(k)] = val
				}
			}
		}
	}
	applyTokenPair(doc.RawGo.Tokens.Light, false)
	applyTokenPair(doc.RawGo.Tokens.Dark, true)
	for k, v := range doc.RawGo.Tokens.Shared {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		switch key {
		case "--raw-font-sans":
			cur.FontFamilyBody = val
		case "--raw-font-heading":
			cur.FontFamilyHeading = val
		case "--raw-font-mono":
			cur.FontFamilyMono = val
		case "--raw-container-md":
			cur.ContentSize = val
		case "--raw-container-xl":
			cur.WideSize = val
		case "--raw-text-base":
			cur.BaseFontSize = val
		case "--raw-leading-normal":
			cur.LineHeight = val
		case "--raw-radius-md":
			cur.RadiusMd = val
		case "--raw-space-4":
			cur.SpaceUnit = val
		default:
			if strings.HasPrefix(key, "--raw-") && isSafeModernCSSToken(val, true) {
				if cur.CustomTokens == nil {
					cur.CustomTokens = make(map[string]string)
				}
				cur.CustomTokens[key] = val
			}
		}
	}
}

func applyAppOverridesToStyles(ov ThemeAppOverrides, cur *ThemeGlobalStyles) {
	if ov.BackgroundColor != "" {
		cur.BackgroundColor = ov.BackgroundColor
	}
	if ov.SurfaceColor != "" {
		cur.SurfaceColor = ov.SurfaceColor
	}
	if ov.TextColor != "" {
		cur.TextColor = ov.TextColor
	}
	if ov.MutedColor != "" {
		cur.MutedColor = ov.MutedColor
	}
	if ov.PrimaryColor != "" {
		cur.PrimaryColor = ov.PrimaryColor
	}
	if ov.PrimaryHoverColor != "" {
		cur.PrimaryHoverColor = ov.PrimaryHoverColor
	}
	if ov.BorderColor != "" {
		cur.BorderColor = ov.BorderColor
	}
	if ov.DarkBackgroundColor != "" {
		cur.DarkBackgroundColor = ov.DarkBackgroundColor
	}
	if ov.DarkSurfaceColor != "" {
		cur.DarkSurfaceColor = ov.DarkSurfaceColor
	}
	if ov.DarkTextColor != "" {
		cur.DarkTextColor = ov.DarkTextColor
	}
	if ov.DarkMutedColor != "" {
		cur.DarkMutedColor = ov.DarkMutedColor
	}
	if ov.DarkPrimaryColor != "" {
		cur.DarkPrimaryColor = ov.DarkPrimaryColor
	}
	if ov.DarkPrimaryHoverColor != "" {
		cur.DarkPrimaryHoverColor = ov.DarkPrimaryHoverColor
	}
	if ov.DarkBorderColor != "" {
		cur.DarkBorderColor = ov.DarkBorderColor
	}
	if ov.FontFamilyBody != "" {
		cur.FontFamilyBody = ov.FontFamilyBody
	}
	if ov.FontFamilyHeading != "" {
		cur.FontFamilyHeading = ov.FontFamilyHeading
	}
	if ov.FontFamilyMono != "" {
		cur.FontFamilyMono = ov.FontFamilyMono
	}
	if ov.ContentSize != "" {
		cur.ContentSize = ov.ContentSize
	}
	if ov.WideSize != "" {
		cur.WideSize = ov.WideSize
	}
	if ov.BaseFontSize != "" {
		cur.BaseFontSize = ov.BaseFontSize
	}
	if ov.LineHeight != "" {
		cur.LineHeight = ov.LineHeight
	}
	if ov.RadiusMd != "" {
		cur.RadiusMd = ov.RadiusMd
	}
	mergeSafeCustomTokens := func(src map[string]string, suffix string) {
		for k, v := range src {
			ck := strings.TrimSpace(k)
			cv := strings.TrimSpace(v)
			if strings.HasPrefix(ck, "--raw-") && isSafeModernCSSToken(cv, true) {
				if suffix != "" && !strings.HasSuffix(ck, "-light") && !strings.HasSuffix(ck, "-dark") {
					ck += suffix
				}
				if cur.CustomTokens == nil {
					cur.CustomTokens = make(map[string]string)
				}
				cur.CustomTokens[ck] = cv
			}
		}
	}
	mergeSafeCustomTokens(ov.SharedTokens, "")
	mergeSafeCustomTokens(ov.LightTokens, "-light")
	mergeSafeCustomTokens(ov.DarkTokens, "-dark")
}

func mergeSavedGlobalStylesLayer(saved ThemeGlobalStyles, cur *ThemeGlobalStyles) {
	if saved.BackgroundColor != "" {
		cur.BackgroundColor = saved.BackgroundColor
	}
	if saved.SurfaceColor != "" {
		cur.SurfaceColor = saved.SurfaceColor
	}
	if saved.TextColor != "" {
		cur.TextColor = saved.TextColor
	}
	if saved.MutedColor != "" {
		cur.MutedColor = saved.MutedColor
	}
	if saved.PrimaryColor != "" {
		cur.PrimaryColor = saved.PrimaryColor
	}
	if saved.PrimaryHoverColor != "" {
		cur.PrimaryHoverColor = saved.PrimaryHoverColor
	}
	if saved.BorderColor != "" {
		cur.BorderColor = saved.BorderColor
	}
	if saved.DarkBackgroundColor != "" {
		cur.DarkBackgroundColor = saved.DarkBackgroundColor
	}
	if saved.DarkSurfaceColor != "" {
		cur.DarkSurfaceColor = saved.DarkSurfaceColor
	}
	if saved.DarkTextColor != "" {
		cur.DarkTextColor = saved.DarkTextColor
	}
	if saved.DarkMutedColor != "" {
		cur.DarkMutedColor = saved.DarkMutedColor
	}
	if saved.DarkPrimaryColor != "" {
		cur.DarkPrimaryColor = saved.DarkPrimaryColor
	}
	if saved.DarkPrimaryHoverColor != "" {
		cur.DarkPrimaryHoverColor = saved.DarkPrimaryHoverColor
	}
	if saved.DarkBorderColor != "" {
		cur.DarkBorderColor = saved.DarkBorderColor
	}
	if saved.FontFamilyBody != "" {
		cur.FontFamilyBody = saved.FontFamilyBody
	}
	if saved.FontFamilyHeading != "" {
		cur.FontFamilyHeading = saved.FontFamilyHeading
	}
	if saved.FontFamilyMono != "" {
		cur.FontFamilyMono = saved.FontFamilyMono
	}
	if saved.ContentSize != "" {
		cur.ContentSize = saved.ContentSize
	}
	if saved.WideSize != "" {
		cur.WideSize = saved.WideSize
	}
	if saved.BaseFontSize != "" {
		cur.BaseFontSize = saved.BaseFontSize
	}
	if saved.LineHeight != "" {
		cur.LineHeight = saved.LineHeight
	}
	if saved.RadiusMd != "" {
		cur.RadiusMd = saved.RadiusMd
	}
	if saved.SpaceUnit != "" {
		cur.SpaceUnit = saved.SpaceUnit
	}
	if saved.ColorSchemeMode != "" {
		cur.ColorSchemeMode = saved.ColorSchemeMode
	}
	cur.HeaderTaglineVisible = saved.HeaderTaglineVisible
	if saved.FooterCreditText != "" {
		cur.FooterCreditText = saved.FooterCreditText
	}
	for k, v := range saved.CustomTokens {
		if strings.HasPrefix(k, "--raw-") && isSafeModernCSSToken(v, true) {
			if cur.CustomTokens == nil {
				cur.CustomTokens = make(map[string]string)
			}
			cur.CustomTokens[k] = v
		}
	}
}

func (p *Panel) compileTenantThemeSnapshot(tid, themeID string, includeDraft bool) *AdminThemeSnapshot {
	chain, parentID := p.resolveTenantThemeChain(tid, themeID)
	leaf := ThemeSpec{ID: themeID, PaletteTone: "light"}
	if len(chain) > 0 {
		leaf = chain[len(chain)-1]
	}

	// Layer 1: Base Defaults (seeded from root parent tone, then refined along Parent -> Child)
	baseSpec := leaf
	if len(chain) > 0 {
		baseSpec = chain[0]
	}
	resolvedStyles := DefaultThemeGlobalStyles(baseSpec)
	resolvedStyles.ThemeID = leaf.ID
	resolvedStyles.TenantID = tid

	templates := make(map[string]string)
	parts := make(map[string]string)
	components := make(map[string]string)
	patterns := make(map[string]string)
	binaryAssets := make(map[string][]byte)
	var themeStyleSheets []string
	chainIDs := make([]string, 0, len(chain))

	// Layers 2 -> 3: Parent Theme -> Child Theme
	for idx, th := range chain {
		chainIDs = append(chainIDs, th.ID)
		if idx > 0 {
			// Apply child theme's PaletteTone/FontStack defaults if child specifies them and no theme.json overrides
			if th.PaletteTone != "" && th.PaletteTone != chain[idx-1].PaletteTone {
				toneDefaults := DefaultThemeGlobalStyles(th)
				resolvedStyles.BackgroundColor = toneDefaults.BackgroundColor
				resolvedStyles.SurfaceColor = toneDefaults.SurfaceColor
				resolvedStyles.TextColor = toneDefaults.TextColor
				resolvedStyles.MutedColor = toneDefaults.MutedColor
				resolvedStyles.PrimaryColor = toneDefaults.PrimaryColor
				resolvedStyles.PrimaryHoverColor = toneDefaults.PrimaryHoverColor
				resolvedStyles.BorderColor = toneDefaults.BorderColor
			}
			if th.FontStack != "" {
				resolvedStyles.FontFamilyBody = sanitizeCSSFontStack(th.FontStack, resolvedStyles.FontFamilyBody)
			}
		}
		for ak, av := range th.BinaryAssets {
			binaryAssets[ak] = av
		}
		for fk, fv := range th.Files {
			switch {
			case fk == "theme.json":
				applyThemeJSONBytesToStyles([]byte(fv), &resolvedStyles)
			case fk == "style.css":
				if clean, err := SanitizeAndRewriteAdminThemeCSS(fv, "/assets/_themes", th.ID); err == nil && clean != "" {
					themeStyleSheets = append(themeStyleSheets, clean)
				}
			case fk == "layout.blade.html" || fk == "index.blade.html":
				templates[fk] = fv
			case strings.HasPrefix(fk, "templates/") || strings.HasPrefix(fk, "layouts/"):
				templates[strings.TrimPrefix(strings.TrimPrefix(fk, "templates/"), "layouts/")] = fv
			case strings.HasPrefix(fk, "parts/"):
				parts[strings.TrimPrefix(fk, "parts/")] = fv
			case strings.HasPrefix(fk, "components/"):
				components[strings.TrimPrefix(fk, "components/")] = fv
			case strings.HasPrefix(fk, "patterns/"):
				patterns[strings.TrimPrefix(fk, "patterns/")] = fv
			}
		}
		// Check persisted GlobalStyles on parent theme if child has not overridden yet
		if idx < len(chain)-1 && p.cms != nil {
			parentKey := globalStylesKey(tid, th.ID)
			p.cms.mu.RLock()
			if parentGS, ok := p.cms.GlobalStyles[parentKey]; ok {
				mergeSavedGlobalStylesLayer(parentGS, &resolvedStyles)
			}
			p.cms.mu.RUnlock()
		}
	}

	// Layer 4: Application / MVC Programmatic Overrides
	appOv := p.GetAppThemeOverrides()
	applyAppOverridesToStyles(appOv, &resolvedStyles)
	for k, v := range appOv.Templates {
		templates[strings.TrimPrefix(k, "templates/")] = v
	}
	for k, v := range appOv.Parts {
		parts[strings.TrimPrefix(k, "parts/")] = v
	}
	if strings.TrimSpace(appOv.AdditionalCSS) != "" {
		if clean, err := SanitizeAdminStylesheetCSS(appOv.AdditionalCSS); err == nil && clean != "" {
			themeStyleSheets = append(themeStyleSheets, clean)
		}
	}

	// Layer 5: Persisted Admin Customizations (Global Styles + FSE Templates + Customizer Published/Draft)
	var additionalCSS string
	if p.cms != nil {
		gsKey := globalStylesKey(tid, leaf.ID)
		custKey := v13TenantKey(tid, leaf.ID)
		// V39: prepare block-type hook state before taking the CMS read lock (applied lock-free below).
		bhState := p.prepareBlockTypeHookState(tid)
		tplHookCtx := func(kind, slug string) BlockHookContext {
			hc := BlockHookContext{TenantID: tid, Kind: kind, TargetKey: kind + ":" + slug}
			if kind == "template_part" {
				hc.Container = "core/template-part"
			}
			return hc
		}
		p.cms.mu.RLock()
		if savedGS, ok := p.cms.GlobalStyles[gsKey]; ok {
			mergeSavedGlobalStylesLayer(savedGS, &resolvedStyles)
		}
		for _, pt := range p.ListRegisteredBlockTemplates() {
			rendered := strings.TrimSpace(pt.HTML)
			if rendered == "" && len(pt.Blocks) > 0 {
				rendered = RenderBlocksHTML(bhState.applyOrSame(tplHookCtx(firstNonEmpty(pt.Kind, "template"), pt.Slug), pt.Blocks))
			}
			if rendered != "" {
				if pt.Kind == "template_part" {
					if _, hasThemePart := parts[pt.Slug+".html"]; !hasThemePart {
						parts[pt.Slug+".html"] = rendered
					}
				} else {
					if _, hasThemeTpl := templates[pt.Slug+".html"]; !hasThemeTpl {
						templates[pt.Slug+".html"] = rendered
					}
				}
			}
		}
		for _, tplRec := range p.cms.AppearanceTemplates {
			if tplRec.TenantID == tid && tplRec.ThemeID == leaf.ID {
				rendered := strings.TrimSpace(tplRec.HTML)
				if rendered == "" && len(tplRec.Blocks) > 0 {
					rendered = RenderBlocksHTML(bhState.applyOrSame(tplHookCtx(firstNonEmpty(tplRec.Kind, "template"), tplRec.Slug), tplRec.Blocks))
				}
				if rendered != "" {
					if tplRec.Kind == "template_part" {
						parts[tplRec.Slug+".html"] = rendered
					} else {
						templates[tplRec.Slug+".html"] = rendered
					}
				}
			}
		}
		if savedCust, ok := p.cms.AppearanceCustomizer[custKey]; ok {
			additionalCSS = savedCust.AdditionalCSS
			if includeDraft && savedCust.DraftChangeset != nil {
				d := savedCust.DraftChangeset
				if d.BackgroundColor != "" {
					resolvedStyles.BackgroundColor = d.BackgroundColor
				}
				if d.SurfaceColor != "" {
					resolvedStyles.SurfaceColor = d.SurfaceColor
				}
				if d.TextColor != "" {
					resolvedStyles.TextColor = d.TextColor
				}
				if d.PrimaryColor != "" {
					resolvedStyles.PrimaryColor = d.PrimaryColor
				}
				if d.DarkBackgroundColor != "" {
					resolvedStyles.DarkBackgroundColor = d.DarkBackgroundColor
				}
				if d.DarkSurfaceColor != "" {
					resolvedStyles.DarkSurfaceColor = d.DarkSurfaceColor
				}
				if d.DarkTextColor != "" {
					resolvedStyles.DarkTextColor = d.DarkTextColor
				}
				if d.DarkPrimaryColor != "" {
					resolvedStyles.DarkPrimaryColor = d.DarkPrimaryColor
				}
				if d.ColorSchemeMode != "" {
					resolvedStyles.ColorSchemeMode = d.ColorSchemeMode
				}
				if d.FontFamilyBody != "" {
					resolvedStyles.FontFamilyBody = d.FontFamilyBody
				}
				if d.FontFamilyHeading != "" {
					resolvedStyles.FontFamilyHeading = d.FontFamilyHeading
				}
				if d.BaseFontSize != "" {
					resolvedStyles.BaseFontSize = d.BaseFontSize
				}
				if d.LineHeight != "" {
					resolvedStyles.LineHeight = d.LineHeight
				}
				if d.ContentSize != "" {
					resolvedStyles.ContentSize = d.ContentSize
				}
				if d.WideSize != "" {
					resolvedStyles.WideSize = d.WideSize
				}
				if d.RadiusMd != "" {
					resolvedStyles.RadiusMd = d.RadiusMd
				}
				resolvedStyles.HeaderTaglineVisible = d.DisplayHeaderText
				if strings.TrimSpace(d.FooterCreditText) != "" {
					resolvedStyles.FooterCreditText = strings.TrimSpace(d.FooterCreditText)
				}
				additionalCSS = d.AdditionalCSS
			}
		}
		p.cms.mu.RUnlock()
	}

	fallbackBase := DefaultThemeGlobalStyles(leaf)
	resolvedStyles = normalizeThemeGlobalStyles(resolvedStyles, fallbackBase)

	// Assemble deterministic 8-layer CSS
	var cssBuilder strings.Builder
	if p.cfg.BaseStylesheetProvider != nil {
		if baseCSS := strings.TrimSpace(p.cfg.BaseStylesheetProvider()); baseCSS != "" {
			cssBuilder.WriteString(baseCSS)
			cssBuilder.WriteByte('\n')
		}
	}
	cssBuilder.WriteString(CompileThemeGlobalStylesCSS(resolvedStyles))
	cssBuilder.WriteString(CompileV29ThemePresetAndSectionStylesCSS(resolvedStyles, p.SectionStyleVariations(tid, leaf.ID)))
	if vtCSS := p.CompileV31CrossDocumentViewTransitionsCSS(tid); vtCSS != "" {
		cssBuilder.WriteString(vtCSS)
	}
	if fontCSS := p.CompileFontLibraryCSS(tid, leaf.ID, ""); fontCSS != "" {
		cssBuilder.WriteString(fontCSS)
	}

	if len(themeStyleSheets) > 0 {
		cssBuilder.WriteString("\n@layer themes {\n")
		for _, sheet := range themeStyleSheets {
			cssBuilder.WriteString(sheet)
			cssBuilder.WriteByte('\n')
		}
		cssBuilder.WriteString("}\n")
	}

	var overrideBlocks []string
	if strings.TrimSpace(additionalCSS) != "" {
		if safe, err := SanitizeAdminStylesheetCSS(additionalCSS); err == nil && safe != "" {
			overrideBlocks = append(overrideBlocks, "/* Customizer Additional CSS */\n"+safe)
		}
	}
	if pluginCSS := p.compileActivePluginsPublicCSS(tid); pluginCSS != "" {
		overrideBlocks = append(overrideBlocks, "/* Active Plugins Public Styles */\n"+pluginCSS)
	}
	if len(overrideBlocks) > 0 {
		cssBuilder.WriteString("\n@layer overrides {\n")
		cssBuilder.WriteString(strings.Join(overrideBlocks, "\n"))
		cssBuilder.WriteString("\n}\n")
	}

	finalCSS := cssBuilder.String()
	finalBytes := []byte(finalCSS)
	sum := sha256.Sum256(finalBytes)
	shaHex := hex.EncodeToString(sum[:])
	shortHash := shaHex[:12]

	var gzBuf bytes.Buffer
	if gzW, err := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed); err == nil {
		_, _ = gzW.Write(finalBytes)
		_ = gzW.Close()
	}

	checks, passes := buildStyleContrastChecks(resolvedStyles)

	return &AdminThemeSnapshot{
		TenantID:           tid,
		ThemeID:            leaf.ID,
		ParentThemeID:      parentID,
		InheritanceChain:   chainIDs,
		IsDraft:            includeDraft,
		CSS:                finalCSS,
		CSSBytes:           finalBytes,
		GzipBytes:          gzBuf.Bytes(),
		SHA256Hex:          shaHex,
		ETag:               `"sha256-` + shortHash + `"`,
		VersionHash:        shortHash,
		ResolvedStyles:     resolvedStyles,
		ResolvedTemplates:  templates,
		ResolvedParts:      parts,
		ResolvedComponents: components,
		ResolvedPatterns:   patterns,
		ResolvedAssets:     binaryAssets,
		ContrastChecks:     checks,
		ContrastPasses:     passes,
		CompiledAt:         time.Now().UTC(),
	}
}

// ServePublicThemeStylesheetHTTP serves the precompiled tenant theme stylesheet from the lock-free
// atomic snapshot with strong SHA-256 ETag, 304 Not Modified, and gzip negotiation.
func (p *Panel) ServePublicThemeStylesheetHTTP(w http.ResponseWriter, r *http.Request, tenantID, themeID string, includeDraft bool) {
	snap := p.ResolveTenantThemeSnapshot(tenantID, themeID, includeDraft)
	applyAdminSecurityHeaders(w, p.prefix, true)
	h := w.Header()
	h.Set("Content-Type", "text/css; charset=utf-8")
	h.Set("Vary", "Accept-Encoding")
	h.Set("ETag", snap.ETag)
	if includeDraft {
		h.Set("Cache-Control", "private, no-store")
	} else if r != nil && r.URL.Query().Get("ver") == snap.VersionHash {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=300, must-revalidate")
	}
	if r != nil && adminETagMatches(r.Header.Get("If-None-Match"), snap.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	payload := snap.CSSBytes
	if r != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && len(snap.GzipBytes) > 0 {
		h.Set("Content-Encoding", "gzip")
		payload = snap.GzipBytes
	}
	w.WriteHeader(http.StatusOK)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
}

func adminETagMatches(inm, etag string) bool {
	trimmed := strings.TrimSpace(inm)
	if trimmed == "" {
		return false
	}
	if trimmed == "*" {
		return true
	}
	for _, item := range strings.Split(trimmed, ",") {
		cand := strings.TrimPrefix(strings.TrimSpace(item), "W/")
		if cand == etag {
			return true
		}
	}
	return false
}

// ============================================================================
// 3. Theme Revisions, 1-Click Reset, Rollback & Deterministic Zip/Dir Export
// ============================================================================

func (p *Panel) appendThemeRevision(tid, themeID string, pr *Principal, summary string) {
	if p.cms == nil {
		return
	}
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	gs := p.GetThemeGlobalStyles(tid, thID)
	cust := p.GetCustomizerState(tid, thID, false)
	key := v13TenantKey(tid, thID)

	var authorID, authorName string
	if pr != nil {
		authorID = pr.ID
		authorName = pr.Name
	}
	seq := p.themeRevSeq.Add(1)

	p.cms.mu.Lock()
	p.cms.ensureV13MapsLocked()
	p.cms.ensureV16MapsLocked()
	var fileOverrides map[string]string
	if rec, ok := p.cms.AppearanceThemes[key]; ok && len(rec.FileOverrides) > 0 {
		fileOverrides = maps2(rec.FileOverrides)
	}
	rev := ThemeRevisionRecord{
		RevisionID:    fmt.Sprintf("threv_%d_%d", time.Now().UTC().UnixMilli(), seq),
		ThemeID:       thID,
		TenantID:      tid,
		CreatedAt:     time.Now().UTC(),
		AuthorID:      authorID,
		AuthorName:    authorName,
		Summary:       summary,
		GlobalStyles:  gs,
		AdditionalCSS: cust.AdditionalCSS,
		FileOverrides: fileOverrides,
	}
	revs := append(p.cms.AppearanceRevisions[key], rev)
	if len(revs) > v16MaxRetainedRevisions {
		revs = append([]ThemeRevisionRecord(nil), revs[len(revs)-v16MaxRetainedRevisions:]...)
	}
	p.cms.AppearanceRevisions[key] = revs
	_ = p.cms.persistLocked()
	p.cms.mu.Unlock()
}

// ListThemeRevisions returns chronological customization revisions for (tenantID, themeID), newest first.
func (p *Panel) ListThemeRevisions(tenantID, themeID string) []ThemeRevisionRecord {
	if p.cms == nil {
		return nil
	}
	tid := strings.TrimSpace(tenantID)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	key := v13TenantKey(tid, thID)
	p.cms.mu.RLock()
	src := p.cms.AppearanceRevisions[key]
	out := make([]ThemeRevisionRecord, len(src))
	for i := range src {
		// Reverse order (newest first)
		rev := src[len(src)-1-i]
		rev.FileOverrides = maps2(rev.FileOverrides)
		rev.GlobalStyles.CustomTokens = maps2(rev.GlobalStyles.CustomTokens)
		out[i] = rev
	}
	p.cms.mu.RUnlock()
	return out
}

// RollbackThemeRevision restores persisted Global Styles, Customizer AdditionalCSS, and file overrides
// to the target revisionID, invalidating compiled snapshots immediately.
func (p *Panel) RollbackThemeRevision(ctx context.Context, pr *Principal, themeID, revisionID string) (ThemeRevisionRecord, error) {
	if err := p.checkCapability(ctx, pr, "theme.rollback", "themes", "edit_theme_options"); err != nil {
		return ThemeRevisionRecord{}, err
	}
	if p.cms == nil {
		return ThemeRevisionRecord{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	key := v13TenantKey(tid, thID)
	gsKey := globalStylesKey(tid, thID)

	p.cms.mu.Lock()
	p.cms.ensureV13MapsLocked()
	p.cms.ensureV16MapsLocked()
	var target *ThemeRevisionRecord
	for i := range p.cms.AppearanceRevisions[key] {
		if p.cms.AppearanceRevisions[key][i].RevisionID == strings.TrimSpace(revisionID) {
			cp := p.cms.AppearanceRevisions[key][i]
			target = &cp
			break
		}
	}
	if target == nil {
		p.cms.mu.Unlock()
		return ThemeRevisionRecord{}, ErrNotFound
	}
	if p.cms.GlobalStyles == nil {
		p.cms.GlobalStyles = make(map[string]ThemeGlobalStyles)
	}
	restoredGS := target.GlobalStyles
	restoredGS.UpdatedAt = time.Now().UTC()
	p.cms.GlobalStyles[gsKey] = restoredGS

	cust := p.cms.AppearanceCustomizer[key]
	cust.ThemeID = thID
	cust.TenantID = tid
	cust.Status = "published"
	cust.AdditionalCSS = target.AdditionalCSS
	cust.DraftChangeset = nil
	cust.UpdatedAt = time.Now().UTC()
	p.cms.AppearanceCustomizer[key] = cust

	if rec, ok := p.cms.AppearanceThemes[key]; ok {
		rec.FileOverrides = maps2(target.FileOverrides)
		rec.UpdatedAt = time.Now().UTC()
		p.cms.AppearanceThemes[key] = rec
	}

	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return ThemeRevisionRecord{}, err
	}
	p.cms.mu.Unlock()

	p.appendThemeRevision(tid, thID, pr, "Rollback to "+target.RevisionID)
	p.invalidateTenantThemeSnapshots(tid, thID)
	p.v10InvalidateTags(ctx, []string{"theme:active", "site"})
	_ = p.recordAudit(ctx, pr, "theme.revision.rollback", "themes", thID, fmt.Sprintf("Rolled back theme %q to revision %s", thID, target.RevisionID), nil)
	return *target, nil
}

// ResetThemeCustomizations performs a 1-click reset of all Layer 5 Admin customizations
// (Global Styles, Customizer draft & published AdditionalCSS, and Theme Editor file overrides)
// back to the clean developer theme (Layers 1..4).
func (p *Panel) ResetThemeCustomizations(ctx context.Context, pr *Principal, themeID string) error {
	if err := p.checkCapability(ctx, pr, "theme.reset_all", "themes", "edit_theme_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	thID := Slugify(themeID)
	if thID == "" {
		thID = p.ActiveThemeForTenant(tid).ID
	}
	key := v13TenantKey(tid, thID)
	gsKey := globalStylesKey(tid, thID)

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV13MapsLocked()
		p.cms.ensureV16MapsLocked()
		delete(p.cms.GlobalStyles, gsKey)
		delete(p.cms.AppearanceCustomizer, key)
		if rec, ok := p.cms.AppearanceThemes[key]; ok && rec.CustomSpec == nil {
			rec.FileOverrides = nil
			p.cms.AppearanceThemes[key] = rec
		}
		for tplKey, tpl := range p.cms.AppearanceTemplates {
			if tpl.TenantID == tid && tpl.ThemeID == thID {
				delete(p.cms.AppearanceTemplates, tplKey)
			}
		}
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return err
		}
		p.cms.mu.Unlock()
	}

	p.appendThemeRevision(tid, thID, pr, "Reset all theme customizations to defaults")
	p.invalidateTenantThemeSnapshots(tid, thID)
	p.v10InvalidateTags(ctx, []string{"theme:active", "site"})
	_ = p.recordAudit(ctx, pr, "theme.customizations.reset", "themes", thID, fmt.Sprintf("Reset all customizations for theme %q", thID), nil)
	return nil
}

// ExportThemeBundleFiles collects the resolved, Git-ready files (theme.json, style.css,
// templates/*.html, parts/*.html, patterns/*.json) for (tenantID, themeID).
func (p *Panel) ExportThemeBundleFiles(tenantID, themeID string) (string, map[string][]byte, error) {
	tid := strings.TrimSpace(tenantID)
	snap := p.ResolveTenantThemeSnapshot(tid, themeID, false)
	th := p.lookupThemeForTenant(tid, snap.ThemeID)
	slug := Slugify(th.ID)
	if slug == "" {
		slug = "rawgo-theme"
	}

	themeJSON, err := p.ExportThemeJSON(tid, th.ID)
	if err != nil {
		return "", nil, err
	}
	files := map[string][]byte{
		"theme.json": append(themeJSON, '\n'),
	}

	// Build clean version-controllable style.css with WP header + theme rules + Customizer AdditionalCSS
	var styleBuf strings.Builder
	fmt.Fprintf(&styleBuf, "/*\nTheme Name: %s\nText Domain: %s\nVersion: %s\nAuthor: %s\nDescription: %s\n",
		sanitizeWPHeaderLine(th.Title), slug, firstNonEmptyToken(th.Version, "1.0.0"),
		sanitizeWPHeaderLine(firstNonEmptyToken(th.Author, "RawGo Studio")),
		sanitizeWPHeaderLine(th.Description))
	if th.ChildOf != "" {
		fmt.Fprintf(&styleBuf, "Template: %s\n", Slugify(th.ChildOf))
	}
	styleBuf.WriteString("*/\n")

	baseFiles := p.GetThemeFiles(tid, th.ID)
	if rawStyle := strings.TrimSpace(baseFiles["style.css"]); rawStyle != "" {
		// Strip existing header comment and any previously exported @layer overrides block to stay idempotent
		bodyOnly := stripExportedOverridesBlock(stripLeadingBlockComment(rawStyle))
		if bodyOnly != "" {
			styleBuf.WriteByte('\n')
			styleBuf.WriteString(bodyOnly)
			styleBuf.WriteByte('\n')
		}
	}
	cust := p.GetCustomizerState(tid, th.ID, false)
	if strings.TrimSpace(cust.AdditionalCSS) != "" {
		if safe, err := SanitizeAdminStylesheetCSS(cust.AdditionalCSS); err == nil && safe != "" {
			styleBuf.WriteString("\n/* RawGo Customizer Overrides */\n@layer overrides {\n")
			styleBuf.WriteString(safe)
			styleBuf.WriteString("\n}\n")
		}
	}
	files["style.css"] = []byte(styleBuf.String())

	for rel, content := range baseFiles {
		if rel == "style.css" || rel == "theme.json" || strings.TrimSpace(content) == "" {
			continue
		}
		files[rel] = []byte(content)
	}
	for k, v := range snap.ResolvedTemplates {
		clean := strings.TrimPrefix(k, "templates/")
		if clean == "layout.blade.html" || clean == "index.blade.html" {
			files[clean] = []byte(v)
		} else if clean != "" && strings.TrimSpace(v) != "" {
			files["templates/"+clean] = []byte(v)
		}
	}
	for k, v := range snap.ResolvedParts {
		clean := strings.TrimPrefix(k, "parts/")
		if clean != "" && strings.TrimSpace(v) != "" {
			files["parts/"+clean] = []byte(v)
		}
	}
	for k, v := range snap.ResolvedComponents {
		clean := strings.TrimPrefix(k, "components/")
		if clean != "" && strings.TrimSpace(v) != "" {
			files["components/"+clean] = []byte(v)
		}
	}
	for k, v := range snap.ResolvedPatterns {
		clean := strings.TrimPrefix(k, "patterns/")
		if clean != "" && strings.TrimSpace(v) != "" {
			files["patterns/"+clean] = []byte(v)
		}
	}
	for ak, av := range snap.ResolvedAssets {
		clean := strings.TrimPrefix(ak, "assets/")
		if clean != "" && len(av) > 0 {
			files["assets/"+clean] = append([]byte(nil), av...)
		}
	}
	return slug, files, nil
}

func stripExportedOverridesBlock(css string) string {
	marker := "/* RawGo Customizer Overrides */"
	if idx := strings.Index(css, marker); idx >= 0 {
		return strings.TrimSpace(css[:idx])
	}
	return strings.TrimSpace(css)
}

// ExportThemeOverlayFiles exports ONLY the clean Git-friendly overlay delta (theme.json tokens,
// customizer.css, and operator-customized FSE templates/parts) without duplicating inherited parent
// files or clobbering developer Blade layouts.
func (p *Panel) ExportThemeOverlayFiles(tenantID, themeID string) (string, map[string][]byte, error) {
	tid := strings.TrimSpace(tenantID)
	snap := p.ResolveTenantThemeSnapshot(tid, themeID, false)
	th := p.lookupThemeForTenant(tid, snap.ThemeID)
	slug := Slugify(th.ID)
	if slug == "" {
		slug = "rawgo-theme"
	}
	themeJSON, err := p.ExportThemeJSON(tid, th.ID)
	if err != nil {
		return "", nil, err
	}
	files := map[string][]byte{
		"theme.json": append(themeJSON, '\n'),
	}
	cust := p.GetCustomizerState(tid, th.ID, false)
	if strings.TrimSpace(cust.AdditionalCSS) != "" {
		if safe, err := SanitizeAdminStylesheetCSS(cust.AdditionalCSS); err == nil && safe != "" {
			files["customizer.css"] = []byte("/* RawGo Customizer Overrides */\n@layer overrides {\n" + safe + "\n}\n")
		}
	}
	if p.cms != nil {
		key := v13TenantKey(tid, th.ID)
		p.cms.mu.RLock()
		if rec, ok := p.cms.AppearanceThemes[key]; ok {
			for fk, fv := range rec.FileOverrides {
				if fk != "theme.json" && strings.TrimSpace(fv) != "" {
					files[fk] = []byte(fv)
				}
			}
		}
		for _, tplRec := range p.cms.AppearanceTemplates {
			if tplRec.TenantID == tid && tplRec.ThemeID == th.ID {
				rendered := strings.TrimSpace(tplRec.HTML)
				if rendered == "" && len(tplRec.Blocks) > 0 {
					rendered = RenderBlocksHTML(tplRec.Blocks)
				}
				if rendered != "" {
					if tplRec.Kind == "template_part" {
						files["parts/"+tplRec.Slug+".html"] = []byte(rendered + "\n")
					} else {
						files["templates/"+tplRec.Slug+".html"] = []byte(rendered + "\n")
					}
				}
			}
		}
		p.cms.mu.RUnlock()
	}
	return slug, files, nil
}

// ExportThemeBundleZip exports the resolved theme + Admin customizations as a byte-for-byte
// deterministic .zip package ready for Git archival or 1-click upload on another instance.
func (p *Panel) ExportThemeBundleZip(tenantID, themeID string) ([]byte, error) {
	slug, files, err := p.ExportThemeBundleFiles(tenantID, themeID)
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
	for _, rel := range keys {
		hdr := &zip.FileHeader{
			Name:     slug + "/" + rel,
			Method:   zip.Deflate,
			Modified: v16DeterministicZipTime,
		}
		hdr.SetMode(0o644)
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := fw.Write(files[rel]); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExportThemeToDir writes the resolved theme files deterministically to outDir on disk (standalone mode).
func (p *Panel) ExportThemeToDir(tenantID, themeID, outDir string) error {
	return p.ExportThemeToDirWithMode(tenantID, themeID, outDir, "standalone")
}

// ExportThemeToDirWithMode writes either "overlay" (sparse Git customization delta) or "standalone"
// (complete self-contained theme bundle) deterministically to outDir on disk.
func (p *Panel) ExportThemeToDirWithMode(tenantID, themeID, outDir, mode string) error {
	var (
		files map[string][]byte
		err   error
	)
	if strings.EqualFold(strings.TrimSpace(mode), "overlay") {
		_, files, err = p.ExportThemeOverlayFiles(tenantID, themeID)
	} else {
		_, files, err = p.ExportThemeBundleFiles(tenantID, themeID)
	}
	if err != nil {
		return err
	}
	absDir, err := filepath.Abs(strings.TrimSpace(outDir))
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rel := range keys {
		dest := filepath.Join(absDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, files[rel], 0o644); err != nil {
			return err
		}
	}
	return nil
}

func sanitizeWPHeaderLine(s string) string {
	s = strings.ReplaceAll(s, "*/", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func stripLeadingBlockComment(css string) string {
	trimmed := strings.TrimSpace(css)
	if strings.HasPrefix(trimmed, "/*") {
		if end := strings.Index(trimmed[2:], "*/"); end >= 0 {
			return strings.TrimSpace(trimmed[2+end+2:])
		}
	}
	return trimmed
}

// ============================================================================
// 4. Admin Back-Office White-Labeling, Modes & Compiled Snapshot
// ============================================================================

func normalizeAdminThemeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "dark":
		return "dark"
	case "system", "auto":
		return "system"
	case "high-contrast", "contrast":
		return "high-contrast"
	default:
		return "light"
	}
}

// GetWhiteLabelConfig returns the resolved AdminWhiteLabelConfig for tenantID, layering persisted
// tenant overrides in CMSState over programmatic Panel Config.WhiteLabel defaults.
func (p *Panel) GetWhiteLabelConfig(tenantID string) AdminWhiteLabelConfig {
	tid := strings.TrimSpace(tenantID)
	out := cloneWhiteLabelConfig(p.cfg.WhiteLabel)
	out.TenantID = tid
	if out.BrandTitle == "" {
		out.BrandTitle = firstNonEmptyToken(p.cfg.BrandTitle, "RawGo Admin")
	}
	if out.DefaultThemeMode == "" {
		out.DefaultThemeMode = "light"
	} else {
		out.DefaultThemeMode = normalizeAdminThemeMode(out.DefaultThemeMode)
	}
	out.LogoSVG = SanitizeBrandSVG(out.LogoSVG)

	if p.cms != nil {
		p.cms.mu.RLock()
		saved, ok := p.cms.AdminWhiteLabel[tid]
		if !ok && tid == "" {
			saved, ok = p.cms.AdminWhiteLabel["default"]
		}
		p.cms.mu.RUnlock()
		if ok {
			mergeWhiteLabelLayer(&out, saved)
		}
	}
	return out
}

func mergeWhiteLabelLayer(dst *AdminWhiteLabelConfig, src AdminWhiteLabelConfig) {
	if strings.TrimSpace(src.BrandTitle) != "" {
		dst.BrandTitle = strings.TrimSpace(src.BrandTitle)
	}
	if strings.TrimSpace(src.LogoMonogram) != "" {
		dst.LogoMonogram = truncateRunes(strings.TrimSpace(src.LogoMonogram), 4)
	}
	if svg := SanitizeBrandSVG(src.LogoSVG); svg != "" {
		dst.LogoSVG = svg
	}
	if strings.TrimSpace(src.LoginHeading) != "" {
		dst.LoginHeading = strings.TrimSpace(src.LoginHeading)
	}
	if strings.TrimSpace(src.FooterLeftText) != "" {
		dst.FooterLeftText = strings.TrimSpace(src.FooterLeftText)
	}
	if strings.TrimSpace(src.FooterRightText) != "" {
		dst.FooterRightText = strings.TrimSpace(src.FooterRightText)
	}
	if src.HideRawGoBranding {
		dst.HideRawGoBranding = true
	}
	if strings.TrimSpace(src.DefaultThemeMode) != "" {
		dst.DefaultThemeMode = normalizeAdminThemeMode(src.DefaultThemeMode)
	}
	setSafe := func(target *string, val string) {
		if v := strings.TrimSpace(val); v != "" && isSafeModernCSSToken(v, false) {
			*target = v
		}
	}
	setSafe(&dst.PrimaryColor, src.PrimaryColor)
	setSafe(&dst.PrimaryHoverColor, src.PrimaryHoverColor)
	setSafe(&dst.ChromeBg, src.ChromeBg)
	setSafe(&dst.ChromeSubBg, src.ChromeSubBg)
	setSafe(&dst.SurfaceColor, src.SurfaceColor)
	setSafe(&dst.CanvasColor, src.CanvasColor)
	setSafe(&dst.TextColor, src.TextColor)
	setSafe(&dst.BorderColor, src.BorderColor)

	for k, v := range src.CustomTokens {
		ck := strings.TrimSpace(k)
		cv := strings.TrimSpace(v)
		if (strings.HasPrefix(ck, "--wp-") || strings.HasPrefix(ck, "--raw-") || strings.HasPrefix(ck, "--gb-")) && isSafeModernCSSToken(cv, true) {
			if dst.CustomTokens == nil {
				dst.CustomTokens = make(map[string]string)
			}
			dst.CustomTokens[ck] = cv
		}
	}
	if strings.TrimSpace(src.CustomAdminCSS) != "" {
		if safe, err := SanitizeAdminStylesheetCSS(src.CustomAdminCSS); err == nil {
			dst.CustomAdminCSS = safe
		}
	}
	if !src.UpdatedAt.IsZero() {
		dst.UpdatedAt = src.UpdatedAt
	}
}

// SaveWhiteLabelConfig validates and persists tenant Admin white-labeling & token overrides.
func (p *Panel) SaveWhiteLabelConfig(ctx context.Context, pr *Principal, in AdminWhiteLabelConfig) (AdminWhiteLabelConfig, error) {
	if err := p.checkCapability(ctx, pr, "white_label.save", "settings", "manage_options"); err != nil {
		return AdminWhiteLabelConfig{}, err
	}
	if strings.TrimSpace(in.CustomAdminCSS) != "" {
		clean, err := SanitizeAdminStylesheetCSS(in.CustomAdminCSS)
		if err != nil {
			return AdminWhiteLabelConfig{}, err
		}
		in.CustomAdminCSS = clean
	}
	if strings.TrimSpace(in.LogoSVG) != "" && SanitizeBrandSVG(in.LogoSVG) == "" {
		return AdminWhiteLabelConfig{}, errors.New("admin: LogoSVG must be a clean inline <svg>...</svg> without scripts, event handlers, or external URLs")
	}

	tid := effectiveTenantID(pr, true)
	clean := AdminWhiteLabelConfig{
		TenantID:          tid,
		HideRawGoBranding: in.HideRawGoBranding,
		UpdatedAt:         time.Now().UTC(),
	}
	mergeWhiteLabelLayer(&clean, in)

	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV16MapsLocked()
		p.cms.AdminWhiteLabel[tid] = clean
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return AdminWhiteLabelConfig{}, err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateAdminBackofficeSnapshot(tid)
	_ = p.recordAudit(ctx, pr, "admin.white_label.saved", "settings", "white-label", "Updated Admin White-Labeling & Back-Office Theme", nil)
	return p.GetWhiteLabelConfig(tid), nil
}

// ResetWhiteLabelConfig clears persisted tenant Admin white-labeling back to Config.WhiteLabel defaults.
func (p *Panel) ResetWhiteLabelConfig(ctx context.Context, pr *Principal) (AdminWhiteLabelConfig, error) {
	if err := p.checkCapability(ctx, pr, "white_label.reset", "settings", "manage_options"); err != nil {
		return AdminWhiteLabelConfig{}, err
	}
	tid := effectiveTenantID(pr, true)
	if p.cms != nil {
		p.cms.mu.Lock()
		p.cms.ensureV16MapsLocked()
		delete(p.cms.AdminWhiteLabel, tid)
		if err := p.cms.persistLocked(); err != nil {
			p.cms.mu.Unlock()
			return AdminWhiteLabelConfig{}, err
		}
		p.cms.mu.Unlock()
	}
	p.invalidateAdminBackofficeSnapshot(tid)
	_ = p.recordAudit(ctx, pr, "admin.white_label.reset", "settings", "white-label", "Reset Admin White-Labeling to defaults", nil)
	return p.GetWhiteLabelConfig(tid), nil
}

// ResolveAdminBackofficeSnapshot returns the precompiled Admin back-office theme snapshot lock-free via atomic.Pointer.
func (p *Panel) ResolveAdminBackofficeSnapshot(tenantID string) *AdminBackofficeSnapshot {
	tid := strings.TrimSpace(tenantID)
	if cur := p.adminThemeSnapshots.Load(); cur != nil {
		if snap, ok := (*cur)[tid]; ok {
			return snap
		}
	}

	wl := p.GetWhiteLabelConfig(tid)
	var b strings.Builder
	b.WriteString("@layer base, components, themes, overrides;\n")
	b.WriteString("@layer overrides {\n  :root:not([data-rg-admin-mode=\"high-contrast\"]) {\n")
	writeTok := func(name, val string) {
		if strings.TrimSpace(val) != "" && isSafeModernCSSToken(val, true) {
			fmt.Fprintf(&b, "    %s: %s;\n", name, strings.TrimSpace(val))
		}
	}
	writeTok("--wp-primary", wl.PrimaryColor)
	writeTok("--gb-accent", wl.PrimaryColor)
	writeTok("--raw-primary", wl.PrimaryColor)
	writeTok("--wp-primary-hover", wl.PrimaryHoverColor)
	writeTok("--gb-accent-hover", wl.PrimaryHoverColor)
	writeTok("--raw-primary-hover", wl.PrimaryHoverColor)
	writeTok("--wp-chrome", wl.ChromeBg)
	writeTok("--wp-chrome-sub", wl.ChromeSubBg)

	if len(wl.CustomTokens) > 0 {
		keys := make([]string, 0, len(wl.CustomTokens))
		for k := range wl.CustomTokens {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			writeTok(k, wl.CustomTokens[k])
		}
	}
	b.WriteString("  }\n")
	// Scope surface/canvas/text/border overrides to the matching theme mode so light brand surfaces
	// never blind dark-mode or high-contrast operators.
	hasSurfaceOverrides := strings.TrimSpace(wl.SurfaceColor) != "" ||
		strings.TrimSpace(wl.CanvasColor) != "" ||
		strings.TrimSpace(wl.TextColor) != "" ||
		strings.TrimSpace(wl.BorderColor) != ""
	if hasSurfaceOverrides {
		if wl.DefaultThemeMode == "dark" {
			b.WriteString("  :root[data-rg-admin-mode=\"dark\"] {\n")
		} else {
			b.WriteString("  :root:not([data-rg-admin-mode=\"dark\"]):not([data-rg-admin-mode=\"high-contrast\"]) {\n")
		}
		writeTok("--wp-surface", wl.SurfaceColor)
		writeTok("--wp-canvas", wl.CanvasColor)
		writeTok("--wp-text", wl.TextColor)
		writeTok("--wp-border", wl.BorderColor)
		b.WriteString("  }\n")
	}
	if strings.TrimSpace(wl.CustomAdminCSS) != "" {
		b.WriteString("  ")
		b.WriteString(wl.CustomAdminCSS)
		b.WriteByte('\n')
	}
	b.WriteString("}\n")

	cssStr := b.String()
	cssBytes := []byte(cssStr)
	sum := sha256.Sum256(cssBytes)
	shortHash := hex.EncodeToString(sum[:])[:12]

	// Contrast check on Admin Primary vs Surface and Text vs Surface
	surf := firstNonEmptyToken(wl.SurfaceColor, "#ffffff")
	txt := firstNonEmptyToken(wl.TextColor, "#1d2327")
	prim := firstNonEmptyToken(wl.PrimaryColor, "#2271b1")
	var checks []ThemeContrastCheck
	allPass := true
	if r1, ok := ComputeExtendedWCAGContrast(txt, surf); ok {
		pass := r1 >= 4.5
		if !pass {
			allPass = false
		}
		checks = append(checks, ThemeContrastCheck{
			Mode: "admin", ForegroundName: "Admin Text", ForegroundColor: txt,
			BackgroundName: "Admin Surface", BackgroundColor: surf,
			Ratio: r1, MinRequired: 4.5, Level: WCAGContrastLevel(r1), Passes: pass,
		})
	}
	if r2, ok := ComputeExtendedWCAGContrast("#ffffff", prim); ok {
		pass := r2 >= 3.0
		if !pass {
			allPass = false
		}
		checks = append(checks, ThemeContrastCheck{
			Mode: "admin", ForegroundName: "Primary Button Text", ForegroundColor: "#ffffff",
			BackgroundName: "Admin Primary", BackgroundColor: prim,
			Ratio: r2, MinRequired: 3.0, Level: WCAGContrastLevel(r2), Passes: pass,
		})
	}

	snap := &AdminBackofficeSnapshot{
		TenantID:       tid,
		CSS:            cssStr,
		CSSBytes:       cssBytes,
		ETag:           `"sha256-` + shortHash + `"`,
		VersionHash:    shortHash,
		WhiteLabel:     wl,
		ContrastChecks: checks,
		ContrastPasses: allPass,
		CompiledAt:     time.Now().UTC(),
	}

	p.mu.Lock()
	oldMap := p.adminThemeSnapshots.Load()
	initCap := 1
	if oldMap != nil {
		initCap += len(*oldMap)
	}
	nextMap := make(map[string]*AdminBackofficeSnapshot, initCap)
	if oldMap != nil {
		for k, v := range *oldMap {
			nextMap[k] = v
		}
	}
	nextMap[tid] = snap
	p.adminThemeSnapshots.Store(&nextMap)
	p.mu.Unlock()
	return snap
}

// RenderBrandEmblemHTML renders the tenant's white-labeled SVG/monogram emblem or the default RawGo emblem.
func (p *Panel) RenderBrandEmblemHTML(tenantID string, size int) string {
	if p == nil {
		return rawgoBrandEmblemSVG(size)
	}
	wl := p.ResolveAdminBackofficeSnapshot(tenantID).WhiteLabel
	if wl.LogoSVG != "" {
		return wl.LogoSVG
	}
	mono := wl.LogoMonogram
	if mono == "" && wl.HideRawGoBranding && wl.BrandTitle != "" {
		r, _ := utf8.DecodeRuneInString(wl.BrandTitle)
		if r != utf8.RuneError {
			mono = strings.ToUpper(string(r))
		}
	}
	if mono != "" {
		return fmt.Sprintf(`<svg class="rg-brand-emblem" width="%d" height="%d" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><rect x="1.5" y="1.5" width="21" height="21" rx="5" fill="currentColor" opacity="0.16"/><rect x="1.5" y="1.5" width="21" height="21" rx="5" fill="none" stroke="currentColor" stroke-width="1.5"/><text x="12" y="16.5" text-anchor="middle" font-size="11" font-weight="700" fill="currentColor">%s</text></svg>`,
			size, size, html.EscapeString(mono))
	}
	return rawgoBrandEmblemSVG(size)
}

func (p *Panel) serveAdminThemeStylesheetHTTP(w http.ResponseWriter, r *http.Request) {
	tid := ""
	if r != nil {
		tid = strings.TrimSpace(r.URL.Query().Get("tenant"))
		if tid == "" {
			if pr, err := p.resolvePrincipal(r); err == nil && pr != nil {
				tid = effectiveTenantID(pr, false)
			}
		}
	}
	snap := p.ResolveAdminBackofficeSnapshot(tid)
	applyAdminSecurityHeaders(w, p.prefix, true)
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("ETag", snap.ETag)
	if r != nil && r.URL.Query().Get("ver") == snap.VersionHash {
		w.Header().Set("Cache-Control", "public, max-age=3600, must-revalidate")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r != nil && adminETagMatches(r.Header.Get("If-None-Match"), snap.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write(snap.CSSBytes)
	}
}

// ============================================================================
// 5. Template Part & FSE Slot Execution Helper for PublicSiteHandler
// ============================================================================

// ExecuteThemeTemplateSlots substitutes safe structural placeholders ({{site_title}},
// {{site_tagline}}, {{home_url}}, {{nav_primary}}, {{nav_footer}}, {{header_widgets}},
// {{content}}, {{sidebar_primary}}, {{footer_widgets}}, {{footer_credit}}) inside a sanitized
// FSE template or template part while blocking raw <script> or event-handler injection.
func ExecuteThemeTemplateSlots(rawTemplate string, slots map[string]string) string {
	trimmed := strings.TrimSpace(rawTemplate)
	if trimmed == "" {
		return ""
	}
	if !isSafeFSETemplateMarkup(trimmed) {
		return ""
	}
	out := trimmed
	for k, v := range slots {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
		out = strings.ReplaceAll(out, "{{ "+k+" }}", v)
		out = strings.ReplaceAll(out, "{{ $"+k+" }}", v)
		out = strings.ReplaceAll(out, "{!! $"+k+" !!}", v)
	}
	return out
}

func firstNonEmptyToken(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func cloneThemeAppOverrides(in ThemeAppOverrides) ThemeAppOverrides {
	cp := in
	cp.SharedTokens = maps2(in.SharedTokens)
	cp.LightTokens = maps2(in.LightTokens)
	cp.DarkTokens = maps2(in.DarkTokens)
	cp.Templates = maps2(in.Templates)
	cp.Parts = maps2(in.Parts)
	return cp
}

func cloneWhiteLabelConfig(in AdminWhiteLabelConfig) AdminWhiteLabelConfig {
	cp := in
	cp.CustomTokens = maps2(in.CustomTokens)
	return cp
}
