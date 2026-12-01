package html

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

const utf8Replacement = "\uFFFD"

// DefaultAllowedURLSchemes is the default allowlist of safe URL schemes for href, src, action, etc.
var DefaultAllowedURLSchemes = []string{"http", "https", "mailto", "tel"}

var voidElements = map[string]bool{
	"area":   true,
	"base":   true,
	"br":     true,
	"col":    true,
	"embed":  true,
	"hr":     true,
	"img":    true,
	"input":  true,
	"link":   true,
	"meta":   true,
	"param":  true,
	"source": true,
	"track":  true,
	"wbr":    true,
}

var rcdataElements = map[string]bool{
	"textarea": true,
	"title":    true,
}

var rawTextElements = map[string]bool{
	"script": true,
	"style":  true,
}

var reservedCustomElementNames = map[string]bool{
	"annotation-xml":   true,
	"color-profile":    true,
	"font-face":        true,
	"font-face-src":    true,
	"font-face-uri":    true,
	"font-face-format": true,
	"font-face-name":   true,
	"missing-glyph":    true,
}

var urlAttributes = map[string]bool{
	"href":       true,
	"src":        true,
	"action":     true,
	"formaction": true,
	"cite":       true,
	"data":       true,
	"poster":     true,
	"background": true,
	"icon":       true,
	"manifest":   true,
	"ping":       true,
	"profile":    true,
	"longdesc":   true,
	"usemap":     true,
	"xlink:href": true,
}

var booleanAttributes = map[string]bool{
	"allowfullscreen":          true,
	"async":                    true,
	"autofocus":                true,
	"autoplay":                 true,
	"checked":                  true,
	"controls":                 true,
	"default":                  true,
	"defer":                    true,
	"disabled":                 true,
	"formnovalidate":           true,
	"hidden":                   true,
	"inert":                    true,
	"ismap":                    true,
	"itemscope":                true,
	"loop":                     true,
	"multiple":                 true,
	"muted":                    true,
	"nomodule":                 true,
	"novalidate":               true,
	"open":                     true,
	"playsinline":              true,
	"readonly":                 true,
	"required":                 true,
	"reversed":                 true,
	"selected":                 true,
	"shadowrootclonable":       true,
	"shadowrootdelegatesfocus": true,
	"shadowrootserializable":   true,
}

// Allowed SVG elements and case-canonical mappings.
var allowedSVGElements = map[string]string{
	"svg":            "svg",
	"g":              "g",
	"path":           "path",
	"circle":         "circle",
	"ellipse":        "ellipse",
	"line":           "line",
	"polyline":       "polyline",
	"polygon":        "polygon",
	"rect":           "rect",
	"text":           "text",
	"tspan":          "tspan",
	"defs":           "defs",
	"use":            "use",
	"symbol":         "symbol",
	"title":          "title",
	"desc":           "desc",
	"clippath":       "clipPath",
	"lineargradient": "linearGradient",
	"radialgradient": "radialGradient",
	"stop":           "stop",
	"mask":           "mask",
	"pattern":        "pattern",
	"marker":         "marker",
}

// Allowed MathML elements.
var allowedMathElements = map[string]string{
	"math":       "math",
	"mi":         "mi",
	"mn":         "mn",
	"mo":         "mo",
	"ms":         "ms",
	"mtext":      "mtext",
	"mrow":       "mrow",
	"mfrac":      "mfrac",
	"msqrt":      "msqrt",
	"mroot":      "mroot",
	"msub":       "msub",
	"msup":       "msup",
	"msubsup":    "msubsup",
	"munder":     "munder",
	"mover":      "mover",
	"munderover": "munderover",
	"mtable":     "mtable",
	"mtr":        "mtr",
	"mtd":        "mtd",
	"mspace":     "mspace",
	"mpadded":    "mpadded",
	"mphantom":   "mphantom",
	"mfenced":    "mfenced",
	"menclose":   "menclose",
	"semantics":  "semantics",
	"annotation": "annotation",
}

