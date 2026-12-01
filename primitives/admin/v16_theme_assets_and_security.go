package admin

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"unicode"
)

// ThemeSlugify converts a PascalCase, camelCase, or kebab-case theme identifier
// (e.g. "MyFirstTheme" -> "my-first-theme") into a canonical lowercase kebab-case slug.
func ThemeSlugify(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, ext := range []string{".blade.html", ".blade", ".html", ".zip"} {
		if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 4)
	lastHyphen := false
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && !lastHyphen {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('-')
				}
			}
			b.WriteRune(unicode.ToLower(r))
			lastHyphen = false
			continue
		}
		if unicode.IsLower(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastHyphen = false
			continue
		}
		if !lastHyphen && b.Len() > 0 {
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	return strings.Trim(b.String(), "-")
}

const (
	v16MaxThemeAssetBytes = 2 << 20 // 2 MiB per static font/image asset
	v16MaxSVGBytes        = 256 << 10
)

var adminAllowedSVGElements = map[string]bool{
	"svg": true, "g": true, "path": true, "circle": true, "ellipse": true,
	"line": true, "polyline": true, "polygon": true, "rect": true,
	"text": true, "tspan": true, "defs": true, "use": true, "symbol": true,
	"title": true, "desc": true, "clippath": true, "lineargradient": true,
	"radialgradient": true, "stop": true, "mask": true, "pattern": true, "marker": true,
}

var adminDisallowedFSETags = map[string]bool{
	"script": true, "style": true, "iframe": true, "frame": true, "frameset": true,
	"object": true, "embed": true, "applet": true, "base": true, "meta": true,
	"link": true, "foreignobject": true,
}

// ValidateAdminSVGBytes validates an SVG document using stdlib encoding/xml, rejecting
// scripts, inline <style> or style= attributes, <foreignObject>, event handlers, and external URLs.
func ValidateAdminSVGBytes(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("admin: empty SVG")
	}
	if len(trimmed) > v16MaxSVGBytes {
		return errors.New("admin: SVG exceeds 256 KiB limit")
	}
	lowerRaw := strings.ToLower(string(trimmed))
	if strings.Contains(lowerRaw, "<!doctype") || strings.Contains(lowerRaw, "<!entity") {
		return errors.New("admin: DTD/ENTITY declarations forbidden in SVG")
	}
	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = true
	sawRoot := false
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("admin: malformed SVG XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive, xml.ProcInst:
			if pi, ok := t.(xml.ProcInst); ok && !strings.EqualFold(pi.Target, "xml") {
				return fmt.Errorf("admin: forbidden XML processing instruction %q in SVG", pi.Target)
			}
		case xml.StartElement:
			depth++
			if depth > 64 {
				return errors.New("admin: SVG nesting depth exceeds 64")
			}
			elName := strings.ToLower(strings.TrimSpace(t.Name.Local))
			if !sawRoot {
				if elName != "svg" {
					return errors.New("admin: SVG root element must be <svg>")
				}
				sawRoot = true
			}
			if !adminAllowedSVGElements[elName] {
				return fmt.Errorf("admin: disallowed SVG element <%s>", t.Name.Local)
			}
			for _, attr := range t.Attr {
				aName := strings.ToLower(strings.TrimSpace(attr.Name.Local))
				aSpace := strings.ToLower(strings.TrimSpace(attr.Name.Space))
				aVal := strings.TrimSpace(attr.Value)
				aValLow := strings.ToLower(aVal)
				if strings.HasPrefix(aName, "on") || aName == "style" {
					return fmt.Errorf("admin: disallowed SVG attribute %q", attr.Name.Local)
				}
				if aName == "href" || (aSpace == "xlink" && aName == "href") {
					if !strings.HasPrefix(aVal, "#") {
						return errors.New("admin: external SVG href is forbidden")
					}
				}
				if strings.Contains(aValLow, "javascript:") || strings.Contains(aValLow, "vbscript:") || strings.Contains(aValLow, "data:") {
					return errors.New("admin: unsafe URI scheme in SVG attribute")
				}
				if strings.Contains(aValLow, "url(") && !strings.HasPrefix(aValLow, "url(#") {
					return errors.New("admin: external url() in SVG attribute is forbidden")
				}
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
		}
	}
	if !sawRoot {
		return errors.New("admin: missing <svg> root element")
	}
	return nil
}

