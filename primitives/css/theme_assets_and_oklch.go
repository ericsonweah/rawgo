package css

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"strconv"
	"strings"
)

var allowedThemeAssetExtensions = map[string]bool{
	".woff2": true,
	".woff":  true,
	".ttf":   true,
	".otf":   true,
	".svg":   true,
	".png":   true,
	".webp":  true,
	".jpg":   true,
	".jpeg":  true,
	".gif":   true,
	".avif":  true,
	".js":    true,
	".mjs":   true,
	".css":   true,
	".json":  true,
}

var allowedCSSURLAssetExtensions = map[string]bool{
	".woff2": true,
	".woff":  true,
	".ttf":   true,
	".otf":   true,
	".svg":   true,
	".png":   true,
	".webp":  true,
	".jpg":   true,
	".jpeg":  true,
	".gif":   true,
	".avif":  true,
}

var allowedSVGElements = map[string]bool{
	"svg":            true,
	"g":              true,
	"path":           true,
	"circle":         true,
	"ellipse":        true,
	"rect":           true,
	"line":           true,
	"polyline":       true,
	"polygon":        true,
	"defs":           true,
	"lineargradient": true,
	"radialgradient": true,
	"stop":           true,
	"clippath":       true,
	"mask":           true,
	"symbol":         true,
	"title":          true,
	"desc":           true,
	"text":           true,
	"tspan":          true,
}

var allowedSVGAttributes = map[string]bool{
	"xmlns":             true,
	"viewbox":           true,
	"width":             true,
	"height":            true,
	"x":                 true,
	"y":                 true,
	"x1":                true,
	"y1":                true,
	"x2":                true,
	"y2":                true,
	"cx":                true,
	"cy":                true,
	"r":                 true,
	"rx":                true,
	"ry":                true,
	"d":                 true,
	"points":            true,
	"fill":              true,
	"fill-rule":         true,
	"fill-opacity":      true,
	"stroke":            true,
	"stroke-width":      true,
	"stroke-linecap":    true,
	"stroke-linejoin":   true,
	"stroke-dasharray":  true,
	"stroke-dashoffset": true,
	"stroke-miterlimit": true,
	"stroke-opacity":    true,
	"opacity":           true,
	"transform":         true,
	"clip-path":         true,
	"clip-rule":         true,
	"offset":            true,
	"stop-color":        true,
	"stop-opacity":      true,
	"gradientunits":     true,
	"gradienttransform": true,
	"preserveaspectratio": true,
	"id":                true,
	"class":             true,
	"role":              true,
	"aria-label":        true,
	"aria-hidden":       true,
	"focusable":         true,
	"text-anchor":       true,
	"dominant-baseline": true,
	"font-size":         true,
	"font-weight":       true,
	"font-family":       true,
	"letter-spacing":    true,
}

// ValidateSVGBytes validates an SVG payload using stdlib encoding/xml against a strict
// element and attribute allowlist (rejecting scripts, event handlers, style attributes,
// foreignObject, entities/DOCTYPE, processing instructions, and external URLs).
func ValidateSVGBytes(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || len(trimmed) > MaxThemeSingleFileBytes {
		return fmt.Errorf("%w: empty or oversized SVG asset", ErrInvalidThemePack)
	}
	lowRaw := strings.ToLower(string(trimmed))
	if strings.Contains(lowRaw, "<!doctype") || strings.Contains(lowRaw, "<!entity") {
		return fmt.Errorf("%w: XML DOCTYPE/ENTITY forbidden in SVG", ErrInvalidThemePack)
	}
	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = true
	sawRoot := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: invalid SVG XML: %v", ErrInvalidThemePack, err)
		}
		switch t := tok.(type) {
		case xml.ProcInst:
			if !strings.EqualFold(t.Target, "xml") {
				return fmt.Errorf("%w: disallowed XML processing instruction %q in SVG", ErrInvalidThemePack, t.Target)
			}
		case xml.Directive:
			return fmt.Errorf("%w: XML directives forbidden in SVG", ErrInvalidThemePack)
		case xml.StartElement:
			tag := strings.ToLower(strings.TrimSpace(t.Name.Local))
			if !sawRoot {
				if tag != "svg" {
					return fmt.Errorf("%w: SVG root must be <svg>, got <%s>", ErrInvalidThemePack, tag)
				}
				sawRoot = true
			}
			if !allowedSVGElements[tag] {
				return fmt.Errorf("%w: disallowed SVG element <%s>", ErrInvalidThemePack, tag)
			}
			for _, attr := range t.Attr {
				attrName := strings.ToLower(strings.TrimSpace(attr.Name.Local))
				if attr.Name.Space != "" && !strings.EqualFold(attr.Name.Space, "xmlns") && attrName != "xmlns" {
					if strings.EqualFold(attr.Name.Space, "http://www.w3.org/2000/svg") {
						// Default SVG namespace attribute
					} else {
						return fmt.Errorf("%w: disallowed namespaced SVG attribute %s:%s", ErrInvalidThemePack, attr.Name.Space, attrName)
					}
				}
				if strings.HasPrefix(attrName, "on") || attrName == "style" || attrName == "href" {
					return fmt.Errorf("%w: disallowed SVG attribute %q", ErrInvalidThemePack, attrName)
				}
				if !allowedSVGAttributes[attrName] && !strings.HasPrefix(attrName, "data-") {
					return fmt.Errorf("%w: unsupported SVG attribute %q", ErrInvalidThemePack, attrName)
				}
				valLow := strings.ToLower(strings.TrimSpace(attr.Value))
				if strings.Contains(valLow, "javascript:") || strings.Contains(valLow, "vbscript:") || strings.Contains(valLow, "data:") {
					return fmt.Errorf("%w: unsafe URI in SVG attribute %q", ErrInvalidThemePack, attrName)
				}
				if strings.Contains(valLow, "url(") {
					if !strings.HasPrefix(valLow, "url(#") || strings.ContainsAny(valLow, ":/\\\"'") {
						return fmt.Errorf("%w: external url() forbidden in SVG attribute %q", ErrInvalidThemePack, attrName)
					}
				}
			}
		}
	}
	if !sawRoot {
		return fmt.Errorf("%w: missing <svg> root element", ErrInvalidThemePack)
	}
	return nil
}