// Canonical SVG mixed-case attributes.
var canonicalSVGAttrs = map[string]string{
	"viewbox":             "viewBox",
	"preserveaspectratio": "preserveAspectRatio",
	"gradientunits":       "gradientUnits",
	"gradienttransform":   "gradientTransform",
	"patternunits":        "patternUnits",
	"patterntransform":    "patternTransform",
	"clippathunits":       "clipPathUnits",
	"markerwidth":         "markerWidth",
	"markerheight":        "markerHeight",
	"markerunits":         "markerUnits",
	"refx":                "refX",
	"refy":                "refY",
	" spreadmethod":       "spreadMethod",
}

// IsVoidElement reports whether tag (case-insensitive) is an HTML5 void element.
func IsVoidElement(tag string) bool {
	return voidElements[strings.ToLower(strings.TrimSpace(tag))]
}

// IsBooleanAttribute reports whether attrName (case-insensitive) is a standard HTML5 boolean attribute.
func IsBooleanAttribute(attrName string) bool {
	return booleanAttributes[strings.ToLower(strings.TrimSpace(attrName))]
}

func asciiToLowerIfNeeded(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return strings.ToLower(s)
		}
	}
	return s
}

// ValidateTagName validates an HTML or custom element tag name and returns its normalized form.
func ValidateTagName(tag string, isCustom bool) (string, error) {
	if tag == "" {
		return "", newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", tag, "", "tag name cannot be empty")
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		if c <= 0x20 || c >= 0x7f || c == '>' || c == '<' || c == '/' || c == '=' || c == '"' || c == '\'' {
			return "", newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", tag, "", fmt.Sprintf("tag name %q contains invalid character", tag))
		}
	}
	lower := asciiToLowerIfNeeded(tag)
	if isCustom || strings.IndexByte(lower, '-') >= 0 {
		if err := ValidateCustomElementName(lower); err != nil {
			return "", err
		}
		return lower, nil
	}
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		if i == 0 && (c < 'a' || c > 'z') {
			return "", newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", tag, "", fmt.Sprintf("tag name %q must start with ASCII letter", tag))
		}
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return "", newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", tag, "", fmt.Sprintf("tag name %q contains non-alphanumeric character", tag))
		}
	}
	return lower, nil
}

// ValidateCustomElementName validates a custom element name per the HTML5 custom element specification.
func ValidateCustomElementName(name string) error {
	if name == "" {
		return newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", name, "", "custom element name cannot be empty")
	}
	if name[0] < 'a' || name[0] > 'z' {
		return newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", name, "", fmt.Sprintf("custom element %q must start with lowercase ASCII a-z", name))
	}
	if strings.IndexByte(name, '-') < 0 {
		return newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", name, "", fmt.Sprintf("custom element %q must contain a hyphen (-)", name))
	}
	if reservedCustomElementNames[name] {
		return newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", name, "", fmt.Sprintf("custom element %q is a reserved HTML specification name", name))
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' {
			continue
		}
		return newRenderError(CodeInvalidTagName, ErrInvalidTagName, "", name, "", fmt.Sprintf("custom element %q contains disallowed character %q", name, c))
	}
	return nil
}

// ValidateAttrName validates an HTML attribute name and checks inline event handler restrictions.
func ValidateAttrName(name string, allowInlineEvents bool, inSVG bool) (string, error) {
	if name == "" {
		return "", newRenderError(CodeInvalidAttrName, ErrInvalidAttrName, "", "", name, "attribute name cannot be empty")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == ':') {
				return "", newRenderError(CodeInvalidAttrName, ErrInvalidAttrName, "", "", name, fmt.Sprintf("attribute %q must start with ASCII letter, '_', or ':'", name))
			}
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == ':' {
			continue
		}
		return "", newRenderError(CodeInvalidAttrName, ErrInvalidAttrName, "", "", name, fmt.Sprintf("attribute %q contains invalid character", name))
	}
	lower := asciiToLowerIfNeeded(name)
	if !allowInlineEvents && len(lower) >= 3 && strings.HasPrefix(lower, "on") {
		return "", newRenderError(CodeInlineEventBlocked, ErrInlineEventBlocked, "", "", name, fmt.Sprintf("inline event handler attribute %q is forbidden", name))
	}
	if inSVG {
		if canon, ok := canonicalSVGAttrs[lower]; ok {
			return canon, nil
		}
	}
	return lower, nil
}