// ValidateAdminThemeAssetBytes verifies magic-byte signatures and size limits for static theme assets.
func ValidateAdminThemeAssetBytes(relPath string, raw []byte) error {
	if len(raw) == 0 {
		return fmt.Errorf("admin: empty theme asset %q", relPath)
	}
	if len(raw) > v16MaxThemeAssetBytes {
		return fmt.Errorf("admin: theme asset %q exceeds 2 MiB limit", relPath)
	}
	ext := strings.ToLower(path.Ext(relPath))
	switch ext {
	case ".svg":
		return ValidateAdminSVGBytes(raw)
	case ".woff2":
		if len(raw) < 4 || string(raw[:4]) != "wOF2" {
			return fmt.Errorf("admin: invalid WOFF2 header in %q", relPath)
		}
	case ".woff":
		if len(raw) < 4 || string(raw[:4]) != "wOFF" {
			return fmt.Errorf("admin: invalid WOFF header in %q", relPath)
		}
	case ".ttf":
		if len(raw) < 4 || !(bytes.Equal(raw[:4], []byte{0x00, 0x01, 0x00, 0x00}) || string(raw[:4]) == "true") {
			return fmt.Errorf("admin: invalid TTF header in %q", relPath)
		}
	case ".otf":
		if len(raw) < 4 || string(raw[:4]) != "OTTO" {
			return fmt.Errorf("admin: invalid OTF header in %q", relPath)
		}
	case ".png":
		if len(raw) < 8 || !bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
			return fmt.Errorf("admin: invalid PNG header in %q", relPath)
		}
	case ".jpg", ".jpeg":
		if len(raw) < 3 || raw[0] != 0xFF || raw[1] != 0xD8 || raw[2] != 0xFF {
			return fmt.Errorf("admin: invalid JPEG header in %q", relPath)
		}
	case ".gif":
		if len(raw) < 6 || (string(raw[:6]) != "GIF87a" && string(raw[:6]) != "GIF89a") {
			return fmt.Errorf("admin: invalid GIF header in %q", relPath)
		}
	case ".webp":
		if len(raw) < 12 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
			return fmt.Errorf("admin: invalid WebP header in %q", relPath)
		}
	case ".avif":
		if len(raw) < 12 || string(raw[4:8]) != "ftyp" {
			return fmt.Errorf("admin: invalid AVIF header in %q", relPath)
		}
	case ".ico":
		if len(raw) < 4 || !bytes.Equal(raw[:4], []byte{0x00, 0x00, 0x01, 0x00}) {
			return fmt.Errorf("admin: invalid ICO header in %q", relPath)
		}
	default:
		return fmt.Errorf("admin: unsupported theme asset extension %q", ext)
	}
	return nil
}

func adminThemeAssetContentType(relPath string) string {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".ico":
		return "image/x-icon"
	default:
		return "application/octet-stream"
	}
}

// SanitizeAndRewriteAdminThemeCSS validates a theme package stylesheet while allowing
// relative "./assets/..." or "assets/..." url() references (rewritten to urlPrefix + "/" + themeID + "/...").
func SanitizeAndRewriteAdminThemeCSS(raw, urlPrefix, themeID string) (string, error) {
	rewritten, masked, err := rewriteAndMaskAdminThemeURLs(raw, urlPrefix, themeID)
	if err != nil {
		return "", err
	}
	if _, err := SanitizeAdminStylesheetCSS(masked); err != nil {
		return "", err
	}
	return strings.TrimSpace(rewritten), nil
}

