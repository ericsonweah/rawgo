package sdspa

import (
	"bytes"
	"html"
	"strings"
)

// AssetRef describes a stylesheet or script asset discovered in or declared for a page.
type AssetRef struct {
	Href        string
	Src         string
	Rel         string
	Type        string
	Integrity   string
	CrossOrigin string
	Nonce       string
	Defer       bool
	Async       bool
	Required    bool
	EvalMode    string // "" | "once" | "always"
	RawTagHTML  string
}

// MetaTag represents a <meta> element extracted from <head>.
type MetaTag struct {
	Name       string
	Property   string
	HTTPSEquiv string
	Content    string
	RawTagHTML string
}

// ExtractedOutlet holds the parsed outer and inner HTML of a named SDSPA outlet region.
type ExtractedOutlet struct {
	Name      string
	TagName   string
	OuterHTML string
	InnerHTML string
}

// OOBFragment holds an out-of-band region swap discovered via [data-sdspa-oob] or <template data-sdspa-oob>.
type OOBFragment struct {
	Target    string
	Swap      SwapMode
	OuterHTML string
	InnerHTML string
}

// ParsedDocument summarizes the SDSPA-relevant metadata and regions of a server-rendered HTML document.
type ParsedDocument struct {
	IsFullDocument bool
	Lang           string
	Layout         string
	Title          string
	CanonicalURL   string
	MetaTags       []MetaTag
	Stylesheets    []AssetRef
	Scripts        []AssetRef
	Outlets        map[string]ExtractedOutlet
	OutletOrder    []string
	OOB            []OOBFragment
}

func isHTMLVoidTag(tag string) bool {
	switch tag {
	case "area", "base", "br", "col", "embed", "hr", "img", "input",
		"link", "meta", "param", "source", "track", "wbr":
		return true
	default:
		return false
	}
}

func isRawTextTag(tag string) bool {
	switch tag {
	case "script", "style", "textarea", "title":
		return true
	default:
		return false
	}
}

type openFrame struct {
	tag        string
	start      int
	innerStart int
	outletName string
	oobTarget  string
	oobSwap    SwapMode
	isHead     bool
}

type attrPair struct {
	name string
	val  string
}

type attrList []attrPair

func (a attrList) get(key string) (string, bool) {
	for i := len(a) - 1; i >= 0; i-- {
		if a[i].name == key {
			return a[i].val, true
		}
	}
	return "", false
}

func (a attrList) val(key string) string {
	v, _ := a.get(key)
	return v
}

func (a attrList) firstNonEmpty(keys ...string) string {
	for _, k := range keys {
		if v, ok := a.get(k); ok {
			if tv := strings.TrimSpace(v); tv != "" {
				return tv
			}
		}
	}
	return ""
}