// ValidateURLValue validates a URL attribute value against allowed schemes and obfuscation attacks.
func ValidateURLValue(attrName, raw string, allowedSchemes []string) error {
	if len(allowedSchemes) == 0 {
		allowedSchemes = DefaultAllowedURLSchemes
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] == 0 {
			return newRenderError(CodeUnsafeURLScheme, ErrUnsafeURLScheme, "", "", attrName, "URL contains NUL byte")
		}
	}
	// Unescape HTML entities first so obfuscated schemes like &#106;avascript: or javascript&#58; are caught.
	unescaped := stdhtml.UnescapeString(raw)
	// Strip ASCII control characters and whitespace (WHATWG URL parser strips \x00..\x20 and tabs/newlines).
	var cleaned strings.Builder
	cleaned.Grow(len(unescaped))
	for i := 0; i < len(unescaped); i++ {
		b := unescaped[i]
		if b <= 0x20 || b == 0x7f {
			continue
		}
		cleaned.WriteByte(b)
	}
	norm := cleaned.String()
	if norm == "" {
		return nil
	}
	// Relative URLs starting with '/', '#', '?', or '.' are safe relative references
	// (Note: "//" protocol-relative URLs are checked below).
	if strings.HasPrefix(norm, "//") {
		return newRenderError(CodeUnsafeURLScheme, ErrUnsafeURLScheme, "", "", attrName, "protocol-relative URL (//...) is disallowed; specify explicit https:// or relative /path")
	}
	if norm[0] == '/' || norm[0] == '#' || norm[0] == '?' {
		return nil
	}
	// Inspect for scheme before the first '/', '?', or '#'
	colonIdx := -1
	for i := 0; i < len(norm); i++ {
		c := norm[i]
		if c == ':' {
			colonIdx = i
			break
		}
		if c == '/' || c == '?' || c == '#' {
			break
		}
	}
	if colonIdx < 0 {
		// Relative path without explicit scheme (e.g., "about.html" or "./assets/logo.png")
		return nil
	}
	scheme := strings.ToLower(norm[:colonIdx])
	for _, allowed := range allowedSchemes {
		if strings.ToLower(allowed) == scheme {
			return nil
		}
	}
	return newRenderError(CodeUnsafeURLScheme, ErrUnsafeURLScheme, "", "", attrName, fmt.Sprintf("URL scheme %q is not in allowed schemes %v", scheme, allowedSchemes))
}

// ValidateSrcsetValue validates every candidate URL inside a responsive srcset attribute.
func ValidateSrcsetValue(raw string, allowedSchemes []string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, "", "", "srcset", "srcset attribute cannot be empty")
	}
	candidates := strings.Split(trimmed, ",")
	validCount := 0
	for _, cand := range candidates {
		fields := strings.Fields(cand)
		if len(fields) == 0 {
			continue
		}
		urlPart := fields[0]
		if err := ValidateURLValue("srcset", urlPart, allowedSchemes); err != nil {
			return err
		}
		if len(fields) > 2 {
			return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, "", "", "srcset", fmt.Sprintf("invalid srcset candidate %q", cand))
		}
		if len(fields) == 2 {
			desc := fields[1]
			if !strings.HasSuffix(desc, "w") && !strings.HasSuffix(desc, "x") {
				return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, "", "", "srcset", fmt.Sprintf("invalid srcset descriptor %q (must end with w or x)", desc))
			}
		}
		validCount++
	}
	if validCount == 0 {
		return newRenderError(CodeUnsafeAttribute, ErrUnsafeAttribute, "", "", "srcset", "srcset contains no valid image candidates")
	}
	return nil
}