func rewriteAndMaskAdminThemeURLs(raw, urlPrefix, themeID string) (rewritten string, masked string, err error) {
	prefix := strings.TrimRight(strings.TrimSpace(urlPrefix), "/")
	slug := Slugify(themeID)
	var outRew strings.Builder
	var outMask strings.Builder
	outRew.Grow(len(raw) + 64)
	outMask.Grow(len(raw))

	inSingle, inDouble := false, false
	for i := 0; i < len(raw); {
		if !inSingle && !inDouble && i+1 < len(raw) && raw[i] == '/' && raw[i+1] == '*' {
			end := strings.Index(raw[i+2:], "*/")
			if end < 0 {
				return "", "", errors.New("admin: unclosed CSS comment")
			}
			seg := raw[i : i+2+end+2]
			outRew.WriteString(seg)
			outMask.WriteString(seg)
			i += 2 + end + 2
			continue
		}
		c := raw[i]
		if c == '\\' && i+1 < len(raw) {
			outRew.WriteString(raw[i : i+2])
			outMask.WriteString(raw[i : i+2])
			i += 2
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			outRew.WriteByte(c)
			outMask.WriteByte(c)
			i++
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			outRew.WriteByte(c)
			outMask.WriteByte(c)
			i++
			continue
		}
		if !inSingle && !inDouble && i+4 <= len(raw) && strings.EqualFold(raw[i:i+4], "url(") {
			prevIdent := i > 0 && ((raw[i-1] >= 'a' && raw[i-1] <= 'z') || (raw[i-1] >= 'A' && raw[i-1] <= 'Z') || raw[i-1] == '-')
			if !prevIdent {
				closeRel := findAdminURLCloseParen(raw[i+4:])
				if closeRel < 0 {
					return "", "", errors.New("admin: unclosed url(...) in theme stylesheet")
				}
				innerRaw := strings.TrimSpace(raw[i+4 : i+4+closeRel])
				unquoted := strings.TrimSpace(strings.Trim(innerRaw, `"'`))
				assetSub, ok := normalizeRelativeAdminThemeAssetRef(unquoted)
				if !ok {
					return "", "", fmt.Errorf("admin: disallowed external or non-asset url(%q) in theme stylesheet", unquoted)
				}
				if prefix != "" && slug != "" {
					outRew.WriteString(`url("` + prefix + `/` + slug + `/` + assetSub + `")`)
				} else {
					outRew.WriteString(`url("./assets/` + assetSub + `")`)
				}
				outMask.WriteString(`var(--raw-safe-asset-url)`)
				i += 4 + closeRel + 1
				continue
			}
		}
		outRew.WriteByte(c)
		outMask.WriteByte(c)
		i++
	}
	return outRew.String(), outMask.String(), nil
}

func findAdminURLCloseParen(s string) int {
	inS, inD := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if c == '\'' && !inD {
			inS = !inS
			continue
		}
		if c == '"' && !inS {
			inD = !inD
			continue
		}
		if !inS && !inD && c == ')' {
			return i
		}
	}
	return -1
}

func normalizeRelativeAdminThemeAssetRef(u string) (string, bool) {
	s := strings.TrimSpace(DecodeAdminCSSEscapes(u))
	if s == "" || strings.ContainsAny(s, "\\\x00\r\n\"'()") {
		return "", false
	}
	if qIdx := strings.IndexAny(s, "?#"); qIdx >= 0 {
		s = s[:qIdx]
	}
	low := strings.ToLower(s)
	if strings.Contains(low, ":") || strings.HasPrefix(low, "//") || strings.HasPrefix(low, "/") || strings.Contains(low, "..") {
		return "", false
	}
	s = strings.TrimPrefix(s, "./")
	if !strings.HasPrefix(s, "assets/") {
		return "", false
	}
	sub := path.Clean(strings.TrimPrefix(s, "assets/"))
	if sub == "." || sub == "" || strings.HasPrefix(sub, "/") || strings.Contains(sub, "..") {
		return "", false
	}
	return sub, true
}