// ValidateThemeAssetBytes validates a theme static asset's extension and magic bytes.
func ValidateThemeAssetBytes(relPath string, data []byte) error {
	clean := strings.TrimPrefix(strings.TrimSpace(relPath), "assets/")
	if clean == "" || !fs.ValidPath(clean) {
		return fmt.Errorf("%w: invalid theme asset path %q", ErrInvalidThemePack, relPath)
	}
	ext := strings.ToLower(path.Ext(clean))
	if !allowedThemeAssetExtensions[ext] {
		return fmt.Errorf("%w: unsupported theme asset extension %q in %q", ErrInvalidThemePack, ext, relPath)
	}
	if len(data) == 0 {
		return fmt.Errorf("%w: empty theme asset %q", ErrInvalidThemePack, relPath)
	}
	switch ext {
	case ".woff2":
		if len(data) < 4 || string(data[:4]) != "wOF2" {
			return fmt.Errorf("%w: %q does not have valid WOFF2 magic bytes", ErrInvalidThemePack, relPath)
		}
	case ".woff":
		if len(data) < 4 || string(data[:4]) != "wOFF" {
			return fmt.Errorf("%w: %q does not have valid WOFF magic bytes", ErrInvalidThemePack, relPath)
		}
	case ".png":
		if len(data) < 8 || !bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
			return fmt.Errorf("%w: %q does not have valid PNG magic bytes", ErrInvalidThemePack, relPath)
		}
	case ".jpg", ".jpeg":
		if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff {
			return fmt.Errorf("%w: %q does not have valid JPEG magic bytes", ErrInvalidThemePack, relPath)
		}
	case ".gif":
		if len(data) < 6 || (string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a") {
			return fmt.Errorf("%w: %q does not have valid GIF magic bytes", ErrInvalidThemePack, relPath)
		}
	case ".webp":
		if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return fmt.Errorf("%w: %q does not have valid WebP magic bytes", ErrInvalidThemePack, relPath)
		}
	case ".svg":
		return ValidateSVGBytes(data)
	case ".css":
		_, err := SanitizeThemePackageCSS(string(data))
		return err
	}
	return nil
}

// SanitizeThemePackageCSS validates a theme's style.css (or extracted @themeStyle block).
// Unlike Customizer AdditionalCSS (which rejects all url() calls), theme package stylesheets
// may reference strictly validated relative theme assets via url('./assets/...') or url('assets/...').
// All external URLs, data: URIs, @import, script expressions, and backslash-escaped url() tricks remain blocked.
func SanitizeThemePackageCSS(input string) (string, error) {
	return sanitizeAndOptionallyRewriteThemeCSS(input, "", false)
}

// RewriteThemeAssetURLs validates a theme stylesheet and rewrites relative url('./assets/<file>')
// references to url("<assetBaseURL>/<file>") (e.g., "/assets/_themes/nordic/a1b2c3d4e5f6/inter.woff2").
func RewriteThemeAssetURLs(input, assetBaseURL string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(assetBaseURL), "/")
	if base == "" {
		return SanitizeThemePackageCSS(input)
	}
	return sanitizeAndOptionallyRewriteThemeCSS(input, base, true)
}