// ValidateStyleValue checks an inline CSS style attribute for dangerous expressions, external URLs, or breakouts.
func ValidateStyleValue(css string) error {
	for i := 0; i < len(css); i++ {
		c := css[i]
		if c < 0x20 || c == 0x7f || c == '\\' || c == '<' || c == '>' {
			return newRenderError(CodeUnsafeStyleAttribute, ErrUnsafeStyleAttribute, "", "", "style", "style attribute contains control characters, backslashes, or angle brackets")
		}
	}
	lower := strings.ToLower(stdhtml.UnescapeString(css))
	forbidden := []string{
		"expression(",
		"javascript:",
		"vbscript:",
		"data:",
		"url(",
		"@import",
		"-moz-binding",
		"behavior:",
		"/*",
		"*/",
	}
	for _, pat := range forbidden {
		if strings.Contains(lower, pat) {
			return newRenderError(CodeUnsafeStyleAttribute, ErrUnsafeStyleAttribute, "", "", "style", fmt.Sprintf("style attribute contains forbidden CSS construct %q", pat))
		}
	}
	return nil
}

// FormatStyleMap validates and serializes a map of CSS property->value pairs in deterministic sorted key order.
func FormatStyleMap(styles map[string]string) (string, error) {
	if len(styles) == 0 {
		return "", nil
	}
	keys := make([]string, 0, len(styles))
	for k := range styles {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for i, k := range keys {
		prop := strings.TrimSpace(k)
		val := strings.TrimSpace(styles[k])
		if prop == "" || val == "" {
			continue
		}
		if !isValidCSSPropertyName(prop) {
			return "", newRenderError(CodeUnsafeStyleAttribute, ErrUnsafeStyleAttribute, "", "", "style", fmt.Sprintf("invalid CSS property name %q", prop))
		}
		if strings.ContainsAny(val, ";{}") {
			return "", newRenderError(CodeUnsafeStyleAttribute, ErrUnsafeStyleAttribute, "", "", "style", fmt.Sprintf("CSS property %q value contains delimiter characters", prop))
		}
		if err := ValidateStyleValue(val); err != nil {
			return "", err
		}
		if i > 0 && b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strings.ToLower(prop))
		b.WriteString(": ")
		b.WriteString(val)
		b.WriteByte(';')
	}
	return b.String(), nil
}