func parseAdminOklchOrOklabSRGB(low string) (uint8, uint8, uint8, bool) {
	isLCH := strings.HasPrefix(low, "oklch(") && strings.HasSuffix(low, ")")
	isLab := strings.HasPrefix(low, "oklab(") && strings.HasSuffix(low, ")")
	if !isLCH && !isLab {
		return 0, 0, 0, false
	}
	inner := strings.TrimSpace(low[6 : len(low)-1])
	if slash := strings.IndexByte(inner, '/'); slash >= 0 {
		inner = strings.TrimSpace(inner[:slash])
	}
	parts := strings.Fields(strings.ReplaceAll(inner, ",", " "))
	if len(parts) < 3 {
		return 0, 0, 0, false
	}
	var L float64
	if strings.HasSuffix(parts[0], "%") {
		v, err := strconv.ParseFloat(strings.TrimSuffix(parts[0], "%"), 64)
		if err != nil {
			return 0, 0, 0, false
		}
		L = math.Max(0, math.Min(1, v/100.0))
	} else {
		v, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			return 0, 0, 0, false
		}
		L = math.Max(0, math.Min(1, v))
	}
	var a, b float64
	if isLCH {
		var C float64
		if strings.HasSuffix(parts[1], "%") {
			v, err := strconv.ParseFloat(strings.TrimSuffix(parts[1], "%"), 64)
			if err != nil {
				return 0, 0, 0, false
			}
			C = math.Max(0, (v/100.0)*0.4)
		} else {
			v, err := strconv.ParseFloat(parts[1], 64)
			if err != nil {
				return 0, 0, 0, false
			}
			C = math.Max(0, v)
		}
		hStr := parts[2]
		mult := math.Pi / 180.0
		switch {
		case strings.HasSuffix(hStr, "rad"):
			hStr = strings.TrimSuffix(hStr, "rad")
			mult = 1.0
		case strings.HasSuffix(hStr, "turn"):
			hStr = strings.TrimSuffix(hStr, "turn")
			mult = 2.0 * math.Pi
		case strings.HasSuffix(hStr, "grad"):
			hStr = strings.TrimSuffix(hStr, "grad")
			mult = math.Pi / 200.0
		default:
			hStr = strings.TrimSuffix(hStr, "deg")
		}
		hVal, err := strconv.ParseFloat(hStr, 64)
		if err != nil {
			return 0, 0, 0, false
		}
		rad := hVal * mult
		a = C * math.Cos(rad)
		b = C * math.Sin(rad)
	} else {
		parseAB := func(tok string) (float64, bool) {
			if strings.HasSuffix(tok, "%") {
				v, err := strconv.ParseFloat(strings.TrimSuffix(tok, "%"), 64)
				return (v / 100.0) * 0.4, err == nil
			}
			v, err := strconv.ParseFloat(tok, 64)
			return v, err == nil
		}
		var okA, okB bool
		a, okA = parseAB(parts[1])
		b, okB = parseAB(parts[2])
		if !okA || !okB {
			return 0, 0, 0, false
		}
	}

	l_ := L + 0.3963377774*a + 0.2158037573*b
	m_ := L - 0.1055613458*a - 0.0638541728*b
	s_ := L - 0.0894841775*a - 1.2914855480*b
	l := l_ * l_ * l_
	m := m_ * m_ * m_
	s := s_ * s_ * s_

	rLin := +4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	gLin := -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	bLin := -0.0041960863*l - 0.7034186147*m + 1.7076147010*s

	toByte := func(lin float64) uint8 {
		c := math.Max(0, math.Min(1, lin))
		var srgb float64
		if c <= 0.0031308 {
			srgb = 12.92 * c
		} else {
			srgb = 1.055*math.Pow(c, 1.0/2.4) - 0.055
		}
		return uint8(math.Round(math.Max(0, math.Min(1, srgb)) * 255.0))
	}
	return toByte(rLin), toByte(gLin), toByte(bLin), true
}