// AnalyzeHTML scans an HTML document or fragment using an allocation-conscious HTML5-aware tokenizer
// (handling comments, void tags, self-closing tags, and raw-text <script>/<style>/<textarea>/<title> blocks)
// without requiring golang.org/x/net/html or any external package.
func AnalyzeHTML(src string) ParsedDocument {
	doc := ParsedDocument{
		Outlets: make(map[string]ExtractedOutlet, 2),
	}
	n := len(src)
	stack := make([]openFrame, 0, 16)
	attrScratch := make(attrList, 0, 12)
	inHead := false

	i := 0
	for i < n {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			break
		}
		pos := i + lt
		if pos+1 >= n {
			break
		}

		next := src[pos+1]

		// 1. HTML comment <!-- ... -->
		if next == '!' && pos+3 < n && src[pos+2] == '-' && src[pos+3] == '-' {
			end := strings.Index(src[pos+4:], "-->")
			if end < 0 {
				break
			}
			i = pos + 4 + end + 3
			continue
		}

		// 2. Declaration / CDATA <!DOCTYPE ...> or <?...?>
		if next == '!' || next == '?' {
			end := strings.IndexByte(src[pos+2:], '>')
			if end < 0 {
				break
			}
			i = pos + 2 + end + 1
			continue
		}

		// 3. Closing tag </tag...>
		if next == '/' {
			tagEnd, closeTag := parseCloseTag(src, pos)
			if tagEnd < 0 {
				i = pos + 1
				continue
			}
			if closeTag != "" && len(stack) > 0 {
				matchIdx := -1
				for s := len(stack) - 1; s >= 0; s-- {
					if stack[s].tag == closeTag {
						matchIdx = s
						break
					}
				}
				if matchIdx >= 0 {
					for s := len(stack) - 1; s >= matchIdx; s-- {
						fr := stack[s]
						if fr.isHead {
							inHead = false
						}
						if s == matchIdx {
							if fr.outletName != "" {
								if _, exists := doc.Outlets[fr.outletName]; !exists {
									doc.OutletOrder = append(doc.OutletOrder, fr.outletName)
								}
								doc.Outlets[fr.outletName] = ExtractedOutlet{
									Name:      fr.outletName,
									TagName:   fr.tag,
									OuterHTML: src[fr.start:tagEnd],
									InnerHTML: src[fr.innerStart:pos],
								}
							}
							if fr.oobTarget != "" {
								doc.OOB = append(doc.OOB, OOBFragment{
									Target:    fr.oobTarget,
									Swap:      fr.oobSwap,
									OuterHTML: src[fr.start:tagEnd],
									InnerHTML: src[fr.innerStart:pos],
								})
							}
						}
					}
					stack = stack[:matchIdx]
				}
			}
			i = tagEnd
			continue
		}

		// 4. Opening tag <tag attr="val" ...>
		if !isASCIIAlpha(next) {
			i = pos + 1
			continue
		}
		var tag string
		var selfClose bool
		var tagEnd int
		tagEnd, tag, selfClose, attrScratch = parseOpenTag(src, pos, attrScratch[:0])
		if tagEnd < 0 {
			i = pos + 1
			continue
		}
		attrs := attrScratch
		rawTag := src[pos:tagEnd]

		switch tag {
		case "html":
			doc.IsFullDocument = true
			if lang, ok := attrs.get("lang"); ok && doc.Lang == "" {
				doc.Lang = lang
			}
			if layout := attrs.firstNonEmpty("data-sdspa-layout", "data-raw-spa-layout"); layout != "" && doc.Layout == "" {
				doc.Layout = layout
			}
		case "body":
			if layout := attrs.firstNonEmpty("data-sdspa-layout", "data-raw-spa-layout"); layout != "" && doc.Layout == "" {
				doc.Layout = layout
			}
		case "head":
			inHead = true
		case "meta":
			if inHead || !doc.IsFullDocument {
				name := attrs.val("name")
				prop := attrs.val("property")
				if name != "" || prop != "" {
					doc.MetaTags = append(doc.MetaTags, MetaTag{
						Name:       name,
						Property:   prop,
						HTTPSEquiv: attrs.val("http-equiv"),
						Content:    attrs.val("content"),
						RawTagHTML: rawTag,
					})
				}
			}
		case "link":
			rel := asciiLowerIfNeeded(strings.TrimSpace(attrs.val("rel")))
			href := strings.TrimSpace(attrs.val("href"))
			if href != "" {
				if rel == "canonical" && doc.CanonicalURL == "" {
					doc.CanonicalURL = href
				} else if rel == "stylesheet" {
					_, reqAttr := attrs.get("data-sdspa-required")
					doc.Stylesheets = append(doc.Stylesheets, AssetRef{
						Href:        href,
						Rel:         rel,
						Integrity:   attrs.val("integrity"),
						CrossOrigin: attrs.val("crossorigin"),
						Nonce:       attrs.val("nonce"),
						Required:    reqAttr || attrs.val("data-sdspa-optional") != "true",
						RawTagHTML:  rawTag,
					})
				}
			}
		}

		if isRawTextTag(tag) && !selfClose {
			innerStart := tagEnd
			innerEnd, afterClose := findRawTextEnd(src, innerStart, tag)
			if tag == "title" && doc.Title == "" {
				doc.Title = strings.TrimSpace(unescapeIfNeeded(src[innerStart:innerEnd]))
			} else if tag == "script" {
				srcAttr := strings.TrimSpace(attrs.val("src"))
				evalMode := asciiLowerIfNeeded(strings.TrimSpace(attrs.val("data-sdspa-eval")))
				if srcAttr != "" || evalMode == "always" || evalMode == "once" {
					_, hasDefer := attrs.get("defer")
					_, hasAsync := attrs.get("async")
					_, hasReq := attrs.get("data-sdspa-required")
					doc.Scripts = append(doc.Scripts, AssetRef{
						Src:         srcAttr,
						Type:        attrs.val("type"),
						Integrity:   attrs.val("integrity"),
						CrossOrigin: attrs.val("crossorigin"),
						Nonce:       attrs.val("nonce"),
						Defer:       hasDefer,
						Async:       hasAsync,
						Required:    hasReq || (srcAttr != "" && attrs.val("data-sdspa-optional") != "true"),
						EvalMode:    evalMode,
						RawTagHTML:  src[pos:afterClose],
					})
				}
			}
			i = afterClose
			continue
		}

		if selfClose || isHTMLVoidTag(tag) {
			i = tagEnd
			continue
		}

		outletName := ""
		if len(attrs) > 0 {
			if v, has := attrs.get("data-sdspa-outlet"); has {
				if tv := strings.TrimSpace(v); tv != "" {
					outletName = tv
				} else {
					outletName = "main"
				}
			} else if v, has := attrs.get("data-raw-spa-outlet"); has {
				if tv := strings.TrimSpace(v); tv != "" {
					outletName = tv
				} else {
					outletName = "main"
				}
			}
		}

		oobTarget := ""
		oobSwap := SwapMorph
		if len(attrs) > 0 {
			if v, has := attrs.get("data-sdspa-oob"); has {
				oobTarget = strings.TrimSpace(v)
				if sv := strings.TrimSpace(attrs.val("data-sdspa-swap")); sv != "" {
					oobSwap = SwapMode(sv)
				}
			}
		}

		stack = append(stack, openFrame{
			tag:        tag,
			start:      pos,
			innerStart: tagEnd,
			outletName: outletName,
			oobTarget:  oobTarget,
			oobSwap:    oobSwap,
			isHead:     tag == "head",
		})
		i = tagEnd
	}

	return doc
}