func isValidCSSPropertyName(prop string) bool {
	if strings.HasPrefix(prop, "--") {
		if len(prop) < 3 {
			return false
		}
		for i := 2; i < len(prop); i++ {
			c := prop[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(prop); i++ {
		c := prop[i]
		if i == 0 && !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-') {
			return false
		}
	}
	return true
}

// ValidateTrustedScript verifies that developer-supplied script content cannot break out of a <script> element.
func ValidateTrustedScript(code string) error {
	if strings.IndexByte(code, 0) >= 0 {
		return newRenderError(CodeScriptBreakout, ErrScriptBreakout, "", "script", "", "script contains NUL byte")
	}
	lower := strings.ToLower(code)
	if strings.Contains(lower, "</script") || strings.Contains(lower, "<!--") {
		return newRenderError(CodeScriptBreakout, ErrScriptBreakout, "", "script", "", "script contains forbidden </script or <!-- sequence")
	}
	return nil
}

// ValidateTrustedStyle verifies that developer-supplied stylesheet content cannot break out of a <style> element
// or bypass @import / expression / javascript: / external url() checks via CSS comments or hex backslash escapes.
func ValidateTrustedStyle(css string) error {
	if strings.IndexByte(css, 0) >= 0 {
		return newRenderError(CodeStyleBreakout, ErrStyleBreakout, "", "style", "", "stylesheet contains NUL byte")
	}
	rawLower := strings.ToLower(css)
	if strings.Contains(rawLower, "</style") || strings.Contains(rawLower, "<!--") {
		return newRenderError(CodeStyleBreakout, ErrStyleBreakout, "", "style", "", "stylesheet contains forbidden </style or <!-- sequence")
	}
	decoded := strings.ToLower(decodeCSSCommentsAndEscapes(css))
	compact := stripASCIIWhitespace(decoded)
	if strings.Contains(decoded, "</style") ||
		strings.Contains(decoded, "<!--") ||
		strings.Contains(compact, "expression(") ||
		strings.Contains(compact, "javascript:") ||
		strings.Contains(compact, "vbscript:") ||
		strings.Contains(decoded, "@import") ||
		strings.Contains(compact, "-moz-binding") ||
		strings.Contains(compact, "behavior:") {
		return newRenderError(CodeStyleBreakout, ErrStyleBreakout, "", "style", "", "stylesheet contains forbidden </style, <!--, @import, or expression sequence")
	}
	return nil
}

func stripASCIIWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// decodeCSSCommentsAndEscapes strips /* ... */ comments and decodes CSS Syntax Level 3
// backslash escapes (1-6 hex digits + optional whitespace, or single escaped characters).
func decodeCSSCommentsAndEscapes(css string) string {
	var stripped strings.Builder
	stripped.Grow(len(css))
	for i := 0; i < len(css); {
		if i+1 < len(css) && css[i] == '/' && css[i+1] == '*' {
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		stripped.WriteByte(css[i])
		i++
	}
	src := stripped.String()
	var out strings.Builder
	out.Grow(len(src))
	for i := 0; i < len(src); {
		if src[i] != '\\' {
			out.WriteByte(src[i])
			i++
			continue
		}
		i++
		if i >= len(src) {
			out.WriteRune('\uFFFD')
			break
		}
		if src[i] == '\n' || src[i] == '\r' || src[i] == '\f' {
			if src[i] == '\r' && i+1 < len(src) && src[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			continue
		}
		hexCount := 0
		var cp rune
		for hexCount < 6 && i < len(src) {
			d, ok := parseCSSHexNibble(src[i])
			if !ok {
				break
			}
			cp = (cp << 4) | d
			i++
			hexCount++
		}
		if hexCount > 0 {
			if i < len(src) {
				if src[i] == '\r' && i+1 < len(src) && src[i+1] == '\n' {
					i += 2
				} else if src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r' || src[i] == '\f' {
					i++
				}
			}
			if cp == 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF) {
				cp = '\uFFFD'
			}
			out.WriteRune(cp)
			continue
		}
		r, w := utf8.DecodeRuneInString(src[i:])
		out.WriteRune(r)
		i += w
	}
	return out.String()
}

func parseCSSHexNibble(b byte) (rune, bool) {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0'), true
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10, true
	case b >= 'A' && b <= 'F':
		return rune(b-'A') + 10, true
	default:
		return 0, false
	}
}

// ValidateComment verifies that text conforms to the WHATWG HTML5 comment specification.
func ValidateComment(text string) error {
	if strings.IndexByte(text, 0) >= 0 {
		return newRenderError(CodeInvalidComment, ErrInvalidComment, "", "!--", "", "comment contains NUL byte")
	}
	if strings.HasPrefix(text, ">") || strings.HasPrefix(text, "->") ||
		strings.Contains(text, "<!--") || strings.Contains(text, "-->") ||
		strings.Contains(text, "--!>") || strings.Contains(text, "--") ||
		strings.HasSuffix(text, "<!-") {
		return newRenderError(CodeInvalidComment, ErrInvalidComment, "", "!--", "", "comment contains forbidden '--' or '>' breakout sequence")
	}
	return nil
}

// SafeJSONForScript serializes v to JSON and escapes '<', '>', '&', U+2028, and U+2029 so it is
// unconditionally safe inside <script type="application/json"> or <script type="application/ld+json">.
func SafeJSONForScript(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	// json.Marshal in the Go stdlib already escapes '<', '>', and '&' to \u003c, \u003e, \u0026.
	// We additionally escape U+2028 (E2 80 A8) and U+2029 (E2 80 A9) and verify no raw '<' remains.
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		r, width := utf8.DecodeRune(raw[i:])
		switch r {
		case '<':
			b.WriteString(`\u003c`)
		case '>':
			b.WriteString(`\u003e`)
		case '&':
			b.WriteString(`\u0026`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			b.Write(raw[i : i+width])
		}
		i += width
	}
	return b.String(), nil
}

// EscapeText writes s to w with HTML text-context escaping (&, <, >, ", ') and UTF-8 validation.
func EscapeText(w io.Writer, s string, rejectInvalidUTF8 bool) error {
	if s == "" {
		return nil
	}
	last := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			var esc string
			switch b {
			case 0:
				if rejectInvalidUTF8 {
					return newRenderError(CodeInvalidUTF8, ErrInvalidUTF8, "", "", "", "text contains NUL byte")
				}
				esc = utf8Replacement
			case '&':
				esc = "&amp;"
			case '<':
				esc = "&lt;"
			case '>':
				esc = "&gt;"
			case '"':
				esc = "&#34;"
			case '\'':
				esc = "&#39;"
			default:
				i++
				continue
			}
			if last < i {
				if err := writeStringFull(w, s[last:i]); err != nil {
					return err
				}
			}
			if err := writeStringFull(w, esc); err != nil {
				return err
			}
			i++
			last = i
			continue
		}
		r, width := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && width == 1 {
			if rejectInvalidUTF8 {
				return newRenderError(CodeInvalidUTF8, ErrInvalidUTF8, "", "", "", "text contains invalid UTF-8 sequence")
			}
			if last < i {
				if err := writeStringFull(w, s[last:i]); err != nil {
					return err
				}
			}
			if err := writeStringFull(w, utf8Replacement); err != nil {
				return err
			}
			i++
			last = i
			continue
		}
		i += width
	}
	if last < len(s) {
		return writeStringFull(w, s[last:])
	}
	return nil
}