// isSafeFSETemplateMarkup scans FSE HTML tags and attributes so newline/tab-separated
// on* event handlers (onbegin, ontoggle, onload), inline style= attributes, <script>/<meta>/<foreignObject>,
// and javascript:/vbscript:/data: URLs are strictly rejected.
func isSafeFSETemplateMarkup(src string) bool {
	if strings.ContainsRune(src, 0) {
		return false
	}
	n := len(src)
	for i := 0; i < n; i++ {
		if src[i] != '<' {
			continue
		}
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i+4:], "-->")
			if end < 0 {
				return false
			}
			i += 4 + end + 2
			continue
		}
		j := i + 1
		if j < n && src[j] == '/' {
			j++
		}
		for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
			j++
		}
		nameStart := j
		for j < n && ((src[j] >= 'a' && src[j] <= 'z') || (src[j] >= 'A' && src[j] <= 'Z') || (src[j] >= '0' && src[j] <= '9') || src[j] == '-') {
			j++
		}
		tagName := strings.ToLower(src[nameStart:j])
		if adminDisallowedFSETags[tagName] {
			return false
		}
		// Scan attributes until '>'
		for j < n && src[j] != '>' {
			for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r' || src[j] == '/') {
				j++
			}
			if j >= n || src[j] == '>' {
				break
			}
			aStart := j
			for j < n && src[j] != '=' && src[j] != '>' && src[j] != ' ' && src[j] != '\t' && src[j] != '\n' && src[j] != '\r' {
				j++
			}
			attrName := strings.ToLower(src[aStart:j])
			if strings.HasPrefix(attrName, "on") || attrName == "style" || attrName == "srcdoc" {
				return false
			}
			for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
				j++
			}
			if j < n && src[j] == '=' {
				j++
				for j < n && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
					j++
				}
				var val string
				if j < n && (src[j] == '"' || src[j] == '\'') {
					q := src[j]
					j++
					vStart := j
					for j < n && src[j] != q {
						j++
					}
					val = src[vStart:j]
					if j < n && src[j] == q {
						j++
					}
				} else {
					vStart := j
					for j < n && src[j] != '>' && src[j] != ' ' && src[j] != '\t' && src[j] != '\n' && src[j] != '\r' {
						j++
					}
					val = src[vStart:j]
				}
				cleanVal := strings.Builder{}
				for k := 0; k < len(val); k++ {
					if val[k] > 0x20 && val[k] != 0x7f {
						cleanVal.WriteByte(val[k])
					}
				}
				vLow := strings.ToLower(cleanVal.String())
				if strings.HasPrefix(vLow, "javascript:") || strings.HasPrefix(vLow, "vbscript:") || strings.HasPrefix(vLow, "data:") {
					return false
				}
			}
		}
		i = j
	}
	return true
}

func (p *Panel) previewHMACSecret() []byte {
	if len(p.cfg.CSRFSecret) > 0 {
		return p.cfg.CSRFSecret
	}
	if p.csrf != nil && len(p.csrf.secret) > 0 {
		return p.csrf.secret
	}
	return []byte("rawgo-admin-preview-hmac")
}