// BuildPartialHTML constructs a compact, valid HTML5 SDSPA partial payload containing
// the document's <head> metadata (title, canonical link, meta tags, stylesheets, external scripts)
// and ONLY the requested outlets + any out-of-band updates.
func BuildPartialHTML(doc ParsedDocument, requestedOutlets []string) (string, bool) {
	if !doc.IsFullDocument || len(doc.Outlets) == 0 {
		return "", false
	}

	var targets []string
	if len(requestedOutlets) == 0 {
		targets = doc.OutletOrder
	} else {
		targets = make([]string, 0, len(requestedOutlets))
		for _, reqName := range requestedOutlets {
			if _, ok := doc.Outlets[reqName]; !ok {
				return "", false
			}
			targets = append(targets, reqName)
		}
	}
	if len(targets) == 0 {
		return "", false
	}

	approxLen := 256
	for _, name := range targets {
		approxLen += len(doc.Outlets[name].OuterHTML)
	}
	var buf bytes.Buffer
	buf.Grow(approxLen)
	buf.WriteString(`<!DOCTYPE html><html data-sdspa-partial="1"`)
	if doc.Lang != "" {
		buf.WriteString(` lang="`)
		buf.WriteString(escapeAttrIfNeeded(doc.Lang))
		buf.WriteByte('"')
	}
	if doc.Layout != "" {
		buf.WriteString(` data-sdspa-layout="`)
		buf.WriteString(escapeAttrIfNeeded(doc.Layout))
		buf.WriteByte('"')
	}
	buf.WriteString(`><head><meta charset="utf-8">`)
	if doc.Title != "" {
		buf.WriteString(`<title>`)
		buf.WriteString(escapeAttrIfNeeded(doc.Title))
		buf.WriteString(`</title>`)
	}
	if doc.CanonicalURL != "" {
		buf.WriteString(`<link rel="canonical" href="`)
		buf.WriteString(escapeAttrIfNeeded(doc.CanonicalURL))
		buf.WriteString(`">`)
	}
	for _, mt := range doc.MetaTags {
		if strings.EqualFold(mt.Name, "charset") {
			continue
		}
		buf.WriteString(mt.RawTagHTML)
	}
	for _, ss := range doc.Stylesheets {
		buf.WriteString(ss.RawTagHTML)
	}
	for _, sc := range doc.Scripts {
		if sc.Src != "" || sc.EvalMode != "" {
			buf.WriteString(sc.RawTagHTML)
		}
	}
	buf.WriteString(`</head><body>`)
	for _, name := range targets {
		buf.WriteString(doc.Outlets[name].OuterHTML)
	}
	for _, oob := range doc.OOB {
		buf.WriteString(oob.OuterHTML)
	}
	buf.WriteString(`</body></html>`)
	return buf.String(), true
}