// EscapeAttr writes s to w with double-quoted HTML attribute escaping.
func EscapeAttr(w io.Writer, s string, rejectInvalidUTF8 bool) error {
	return EscapeText(w, s, rejectInvalidUTF8)
}

func writeStringFull(w io.Writer, s string) error {
	if s == "" {
		return nil
	}
	n, err := io.WriteString(w, s)
	if err != nil {
		return err
	}
	if n != len(s) {
		return io.ErrShortWrite
	}
	return nil
}

// ============================================================================
// Allowlist State-Machine HTML Fragment Sanitizer
// ============================================================================

// SanitizerPolicy defines the allowed elements, attributes, and URL schemes for SanitizeFragment.
type SanitizerPolicy struct {
	// AllowedElements maps lowercase tag names to allowed lowercase attribute names.
	AllowedElements map[string]map[string]bool
	// GlobalAttributes lists lowercase attribute names allowed on any AllowedElements tag.
	GlobalAttributes map[string]bool
	// AllowedURLSchemes lists URL schemes permitted on href/src attributes (default: http, https, mailto, tel).
	AllowedURLSchemes []string
	// EnforceNoopenerNoreferrer automatically sets rel="noopener noreferrer" on <a> tags.
	EnforceNoopenerNoreferrer bool
}

// DefaultSanitizerPolicy returns a strict rich-text allowlist policy suitable for untrusted user HTML fragments.
func DefaultSanitizerPolicy() SanitizerPolicy {
	return SanitizerPolicy{
		AllowedElements: map[string]map[string]bool{
			"p":          {},
			"br":         {},
			"hr":         {},
			"strong":     {},
			"em":         {},
			"b":          {},
			"i":          {},
			"u":          {},
			"s":          {},
			"small":      {},
			"sub":        {},
			"sup":        {},
			"mark":       {},
			"code":       {},
			"pre":        {},
			"blockquote": {"cite": true},
			"ul":         {},
			"ol":         {"start": true},
			"li":         {},
			"dl":         {},
			"dt":         {},
			"dd":         {},
			"h1":         {},
			"h2":         {},
			"h3":         {},
			"h4":         {},
			"h5":         {},
			"h6":         {},
			"div":        {},
			"span":       {},
			"a":          {"href": true, "title": true, "rel": true, "target": true},
			"img":        {"src": true, "alt": true, "title": true, "width": true, "height": true},
			"table":      {},
			"caption":    {},
			"thead":      {},
			"tbody":      {},
			"tfoot":      {},
			"tr":         {},
			"th":         {"colspan": true, "rowspan": true, "scope": true},
			"td":         {"colspan": true, "rowspan": true},
		},
		GlobalAttributes: map[string]bool{
			"class": true,
			"id":    true,
			"lang":  true,
			"dir":   true,
		},
		AllowedURLSchemes:         DefaultAllowedURLSchemes,
		EnforceNoopenerNoreferrer: true,
	}
}