func sanitizeAndOptionallyRewriteThemeCSS(input, assetBaseURL string, rewrite bool) (string, error) {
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

	var out strings.Builder
	var maskedForScan strings.Builder
	out.Grow(len(input))
	maskedForScan.Grow(len(input))

	inSingle, inDouble := false, false
	for i := 0; i < len(input); {
		if !inSingle && !inDouble && i+1 < len(input) && input[i] == '/' && input[i+1] == '*' {
			end := strings.Index(input[i+2:], "*/")
			if end < 0 {
				return "", ErrSyntaxError
			}
			out.WriteString(input[i : i+end+4])
			i += end + 4
			continue
		}
		ch := input[i]
		if ch == '\\' {
			out.WriteByte(ch)
			maskedForScan.WriteByte(ch)
			i++
			if i < len(input) {
				out.WriteByte(input[i])
				maskedForScan.WriteByte(input[i])
				i++
			}
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			out.WriteByte(ch)
			maskedForScan.WriteByte(ch)
			i++
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			out.WriteByte(ch)
			maskedForScan.WriteByte(ch)
			i++
			continue
		}
		if !inSingle && !inDouble && matchASCIIKeywordParen(input, i, "url") {
			openIdx := i + 3
			for openIdx < len(input) && (input[openIdx] == ' ' || input[openIdx] == '\t' || input[openIdx] == '\n' || input[openIdx] == '\r') {
				openIdx++
			}
			closeIdx, ok := findMatchingURLCloseParen(input, openIdx)
			if !ok {
				return "", fmt.Errorf("%w: malformed url() token", ErrUnsafeStylesheet)
			}
			rawArg := strings.TrimSpace(input[openIdx+1 : closeIdx])
			cleanRel, err := validateRelativeThemeAssetURL(rawArg)
			if err != nil {
				return "", err
			}
			if rewrite && assetBaseURL != "" {
				out.WriteString(`url("` + assetBaseURL + "/" + cleanRel + `")`)
			} else {
				out.WriteString(`url("./assets/` + cleanRel + `")`)
			}
			maskedForScan.WriteString("rawgo_safe_asset_ref()")
			i = closeIdx + 1
			continue
		}
		out.WriteByte(ch)
		maskedForScan.WriteByte(ch)
		i++
	}

	// Scan remaining tokens after decoding CSS hex escapes so obfuscated @\69mport or u\72l( still fail!
	decoded := strings.ToLower(DecodeCSSEscapes(maskedForScan.String()))
	compact := collapseWhitespaceBeforeParenOrColon(decoded)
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
		if strings.Contains(compact, bad) {
			return "", fmt.Errorf("%w: contains forbidden construct %q", ErrUnsafeStylesheet, bad)
		}
	}
	return strings.TrimSpace(out.String()), nil
}

func matchASCIIKeywordParen(s string, pos int, kw string) bool {
	if pos > 0 {
		prev := s[pos-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '-' || prev == '_' || prev == '\\' {
			return false
		}
	}
	if pos+len(kw) >= len(s) || !strings.EqualFold(s[pos:pos+len(kw)], kw) {
		return false
	}
	j := pos + len(kw)
	for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
		j++
	}
	return j < len(s) && s[j] == '('
}

func findMatchingURLCloseParen(s string, openIdx int) (int, bool) {
	inS, inD := false, false
	for i := openIdx + 1; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			return 0, false // Disallow backslash escapes inside url(...)
		}
		if c == '\'' && !inD {
			inS = !inS
			continue
		}
		if c == '"' && !inS {
			inD = !inD
			continue
		}
		if !inS && !inD {
			if c == '(' {
				return 0, false
			}
			if c == ')' {
				return i, true
			}
		}
	}
	return 0, false
}