func asciiLowerIfNeeded(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			return strings.ToLower(s)
		}
	}
	return s
}

func unescapeIfNeeded(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	return html.UnescapeString(s)
}

func escapeAttrIfNeeded(s string) string {
	if !strings.ContainsAny(s, `&<>"'`) {
		return s
	}
	return html.EscapeString(s)
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isTagNameChar(b byte) bool {
	return isASCIIAlpha(b) || (b >= '0' && b <= '9') || b == '-' || b == ':' || b == '_'
}

func parseCloseTag(src string, pos int) (endPos int, tag string) {
	n := len(src)
	i := pos + 2
	for i < n && isSpaceByte(src[i]) {
		i++
	}
	nameStart := i
	for i < n && isTagNameChar(src[i]) {
		i++
	}
	tag = asciiLowerIfNeeded(src[nameStart:i])
	gt := strings.IndexByte(src[i:], '>')
	if gt < 0 {
		return -1, ""
	}
	return i + gt + 1, tag
}

func parseOpenTag(src string, pos int, attrs attrList) (endPos int, tag string, selfClose bool, outAttrs attrList) {
	n := len(src)
	i := pos + 1
	nameStart := i
	for i < n && isTagNameChar(src[i]) {
		i++
	}
	if i == nameStart {
		return -1, "", false, attrs
	}
	tag = asciiLowerIfNeeded(src[nameStart:i])

	// Ultra-fast path for attribute-free tags (<td>, <tr>, <span>, <ul>, <li>, <p>, etc.)
	if i < n && src[i] == '>' {
		return i + 1, tag, false, attrs
	}

	for i < n {
		for i < n && isSpaceByte(src[i]) {
			i++
		}
		if i >= n {
			return -1, "", false, attrs
		}
		if src[i] == '>' {
			return i + 1, tag, selfClose, attrs
		}
		if src[i] == '/' {
			selfClose = true
			i++
			continue
		}

		aStart := i
		for i < n && !isSpaceByte(src[i]) && src[i] != '=' && src[i] != '>' && src[i] != '/' {
			i++
		}
		if i == aStart {
			i++
			continue
		}
		aName := asciiLowerIfNeeded(src[aStart:i])
		for i < n && isSpaceByte(src[i]) {
			i++
		}
		if i < n && src[i] == '=' {
			i++
			for i < n && isSpaceByte(src[i]) {
				i++
			}
			if i >= n {
				return -1, "", false, attrs
			}
			if src[i] == '"' || src[i] == '\'' {
				quote := src[i]
				i++
				vStart := i
				qRel := strings.IndexByte(src[i:], quote)
				if qRel < 0 {
					return -1, "", false, attrs
				}
				i += qRel
				attrs = append(attrs, attrPair{name: aName, val: unescapeIfNeeded(src[vStart:i])})
				i++
			} else {
				vStart := i
				for i < n && !isSpaceByte(src[i]) && src[i] != '>' {
					i++
				}
				attrs = append(attrs, attrPair{name: aName, val: unescapeIfNeeded(src[vStart:i])})
			}
		} else {
			attrs = append(attrs, attrPair{name: aName, val: ""})
		}
	}
	return -1, "", false, attrs
}

func findRawTextEnd(src string, start int, tag string) (innerEnd int, afterClose int) {
	n := len(src)
	tLen := len(tag)
	i := start
	for i < n {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			return n, n
		}
		pos := i + lt
		if pos+2+tLen < n && src[pos+1] == '/' && strings.EqualFold(src[pos+2:pos+2+tLen], tag) {
			nextCh := src[pos+2+tLen]
			if nextCh == '>' || isSpaceByte(nextCh) || nextCh == '/' {
				gt := strings.IndexByte(src[pos+2+tLen:], '>')
				if gt >= 0 {
					return pos, pos + 2 + tLen + gt + 1
				}
			}
		}
		i = pos + 1
	}
	return n, n
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}