// DropContentElements are elements whose inner text/children must be completely discarded during sanitization.
var dropContentElements = map[string]bool{
	"script":   true,
	"style":    true,
	"iframe":   true,
	"object":   true,
	"embed":    true,
	"applet":   true,
	"noscript": true,
	"template": true,
	"svg":      true,
	"math":     true,
	"head":     true,
	"title":    true,
	"textarea": true,
}

// SanitizeFragment parses untrustedHTML with a lexical state-machine tokenizer, retains only
// tags and attributes permitted by DefaultSanitizerPolicy(), strips all executable constructs
// and comments, balances unclosed tags, and returns a safe TrustedHTML value.
func SanitizeFragment(untrustedHTML string) (TrustedHTML, error) {
	return SanitizeFragmentWithPolicy(untrustedHTML, DefaultSanitizerPolicy())
}

// SanitizeFragmentWithPolicy sanitizes untrustedHTML according to policy.
func SanitizeFragmentWithPolicy(untrustedHTML string, policy SanitizerPolicy) (TrustedHTML, error) {
	var out bytes.Buffer
	out.Grow(len(untrustedHTML))

	var openStack []string
	var skipDepth int
	var skipTag string

	i := 0
	n := len(untrustedHTML)

	for i < n {
		lt := strings.IndexByte(untrustedHTML[i:], '<')
		if lt < 0 {
			if skipDepth == 0 {
				text := stdhtml.UnescapeString(untrustedHTML[i:])
				_ = EscapeText(&out, text, false)
			}
			break
		}
		if lt > 0 {
			if skipDepth == 0 {
				text := stdhtml.UnescapeString(untrustedHTML[i : i+lt])
				_ = EscapeText(&out, text, false)
			}
			i += lt
		}

		// At '<'
		if strings.HasPrefix(untrustedHTML[i:], "<!--") {
			endComment := strings.Index(untrustedHTML[i+4:], "-->")
			if endComment < 0 {
				break
			}
			i += 4 + endComment + 3
			continue
		}
		if strings.HasPrefix(untrustedHTML[i:], "<!") || strings.HasPrefix(untrustedHTML[i:], "<?") {
			gt := strings.IndexByte(untrustedHTML[i:], '>')
			if gt < 0 {
				break
			}
			i += gt + 1
			continue
		}

		tagEnd := findTagEnd(untrustedHTML, i+1)
		if tagEnd < 0 {
			// Unclosed '<': escape literally as text
			if skipDepth == 0 {
				_ = EscapeText(&out, untrustedHTML[i:], false)
			}
			break
		}

		rawTag := strings.TrimSpace(untrustedHTML[i+1 : tagEnd])
		i = tagEnd + 1
		if rawTag == "" {
			continue
		}

		isClosing := false
		if strings.HasPrefix(rawTag, "/") {
			isClosing = true
			rawTag = strings.TrimSpace(rawTag[1:])
		}
		if strings.HasSuffix(rawTag, "/") {
			rawTag = strings.TrimSpace(rawTag[:len(rawTag)-1])
		}

		tagName, attrPart := splitTagNameAndAttrs(rawTag)
		tagName = strings.ToLower(tagName)
		if tagName == "" {
			continue
		}

		// Handle skipped subtrees (e.g., <script>...</script>, <style>...</style>)
		if skipDepth > 0 {
			if isClosing && tagName == skipTag {
				skipDepth--
				if skipDepth == 0 {
					skipTag = ""
				}
			} else if !isClosing && tagName == skipTag && !voidElements[tagName] {
				skipDepth++
			}
			continue
		}

		if dropContentElements[tagName] {
			if !isClosing && !voidElements[tagName] {
				skipDepth = 1
				skipTag = tagName
			}
			continue
		}

		allowedAttrs, tagAllowed := policy.AllowedElements[tagName]
		if !tagAllowed {
			continue
		}

		if isClosing {
			if voidElements[tagName] {
				continue
			}
			// Pop matching tag from openStack
			matchIdx := -1
			for idx := len(openStack) - 1; idx >= 0; idx-- {
				if openStack[idx] == tagName {
					matchIdx = idx
					break
				}
			}
			if matchIdx >= 0 {
				for idx := len(openStack) - 1; idx >= matchIdx; idx-- {
					out.WriteString("</")
					out.WriteString(openStack[idx])
					out.WriteByte('>')
				}
				openStack = openStack[:matchIdx]
			}
			continue
		}

		// Opening tag: parse and filter attributes
		parsedAttrs := parseSanitizerAttributes(attrPart)
		var keptAttrs [][2]string
		seenAttr := make(map[string]int)

		for _, kv := range parsedAttrs {
			aName := strings.ToLower(kv[0])
			aVal := stdhtml.UnescapeString(kv[1])
			if strings.HasPrefix(aName, "on") {
				continue
			}
			if !allowedAttrs[aName] && !policy.GlobalAttributes[aName] {
				continue
			}
			if urlAttributes[aName] {
				if err := ValidateURLValue(aName, aVal, policy.AllowedURLSchemes); err != nil {
					continue
				}
			}
			if aName == "target" && tagName == "a" {
				if aVal != "_blank" && aVal != "_self" {
					continue
				}
			}
			if prevIdx, exists := seenAttr[aName]; exists {
				keptAttrs[prevIdx][1] = aVal
			} else {
				seenAttr[aName] = len(keptAttrs)
				keptAttrs = append(keptAttrs, [2]string{aName, aVal})
			}
		}

		if tagName == "a" && policy.EnforceNoopenerNoreferrer {
			if relIdx, exists := seenAttr["rel"]; exists {
				keptAttrs[relIdx][1] = "noopener noreferrer"
			} else {
				keptAttrs = append(keptAttrs, [2]string{"rel", "noopener noreferrer"})
			}
		}

		out.WriteByte('<')
		out.WriteString(tagName)
		for _, kv := range keptAttrs {
			out.WriteByte(' ')
			out.WriteString(kv[0])
			out.WriteString(`="`)
			_ = EscapeAttr(&out, kv[1], false)
			out.WriteByte('"')
		}
		out.WriteByte('>')

		if !voidElements[tagName] {
			openStack = append(openStack, tagName)
		}
	}

	// Close any remaining open tags in LIFO order
	for idx := len(openStack) - 1; idx >= 0; idx-- {
		out.WriteString("</")
		out.WriteString(openStack[idx])
		out.WriteByte('>')
	}

	return TrustedHTML(out.String()), nil
}