func validateRelativeThemeAssetURL(rawArg string) (string, error) {
	u := strings.TrimSpace(rawArg)
	if len(u) >= 2 && ((u[0] == '"' && u[len(u)-1] == '"') || (u[0] == '\'' && u[len(u)-1] == '\'')) {
		u = strings.TrimSpace(u[1 : len(u)-1])
	}
	if u == "" || strings.ContainsAny(u, "\\\x00\"' \t\r\n?:#") || strings.Contains(u, "//") {
		return "", fmt.Errorf("%w: disallowed or external url(%q); only relative ./assets/<file> paths are allowed", ErrUnsafeStylesheet, rawArg)
	}
	switch {
	case strings.HasPrefix(u, "./assets/"):
		u = strings.TrimPrefix(u, "./assets/")
	case strings.HasPrefix(u, "assets/"):
		u = strings.TrimPrefix(u, "assets/")
	case strings.HasPrefix(u, "../assets/"):
		u = strings.TrimPrefix(u, "../assets/")
	default:
		return "", fmt.Errorf("%w: url(%q) must target relative ./assets/<file>", ErrUnsafeStylesheet, rawArg)
	}
	if u == "" || strings.Contains(u, "..") || !fs.ValidPath(u) {
		return "", fmt.Errorf("%w: invalid relative theme asset path %q", ErrUnsafeStylesheet, rawArg)
	}
	ext := strings.ToLower(path.Ext(u))
	if !allowedCSSURLAssetExtensions[ext] {
		return "", fmt.Errorf("%w: unsupported CSS asset extension %q in url(%q)", ErrUnsafeStylesheet, ext, rawArg)
	}
	return u, nil
}

// parseOklchOrOklabSRGB parses CSS Color 4 oklch(...) and oklab(...) functional notations into 8-bit sRGB.
func parseOklchOrOklabSRGB(lower string) (uint8, uint8, uint8, bool, error) {
	isLCH := strings.HasPrefix(lower, "oklch(") && strings.HasSuffix(lower, ")")
	isLab := strings.HasPrefix(lower, "oklab(") && strings.HasSuffix(lower, ")")
	if !isLCH && !isLab {
		return 0, 0, 0, false, nil
	}
	inner := lower[6 : len(lower)-1]
	if slash := strings.IndexByte(inner, '/'); slash >= 0 {
		inner = inner[:slash]
	}
	parts := splitCSSFuncArgs(inner)
	if len(parts) < 3 {
		return 0, 0, 0, true, fmt.Errorf("rawgo-css: invalid oklch/oklab color %q", lower)
	}

	L, err := parseOKLightness(parts[0])
	if err != nil {
		return 0, 0, 0, true, err
	}
	var a, b float64
	if isLCH {
		C, err := parseOKChroma(parts[1])
		if err != nil {
			return 0, 0, 0, true, err
		}
		hDeg, err := parseHueDegrees(parts[2])
		if err != nil {
			return 0, 0, 0, true, err
		}
		rad := hDeg * (math.Pi / 180.0)
		a = C * math.Cos(rad)
		b = C * math.Sin(rad)
	} else {
		var errA, errB error
		a, errA = parseOKABAxis(parts[1])
		b, errB = parseOKABAxis(parts[2])
		if errA != nil {
			return 0, 0, 0, true, errA
		}
		if errB != nil {
			return 0, 0, 0, true, errB
		}
	}
	r, g, bl := oklabToSRGB(L, a, b)
	return r, g, bl, true, nil
}

func parseOKLightness(tok string) (float64, error) {
	if tok == "none" {
		return 0, nil
	}
	if strings.HasSuffix(tok, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
		if err != nil {
			return 0, err
		}
		return math.Max(0, math.Min(1, v/100.0)), nil
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0, err
	}
	return math.Max(0, math.Min(1, v)), nil
}

func parseOKChroma(tok string) (float64, error) {
	if tok == "none" {
		return 0, nil
	}
	if strings.HasSuffix(tok, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
		if err != nil {
			return 0, err
		}
		return math.Max(0, (v/100.0)*0.4), nil
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0, err
	}
	return math.Max(0, v), nil
}

func parseOKABAxis(tok string) (float64, error) {
	if tok == "none" {
		return 0, nil
	}
	if strings.HasSuffix(tok, "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
		if err != nil {
			return 0, err
		}
		return (v / 100.0) * 0.4, nil
	}
	return strconv.ParseFloat(tok, 64)
}

func oklabToSRGB(L, a, b float64) (uint8, uint8, uint8) {
	lPrime := L + 0.3963377774*a + 0.2158037573*b
	mPrime := L - 0.1055613458*a - 0.0638541728*b
	sPrime := L - 0.0894841775*a - 1.2914855480*b

	l := lPrime * lPrime * lPrime
	m := mPrime * mPrime * mPrime
	s := sPrime * sPrime * sPrime

	rLin := +4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	gLin := -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	bLin := -0.0041960863*l - 0.7034186147*m + 1.7076147010*s

	encodeGamma := func(c float64) uint8 {
		clamped := math.Max(0, math.Min(1, c))
		var gamma float64
		if clamped <= 0.0031308 {
			gamma = 12.92 * clamped
		} else {
			gamma = 1.055*math.Pow(clamped, 1.0/2.4) - 0.055
		}
		return uint8(math.Round(math.Max(0, math.Min(1, gamma)) * 255.0))
	}
	return encodeGamma(rLin), encodeGamma(gLin), encodeGamma(bLin)
}