// SignCustomizerPreviewToken generates a constant-time HMAC-SHA256 preview signature bound to (tenantID, themeID).
func (p *Panel) SignCustomizerPreviewToken(tenantID, themeID string) string {
	mac := hmac.New(sha256.New, p.previewHMACSecret())
	_, _ = mac.Write([]byte("rawgo-preview-v1|" + strings.TrimSpace(tenantID) + "|" + ThemeSlugify(themeID)))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// VerifyCustomizerPreviewToken verifies an HMAC-SHA256 preview token for Customizer iframe navigation.
func (p *Panel) VerifyCustomizerPreviewToken(tenantID, themeID, sig string) bool {
	s := strings.TrimSpace(sig)
	if len(s) != 32 {
		return false
	}
	want := p.SignCustomizerPreviewToken(tenantID, themeID)
	return hmac.Equal([]byte(s), []byte(want))
}

// ExtractAdminBladeThemeHeaderAndStyles parses optional {{-- @theme ... --}} docblock metadata and
// extracts <style @themeStyle>...</style> CSS from a Blade layout theme uploaded or mounted into Admin.
func ExtractAdminBladeThemeHeaderAndStyles(src string, spec *ThemeSpec) (extractedCSS string, cleanedBlade string) {
	trimmed := strings.TrimLeft(src, " \t\r\n")
	if strings.HasPrefix(trimmed, "{{--") {
		if endIdx := strings.Index(trimmed[4:], "--}}"); endIdx >= 0 && spec != nil {
			body := trimmed[4 : 4+endIdx]
			if strings.Contains(strings.ToLower(body), "@theme") || strings.Contains(strings.ToLower(body), "theme name:") {
				for _, rawLn := range strings.Split(body, "\n") {
					ln := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawLn), "*"))
					if ln == "" || strings.EqualFold(ln, "@theme") {
						continue
					}
					ln = strings.TrimPrefix(ln, "@")
					colon := strings.IndexByte(ln, ':')
					if colon <= 0 {
						continue
					}
					k := strings.ToLower(strings.TrimSpace(ln[:colon]))
					v := strings.Trim(strings.TrimSpace(ln[colon+1:]), `"'`)
					if v == "" {
						continue
					}
					switch k {
					case "id", "slug":
						if spec.ID == "" {
							spec.ID = ThemeSlugify(v)
						}
					case "name", "title", "theme name":
						if spec.Title == "" {
							spec.Title = v
						}
					case "parent", "template", "extends":
						if spec.ChildOf == "" {
							spec.ChildOf = ThemeSlugify(v)
						}
					case "version":
						if spec.Version == "" {
							spec.Version = v
						}
					case "author":
						if spec.Author == "" {
							spec.Author = v
						}
					case "description":
						if spec.Description == "" {
							spec.Description = v
						}
					case "color_scheme", "color-scheme", "scheme", "palette", "palette_tone", "palette-tone", "tone":
						if spec.PaletteTone == "" {
							spec.PaletteTone = strings.ToLower(v)
						}
					}
				}
			}
		}
	}
	if !strings.Contains(src, "@themeStyle") && !strings.Contains(src, "data-theme-style") {
		return "", src
	}
	var htmlBuf, cssBuf strings.Builder
	lower := strings.ToLower(src)
	pos := 0
	for pos < len(src) {
		relOpen := strings.Index(lower[pos:], "<style")
		if relOpen < 0 {
			htmlBuf.WriteString(src[pos:])
			break
		}
		openIdx := pos + relOpen
		gtRel := strings.IndexByte(src[openIdx:], '>')
		if gtRel < 0 {
			htmlBuf.WriteString(src[pos:])
			break
		}
		gtIdx := openIdx + gtRel
		attrsLow := lower[openIdx:gtIdx]
		if !strings.Contains(attrsLow, "@themestyle") && !strings.Contains(attrsLow, "data-theme-style") {
			htmlBuf.WriteString(src[pos : gtIdx+1])
			pos = gtIdx + 1
			continue
		}
		closeRel := strings.Index(lower[gtIdx+1:], "</style>")
		if closeRel < 0 {
			htmlBuf.WriteString(src[pos:])
			break
		}
		closeIdx := gtIdx + 1 + closeRel
		htmlBuf.WriteString(src[pos:openIdx])
		inner := strings.TrimSpace(src[gtIdx+1 : closeIdx])
		if inner != "" {
			if cssBuf.Len() > 0 {
				cssBuf.WriteByte('\n')
			}
			cssBuf.WriteString(inner)
		}
		pos = closeIdx + len("</style>")
	}
	return cssBuf.String(), htmlBuf.String()
}