func findTagEnd(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func splitTagNameAndAttrs(raw string) (string, string) {
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c == '/' {
			return raw[:i], strings.TrimSpace(raw[i:])
		}
	}
	return raw, ""
}

func parseSanitizerAttributes(s string) [][2]string {
	var out [][2]string
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] <= 0x20 || s[i] == '/') {
			i++
		}
		if i >= n {
			break
		}
		nameStart := i
		for i < n && s[i] > 0x20 && s[i] != '=' && s[i] != '/' {
			i++
		}
		name := s[nameStart:i]
		if name == "" {
			i++
			continue
		}
		for i < n && s[i] <= 0x20 {
			i++
		}
		if i >= n || s[i] != '=' {
			out = append(out, [2]string{name, ""})
			continue
		}
		i++ // skip '='
		for i < n && s[i] <= 0x20 {
			i++
		}
		if i >= n {
			out = append(out, [2]string{name, ""})
			break
		}
		var val string
		if s[i] == '"' || s[i] == '\'' {
			q := s[i]
			i++
			valStart := i
			for i < n && s[i] != q {
				i++
			}
			val = s[valStart:i]
			if i < n && s[i] == q {
				i++
			}
		} else {
			valStart := i
			for i < n && s[i] > 0x20 {
				i++
			}
			val = s[valStart:i]
		}
		out = append(out, [2]string{name, val})
	}
	return out
}
