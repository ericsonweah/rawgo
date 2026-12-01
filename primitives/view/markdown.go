package view

import (
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// MarkdownOptions configures CommonMark rendering and HTML trust policy.
type MarkdownOptions struct {
	// Trusted allows safe structural HTML tags while still stripping <script>, <iframe>,
	// <object>, <embed>, on* event handlers, and javascript:/vbscript:/data: URLs.
	// When false (the default), all raw HTML tags are HTML-escaped.
	Trusted bool
	// HeadingIDPrefix is an optional prefix prepended to deterministic heading id slugs.
	HeadingIDPrefix string
	// bladeEscaped holds pre-escaped Blade interpolation values keyed by placeholder token.
	bladeEscaped map[string]string
}

// MarkdownBlockType identifies a parsed CommonMark block node.
type MarkdownBlockType string

const (
	MDBlockHeading    MarkdownBlockType = "heading"
	MDBlockParagraph  MarkdownBlockType = "paragraph"
	MDBlockCodeFence  MarkdownBlockType = "code_block"
	MDBlockBlockquote MarkdownBlockType = "blockquote"
	MDBlockList       MarkdownBlockType = "list"
	MDBlockTable      MarkdownBlockType = "table"
	MDBlockThematicHR MarkdownBlockType = "hr"
	MDBlockRawHTML    MarkdownBlockType = "raw_html"
)

// MarkdownListItem represents a single item in an ordered, unordered, or task list.
type MarkdownListItem struct {
	Checked *bool // nil for normal list item, non-nil for task list item ([ ] / [x])
	Inlines []MarkdownInline
	Blocks  []MarkdownBlock
}

// MarkdownBlock represents a block-level node in a MarkdownDocument.
type MarkdownBlock struct {
	Type       MarkdownBlockType
	Level      int    // 1..6 for headings
	Lang       string // info language for fenced code blocks
	Text       string // raw text for code blocks or raw HTML blocks
	Ordered    bool   // true for <ol>, false for <ul>
	Start      int    // starting number for <ol>
	Items      []MarkdownListItem
	Children   []MarkdownBlock    // nested blocks inside blockquote
	Inlines    []MarkdownInline   // heading or paragraph inline nodes
	Alignments []string           // "left", "center", "right", "" for tables
	Header     [][]MarkdownInline // table header cells
	Rows       [][][]MarkdownInline
}

// MarkdownInlineType identifies a parsed CommonMark inline node.
type MarkdownInlineType string

const (
	MDInlineText          MarkdownInlineType = "text"
	MDInlineCode          MarkdownInlineType = "code"
	MDInlineLineBreak     MarkdownInlineType = "br"
	MDInlineSoftBreak     MarkdownInlineType = "softbreak"
	MDInlineStrong        MarkdownInlineType = "strong"
	MDInlineEm            MarkdownInlineType = "em"
	MDInlineDel           MarkdownInlineType = "del"
	MDInlineLink          MarkdownInlineType = "link"
	MDInlineImage         MarkdownInlineType = "image"
	MDInlineRawHTML       MarkdownInlineType = "raw_html"
	MDInlinePreEscapedVal MarkdownInlineType = "pre_escaped"
)

// MarkdownInline represents an inline node inside a heading, paragraph, list item, or table cell.
type MarkdownInline struct {
	Type     MarkdownInlineType
	Text     string
	URL      string
	Title    string
	Children []MarkdownInline
}

// MarkdownDocument is the root AST produced by ParseMarkdown.
type MarkdownDocument struct {
	Blocks []MarkdownBlock
}

const (
	maxMDRenderCacheEntries = 512
	maxMDRenderCacheSrcLen  = 4096
	maxMDRenderCacheValLen  = 4096
	maxMDRenderCacheKeyLen  = 128
	maxMDRenderCachePrefLen = 256
)

type mdRenderCacheKey struct {
	src     string
	prefix  string
	k0, v0  string
	k1, v1  string
	k2, v2  string
	k3, v3  string
	escLen  uint8
	trusted bool
}

var (
	mdRenderCachePtr  atomic.Pointer[map[mdRenderCacheKey]string]
	mdRenderCacheMu   sync.Mutex
	mdRenderCacheRing [maxMDRenderCacheEntries]mdRenderCacheKey
	mdRenderCacheHand int
)

func buildMDRenderCacheKey(src string, opts MarkdownOptions) (mdRenderCacheKey, bool) {
	escCount := len(opts.bladeEscaped)
	if len(src) > maxMDRenderCacheSrcLen || len(opts.HeadingIDPrefix) > maxMDRenderCachePrefLen || escCount > 4 {
		return mdRenderCacheKey{}, false
	}
	key := mdRenderCacheKey{
		src:     src,
		prefix:  opts.HeadingIDPrefix,
		escLen:  uint8(escCount),
		trusted: opts.Trusted,
	}
	if escCount == 0 {
		return key, true
	}
	if escCount == 1 {
		for k, v := range opts.bladeEscaped {
			if len(k) > maxMDRenderCacheKeyLen || len(v) > maxMDRenderCacheValLen {
				return mdRenderCacheKey{}, false
			}
			key.k0, key.v0 = k, v
		}
		return key, true
	}
	var kv [4]struct{ k, v string }
	totalValBytes := 0
	idx := 0
	for k, v := range opts.bladeEscaped {
		if len(k) > maxMDRenderCacheKeyLen || len(v) > maxMDRenderCacheValLen {
			return mdRenderCacheKey{}, false
		}
		totalValBytes += len(v)
		if totalValBytes > maxMDRenderCacheValLen {
			return mdRenderCacheKey{}, false
		}
		kv[idx].k = k
		kv[idx].v = v
		idx++
	}
	for i := 1; i < idx; i++ {
		cur := kv[i]
		j := i - 1
		for j >= 0 && kv[j].k > cur.k {
			kv[j+1] = kv[j]
			j--
		}
		kv[j+1] = cur
	}
	key.k0, key.v0 = kv[0].k, kv[0].v
	key.k1, key.v1 = kv[1].k, kv[1].v
	if idx > 2 {
		key.k2, key.v2 = kv[2].k, kv[2].v
		if idx > 3 {
			key.k3, key.v3 = kv[3].k, kv[3].v
		}
	}
	return key, true
}

// RenderMarkdownHTML parses CommonMark source and renders safe, deterministic HTML.
func RenderMarkdownHTML(src string, opts MarkdownOptions) (string, error) {
	cacheKey, cacheable := buildMDRenderCacheKey(src, opts)
	if cacheable {
		if m := mdRenderCachePtr.Load(); m != nil {
			if cached, ok := (*m)[cacheKey]; ok {
				return cached, nil
			}
		}
	}
	doc := parseMarkdownWithPlaceholders(src, opts.bladeEscaped)
	var sb strings.Builder
	sb.Grow(len(src) + len(src)/4 + 32)
	var slugCounts map[string]int
	renderBlocksHTML(&sb, doc.Blocks, opts, &slugCounts)
	rendered := strings.TrimSpace(sb.String())
	if cacheable {
		mdRenderCacheMu.Lock()
		cur := mdRenderCachePtr.Load()
		curLen := 0
		if cur == nil {
			mdRenderCacheHand = 0
		} else {
			if existing, ok := (*cur)[cacheKey]; ok {
				mdRenderCacheMu.Unlock()
				return existing, nil
			}
			curLen = len(*cur)
		}
		hasEvict := curLen >= maxMDRenderCacheEntries
		var evictKey mdRenderCacheKey
		if hasEvict {
			evictKey = mdRenderCacheRing[mdRenderCacheHand]
		}
		nextCap := curLen + 8
		if nextCap > maxMDRenderCacheEntries {
			nextCap = maxMDRenderCacheEntries
		}
		nextMap := make(map[mdRenderCacheKey]string, nextCap)
		if cur != nil {
			for k, v := range *cur {
				if hasEvict && k == evictKey {
					continue
				}
				nextMap[k] = v
			}
		}
		for len(nextMap) >= maxMDRenderCacheEntries {
			for k := range nextMap {
				delete(nextMap, k)
				break
			}
		}
		nextMap[cacheKey] = rendered
		mdRenderCacheRing[mdRenderCacheHand] = cacheKey
		mdRenderCacheHand = (mdRenderCacheHand + 1) % maxMDRenderCacheEntries
		mdRenderCachePtr.Store(&nextMap)
		mdRenderCacheMu.Unlock()
	}
	return rendered, nil
}

// RenderMarkdownInline parses CommonMark inline formatting and renders safe inline HTML without outer <p> tags.
func RenderMarkdownInline(src string, opts MarkdownOptions) (string, error) {
	normalized := normalizeMarkdownLineEndings(src)
	inlines := parseMarkdownInlines(strings.TrimSpace(normalized), opts.bladeEscaped)
	var sb strings.Builder
	sb.Grow(len(src) + 16)
	renderInlinesHTML(&sb, inlines, opts)
	return strings.TrimSpace(sb.String()), nil
}

// RenderMarkdownText parses CommonMark source and renders clean plain text with formatting stripped.
func RenderMarkdownText(src string) string {
	doc := ParseMarkdown(src)
	var sb strings.Builder
	sb.Grow(len(src))
	renderBlocksText(&sb, doc.Blocks)
	return strings.TrimSpace(sb.String())
}

// ParseMarkdown parses CommonMark source into a deterministic MarkdownDocument AST.
func ParseMarkdown(src string) *MarkdownDocument {
	return parseMarkdownWithPlaceholders(src, nil)
}

func normalizeMarkdownLineEndings(src string) string {
	if strings.IndexByte(src, '\r') == -1 {
		return src
	}
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	return strings.ReplaceAll(normalized, "\r", "\n")
}

func parseMarkdownWithPlaceholders(src string, bladeEsc map[string]string) *MarkdownDocument {
	normalized := normalizeMarkdownLineEndings(src)
	lines := strings.Split(normalized, "\n")
	blocks := parseMarkdownBlocks(lines, bladeEsc)
	return &MarkdownDocument{Blocks: blocks}
}

func countLeadingSpaces(s string) (spaces int, byteOffset int) {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			spaces++
			byteOffset++
		} else if s[i] == '\t' {
			spaces += 4 - (spaces % 4)
			byteOffset++
		} else {
			break
		}
	}
	return spaces, byteOffset
}

func stripUpToLeadingSpaces(s string, maxSpaces int) string {
	spaces := 0
	i := 0
	for i < len(s) && spaces < maxSpaces {
		if s[i] == ' ' {
			spaces++
			i++
		} else if s[i] == '\t' {
			tabWidth := 4 - (spaces % 4)
			if spaces+tabWidth <= maxSpaces {
				spaces += tabWidth
				i++
			} else {
				rem := tabWidth - (maxSpaces - spaces)
				return strings.Repeat(" ", rem) + s[i+1:]
			}
		} else {
			break
		}
	}
	return s[i:]
}

func isBlankLine(line string) bool {
	return strings.TrimSpace(line) == ""
}

func matchThematicBreak(line string) bool {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return false
	}
	rest := strings.TrimSpace(line[off:])
	if len(rest) < 3 {
		return false
	}
	ch := rest[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == ch {
			count++
		} else if c != ' ' && c != '\t' {
			return false
		}
	}
	return count >= 3
}

func matchATXHeading(line string) (level int, content string, ok bool) {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return 0, "", false
	}
	rest := line[off:]
	hashes := 0
	for hashes < len(rest) && rest[hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 {
		return 0, "", false
	}
	if hashes < len(rest) && rest[hashes] != ' ' && rest[hashes] != '\t' {
		return 0, "", false
	}
	body := strings.TrimSpace(rest[hashes:])
	// Strip optional closing ### sequence preceded by space
	if body != "" {
		endHashes := len(body)
		for endHashes > 0 && body[endHashes-1] == '#' {
			endHashes--
		}
		if endHashes == 0 {
			body = ""
		} else if endHashes < len(body) && (body[endHashes-1] == ' ' || body[endHashes-1] == '\t') {
			body = strings.TrimSpace(body[:endHashes])
		}
	}
	return hashes, body, true
}

func matchFenceOpen(line string) (fenceChar byte, fenceLen int, indent int, lang string, ok bool) {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return 0, 0, 0, "", false
	}
	rest := line[off:]
	if len(rest) < 3 {
		return 0, 0, 0, "", false
	}
	ch := rest[0]
	if ch != '`' && ch != '~' {
		return 0, 0, 0, "", false
	}
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, 0, "", false
	}
	info := strings.TrimSpace(rest[n:])
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, 0, "", false
	}
	langFields := strings.Fields(info)
	if len(langFields) > 0 {
		lang = langFields[0]
	}
	return ch, n, lead, lang, true
}

func matchFenceClose(line string, fenceChar byte, minLen int) bool {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return false
	}
	rest := strings.TrimSpace(line[off:])
	if len(rest) < minLen {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] != fenceChar {
			return false
		}
	}
	return true
}

func matchBlockquoteLine(line string) (inner string, ok bool) {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return "", false
	}
	rest := line[off:]
	if !strings.HasPrefix(rest, ">") {
		return "", false
	}
	after := rest[1:]
	if strings.HasPrefix(after, " ") {
		after = after[1:]
	} else if strings.HasPrefix(after, "\t") {
		after = "   " + after[1:]
	}
	return after, true
}

type listMarker struct {
	ordered    bool
	markerChar byte
	startNum   int
	contentCol int
	rest       string
}

func matchListItem(line string) (listMarker, bool) {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return listMarker{}, false
	}
	rest := line[off:]
	if rest == "" {
		return listMarker{}, false
	}
	// Unordered: -, *, +
	if rest[0] == '-' || rest[0] == '*' || rest[0] == '+' {
		if matchThematicBreak(line) {
			return listMarker{}, false
		}
		if len(rest) == 1 {
			return listMarker{ordered: false, markerChar: rest[0], startNum: 1, contentCol: lead + 2, rest: ""}, true
		}
		if rest[1] == ' ' || rest[1] == '\t' {
			sp, spOff := countLeadingSpaces(rest[1:])
			if sp > 4 {
				sp = 1
				spOff = 1
			}
			return listMarker{
				ordered:    false,
				markerChar: rest[0],
				startNum:   1,
				contentCol: lead + 1 + sp,
				rest:       rest[1+spOff:],
			}, true
		}
		return listMarker{}, false
	}
	// Ordered: 1. or 1)
	d := 0
	for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d < len(rest) && (rest[d] == '.' || rest[d] == ')') {
		num, err := strconv.Atoi(rest[:d])
		if err != nil {
			return listMarker{}, false
		}
		delim := rest[d]
		after := rest[d+1:]
		if after == "" {
			return listMarker{ordered: true, markerChar: delim, startNum: num, contentCol: lead + d + 2, rest: ""}, true
		}
		if after[0] == ' ' || after[0] == '\t' {
			sp, spOff := countLeadingSpaces(after)
			if sp > 4 {
				sp = 1
				spOff = 1
			}
			return listMarker{
				ordered:    true,
				markerChar: delim,
				startNum:   num,
				contentCol: lead + d + 1 + sp,
				rest:       after[spOff:],
			}, true
		}
	}
	return listMarker{}, false
}

func splitPipeTableRow(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || !strings.Contains(trimmed, "|") {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "|") {
		trimmed = trimmed[1:]
	}
	if strings.HasSuffix(trimmed, "|") && !strings.HasSuffix(trimmed, `\|`) {
		trimmed = trimmed[:len(trimmed)-1]
	}
	var cells []string
	var cur strings.Builder
	inCode := false
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch == '\\' && i+1 < len(trimmed) && trimmed[i+1] == '|' && !inCode {
			cur.WriteByte('|')
			i++
			continue
		}
		if ch == '`' {
			inCode = !inCode
			cur.WriteByte(ch)
			continue
		}
		if ch == '|' && !inCode {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells, len(cells) >= 1
}

func matchTableDelimiterRow(line string, expectedCols int) ([]string, bool) {
	cells, ok := splitPipeTableRow(line)
	if !ok || len(cells) != expectedCols {
		return nil, false
	}
	aligns := make([]string, len(cells))
	for idx, cell := range cells {
		c := strings.TrimSpace(cell)
		if c == "" {
			return nil, false
		}
		left := strings.HasPrefix(c, ":")
		right := strings.HasSuffix(c, ":")
		core := strings.TrimSuffix(strings.TrimPrefix(c, ":"), ":")
		if len(core) < 3 {
			return nil, false
		}
		for i := 0; i < len(core); i++ {
			if core[i] != '-' {
				return nil, false
			}
		}
		switch {
		case left && right:
			aligns[idx] = "center"
		case left:
			aligns[idx] = "left"
		case right:
			aligns[idx] = "right"
		default:
			aligns[idx] = ""
		}
	}
	return aligns, true
}

var markdownHTMLBlockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "base": true, "blockquote": true,
	"details": true, "dialog": true, "div": true, "dl": true, "dt": true, "dd": true,
	"fieldset": true, "figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "iframe": true, "main": true, "nav": true,
	"object": true, "ol": true, "p": true, "pre": true, "script": true,
	"section": true, "style": true, "summary": true, "table": true, "thead": true,
	"tbody": true, "tr": true, "th": true, "td": true, "ul": true,
}

func isHTMLBlockStart(line string) bool {
	lead, off := countLeadingSpaces(line)
	if lead > 3 {
		return false
	}
	rest := line[off:]
	if len(rest) < 2 || rest[0] != '<' {
		return false
	}
	if strings.HasPrefix(rest, "<!--") {
		return true
	}
	p := 1
	if rest[p] == '/' {
		p++
	}
	if p >= len(rest) {
		return false
	}
	c0 := rest[p]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z')) {
		return false
	}
	nameStart := p
	p++
	for p < len(rest) {
		c := rest[p]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			p++
			continue
		}
		break
	}
	if p < len(rest) {
		c := rest[p]
		if c != ' ' && c != '\t' && c != '>' && !(c == '/' && p+1 < len(rest) && rest[p+1] == '>') {
			return false
		}
	}
	rawTag := rest[nameStart:p]
	var lowerBuf [16]byte
	if len(rawTag) <= len(lowerBuf) {
		for i := 0; i < len(rawTag); i++ {
			b := rawTag[i]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			lowerBuf[i] = b
		}
		return markdownHTMLBlockTags[string(lowerBuf[:len(rawTag)])]
	}
	return markdownHTMLBlockTags[strings.ToLower(rawTag)]
}

func parseMarkdownBlocks(lines []string, bladeEsc map[string]string) []MarkdownBlock {
	var blocks []MarkdownBlock
	i := 0
	n := len(lines)

	for i < n {
		line := lines[i]
		if isBlankLine(line) {
			i++
			continue
		}

		// 1. Fenced code block
		if fChar, fLen, fIndent, fLang, ok := matchFenceOpen(line); ok {
			i++
			var codeLines []string
			for i < n {
				if matchFenceClose(lines[i], fChar, fLen) {
					i++
					break
				}
				codeLines = append(codeLines, stripUpToLeadingSpaces(lines[i], fIndent))
				i++
			}
			blocks = append(blocks, MarkdownBlock{
				Type: MDBlockCodeFence,
				Lang: resolveBladeEscSentinels(fLang, bladeEsc),
				Text: resolveBladeEscSentinels(strings.Join(codeLines, "\n"), bladeEsc),
			})
			continue
		}

		// 2. Indented code block (4+ leading spaces)
		if lead, _ := countLeadingSpaces(line); lead >= 4 {
			var codeLines []string
			for i < n {
				curLead, _ := countLeadingSpaces(lines[i])
				if curLead >= 4 {
					codeLines = append(codeLines, stripUpToLeadingSpaces(lines[i], 4))
					i++
				} else if isBlankLine(lines[i]) {
					codeLines = append(codeLines, "")
					i++
				} else {
					break
				}
			}
			for len(codeLines) > 0 && codeLines[len(codeLines)-1] == "" {
				codeLines = codeLines[:len(codeLines)-1]
			}
			blocks = append(blocks, MarkdownBlock{
				Type: MDBlockCodeFence,
				Text: resolveBladeEscSentinels(strings.Join(codeLines, "\n"), bladeEsc),
			})
			continue
		}

		// 3. ATX Heading
		if lvl, content, ok := matchATXHeading(line); ok {
			blocks = append(blocks, MarkdownBlock{
				Type:    MDBlockHeading,
				Level:   lvl,
				Inlines: parseMarkdownInlines(content, bladeEsc),
			})
			i++
			continue
		}

		// 4. Thematic break / horizontal rule
		if matchThematicBreak(line) {
			blocks = append(blocks, MarkdownBlock{Type: MDBlockThematicHR})
			i++
			continue
		}

		// 5. Blockquote
		if _, ok := matchBlockquoteLine(line); ok {
			var bqLines []string
			for i < n {
				if inner, isBQ := matchBlockquoteLine(lines[i]); isBQ {
					bqLines = append(bqLines, inner)
					i++
				} else {
					break
				}
			}
			blocks = append(blocks, MarkdownBlock{
				Type:     MDBlockBlockquote,
				Children: parseMarkdownBlocks(bqLines, bladeEsc),
			})
			continue
		}

		// 6. Pipe Table (header line + delimiter line)
		if i+1 < n && strings.Contains(line, "|") {
			if hdrCells, okH := splitPipeTableRow(line); okH {
				if aligns, okD := matchTableDelimiterRow(lines[i+1], len(hdrCells)); okD {
					headerInlines := make([][]MarkdownInline, len(hdrCells))
					for cIdx, cText := range hdrCells {
						headerInlines[cIdx] = parseMarkdownInlines(cText, bladeEsc)
					}
					i += 2
					var rows [][][]MarkdownInline
					for i < n && !isBlankLine(lines[i]) && strings.Contains(lines[i], "|") {
						if matchThematicBreak(lines[i]) {
							break
						}
						if _, _, _, _, okF := matchFenceOpen(lines[i]); okF {
							break
						}
						if _, _, okA := matchATXHeading(lines[i]); okA {
							break
						}
						rowCells, okR := splitPipeTableRow(lines[i])
						if !okR {
							break
						}
						rowInlines := make([][]MarkdownInline, len(hdrCells))
						for cIdx := 0; cIdx < len(hdrCells); cIdx++ {
							cellStr := ""
							if cIdx < len(rowCells) {
								cellStr = rowCells[cIdx]
							}
							rowInlines[cIdx] = parseMarkdownInlines(cellStr, bladeEsc)
						}
						rows = append(rows, rowInlines)
						i++
					}
					blocks = append(blocks, MarkdownBlock{
						Type:       MDBlockTable,
						Alignments: aligns,
						Header:     headerInlines,
						Rows:       rows,
					})
					continue
				}
			}
		}

		// 7. Lists (unordered, ordered, task)
		if firstMarker, ok := matchListItem(line); ok {
			listBlock, nextIdx := parseListBlock(lines, i, firstMarker, bladeEsc)
			blocks = append(blocks, listBlock)
			i = nextIdx
			continue
		}

		// 8. Raw HTML block
		if isHTMLBlockStart(line) {
			var htmlLines []string
			for i < n && !isBlankLine(lines[i]) {
				htmlLines = append(htmlLines, lines[i])
				i++
			}
			blocks = append(blocks, MarkdownBlock{
				Type: MDBlockRawHTML,
				Text: strings.Join(htmlLines, "\n"),
			})
			continue
		}

		// 9. Paragraph
		var paraLines []string
		for i < n && !isBlankLine(lines[i]) {
			if len(paraLines) > 0 {
				if _, _, _, _, okF := matchFenceOpen(lines[i]); okF {
					break
				}
				if _, _, okA := matchATXHeading(lines[i]); okA {
					break
				}
				if matchThematicBreak(lines[i]) {
					break
				}
				if _, okB := matchBlockquoteLine(lines[i]); okB {
					break
				}
				if lm, okL := matchListItem(lines[i]); okL && (!lm.ordered || lm.startNum == 1) && strings.TrimSpace(lm.rest) != "" {
					break
				}
				if i+1 < n && strings.Contains(lines[i], "|") {
					if hc, okH := splitPipeTableRow(lines[i]); okH {
						if _, okD := matchTableDelimiterRow(lines[i+1], len(hc)); okD {
							break
						}
					}
				}
			}
			lead, off := countLeadingSpaces(lines[i])
			if lead <= 3 {
				paraLines = append(paraLines, lines[i][off:])
			} else {
				paraLines = append(paraLines, strings.TrimLeft(lines[i], " \t"))
			}
			i++
		}
		blocks = append(blocks, MarkdownBlock{
			Type:    MDBlockParagraph,
			Inlines: parseMarkdownInlines(strings.Join(paraLines, "\n"), bladeEsc),
		})
	}

	return blocks
}

func parseListBlock(lines []string, start int, first listMarker, bladeEsc map[string]string) (MarkdownBlock, int) {
	block := MarkdownBlock{
		Type:    MDBlockList,
		Ordered: first.ordered,
		Start:   first.startNum,
	}
	i := start
	n := len(lines)

	for i < n {
		if isBlankLine(lines[i]) {
			// Peek ahead: if next non-blank line continues same list type or is indented continuation
			j := i + 1
			for j < n && isBlankLine(lines[j]) {
				j++
			}
			if j >= n {
				i = j
				break
			}
			if nextM, ok := matchListItem(lines[j]); ok && nextM.ordered == first.ordered && nextM.markerChar == first.markerChar {
				i = j
			} else {
				break
			}
		}

		lm, ok := matchListItem(lines[i])
		if !ok || lm.ordered != first.ordered || lm.markerChar != first.markerChar {
			break
		}

		itemLines := []string{lm.rest}
		i++
		for i < n {
			if isBlankLine(lines[i]) {
				j := i + 1
				for j < n && isBlankLine(lines[j]) {
					j++
				}
				if j < n {
					lead, _ := countLeadingSpaces(lines[j])
					if lead >= lm.contentCol {
						itemLines = append(itemLines, "")
						i = j
						continue
					}
				}
				break
			}
			lead, _ := countLeadingSpaces(lines[i])
			if lead >= lm.contentCol {
				itemLines = append(itemLines, stripUpToLeadingSpaces(lines[i], lm.contentCol))
				i++
				continue
			}
			// Nested sublist indented by >= 2 spaces
			if lead >= 2 {
				if _, okSub := matchListItem(stripUpToLeadingSpaces(lines[i], lead)); okSub {
					itemLines = append(itemLines, stripUpToLeadingSpaces(lines[i], lead))
					i++
					continue
				}
			}
			break
		}

		var checked *bool
		if len(itemLines) > 0 {
			firstText := itemLines[0]
			if strings.HasPrefix(firstText, "[ ] ") || firstText == "[ ]" {
				f := false
				checked = &f
				itemLines[0] = strings.TrimPrefix(strings.TrimPrefix(firstText, "[ ] "), "[ ]")
			} else if strings.HasPrefix(firstText, "[x] ") || strings.HasPrefix(firstText, "[X] ") || firstText == "[x]" || firstText == "[X]" {
				t := true
				checked = &t
				if len(firstText) >= 4 {
					itemLines[0] = firstText[4:]
				} else {
					itemLines[0] = ""
				}
			}
		}

		// Separate primary inline text lines from any nested sub-blocks (e.g. nested lists / code fences)
		var headLines []string
		subStart := len(itemLines)
		for idx, il := range itemLines {
			if idx == 0 {
				headLines = append(headLines, il)
				continue
			}
			if il == "" {
				subStart = idx + 1
				break
			}
			if _, okSub := matchListItem(il); okSub {
				subStart = idx
				break
			}
			if _, _, _, _, okF := matchFenceOpen(il); okF {
				subStart = idx
				break
			}
			headLines = append(headLines, il)
		}
		var subBlocks []MarkdownBlock
		if subStart < len(itemLines) {
			subBlocks = parseMarkdownBlocks(itemLines[subStart:], bladeEsc)
		}
		block.Items = append(block.Items, MarkdownListItem{
			Checked: checked,
			Inlines: parseMarkdownInlines(strings.TrimSpace(strings.Join(headLines, "\n")), bladeEsc),
			Blocks:  subBlocks,
		})
	}

	return block, i
}

// --- Inline Parser ---

const bladeEscSentinelPrefix = "\x00MD_BLADE_ESC_"

func resolveBladeEscSentinels(s string, bladeEsc map[string]string) string {
	if len(bladeEsc) == 0 || !strings.Contains(s, bladeEscSentinelPrefix) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	pos := 0
	for pos < len(s) {
		idx := strings.Index(s[pos:], bladeEscSentinelPrefix)
		if idx == -1 {
			sb.WriteString(s[pos:])
			break
		}
		tokStart := pos + idx
		end := strings.IndexByte(s[tokStart+len(bladeEscSentinelPrefix):], '\x00')
		if end == -1 {
			sb.WriteString(s[pos:])
			break
		}
		tokEnd := tokStart + len(bladeEscSentinelPrefix) + end + 1
		tok := s[tokStart:tokEnd]
		if escaped, ok := bladeEsc[tok]; ok {
			if tokStart > pos {
				sb.WriteString(s[pos:tokStart])
			}
			sb.WriteString(html.UnescapeString(escaped))
			pos = tokEnd
			continue
		}
		sb.WriteString(s[pos : tokStart+len(bladeEscSentinelPrefix)])
		pos = tokStart + len(bladeEscSentinelPrefix)
	}
	return sb.String()
}

func replacePreEscapedSentinels(s string, bladeEsc map[string]string) string {
	if len(bladeEsc) == 0 || !strings.Contains(s, bladeEscSentinelPrefix) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	pos := 0
	for pos < len(s) {
		idx := strings.Index(s[pos:], bladeEscSentinelPrefix)
		if idx == -1 {
			sb.WriteString(s[pos:])
			break
		}
		tokStart := pos + idx
		end := strings.IndexByte(s[tokStart+len(bladeEscSentinelPrefix):], '\x00')
		if end == -1 {
			sb.WriteString(s[pos:])
			break
		}
		tokEnd := tokStart + len(bladeEscSentinelPrefix) + end + 1
		tok := s[tokStart:tokEnd]
		if escaped, ok := bladeEsc[tok]; ok {
			if tokStart > pos {
				sb.WriteString(s[pos:tokStart])
			}
			sb.WriteString(escaped)
			pos = tokEnd
			continue
		}
		sb.WriteString(s[pos : tokStart+len(bladeEscSentinelPrefix)])
		pos = tokStart + len(bladeEscSentinelPrefix)
	}
	return sb.String()
}

func writeMarkdownHTMLEscapedWithSentinels(sb *strings.Builder, s string, bladeEsc map[string]string) {
	if len(bladeEsc) == 0 || !strings.Contains(s, bladeEscSentinelPrefix) {
		writeMarkdownHTMLEscaped(sb, s)
		return
	}
	pos := 0
	for pos < len(s) {
		idx := strings.Index(s[pos:], bladeEscSentinelPrefix)
		if idx == -1 {
			writeMarkdownHTMLEscaped(sb, s[pos:])
			break
		}
		tokStart := pos + idx
		end := strings.IndexByte(s[tokStart+len(bladeEscSentinelPrefix):], '\x00')
		if end == -1 {
			writeMarkdownHTMLEscaped(sb, s[pos:])
			break
		}
		tokEnd := tokStart + len(bladeEscSentinelPrefix) + end + 1
		tok := s[tokStart:tokEnd]
		if escaped, ok := bladeEsc[tok]; ok {
			if tokStart > pos {
				writeMarkdownHTMLEscaped(sb, s[pos:tokStart])
			}
			sb.WriteString(escaped)
			pos = tokEnd
			continue
		}
		writeMarkdownHTMLEscaped(sb, s[pos:tokStart+len(bladeEscSentinelPrefix)])
		pos = tokStart + len(bladeEscSentinelPrefix)
	}
}

func parseMarkdownInlines(src string, bladeEsc map[string]string) []MarkdownInline {
	var out []MarkdownInline
	var textBuf strings.Builder
	flushText := func() {
		if textBuf.Len() > 0 {
			out = append(out, MarkdownInline{Type: MDInlineText, Text: textBuf.String()})
			textBuf.Reset()
		}
	}

	i := 0
	n := len(src)
	for i < n {
		// 0. Pre-escaped Blade interpolation sentinel
		if bladeEsc != nil && strings.HasPrefix(src[i:], bladeEscSentinelPrefix) {
			end := strings.IndexByte(src[i+len(bladeEscSentinelPrefix):], '\x00')
			if end != -1 {
				token := src[i : i+len(bladeEscSentinelPrefix)+end+1]
				if val, exists := bladeEsc[token]; exists {
					flushText()
					out = append(out, MarkdownInline{Type: MDInlinePreEscapedVal, Text: val})
					i += len(token)
					continue
				}
			}
		}

		ch := src[i]

		// 1. Line break (hard break via 2+ spaces before \n or \ before \n, else softbreak)
		if ch == '\\' && i+1 < n && src[i+1] == '\n' {
			flushText()
			out = append(out, MarkdownInline{Type: MDInlineLineBreak})
			i += 2
			continue
		}
		if ch == '\n' {
			curText := textBuf.String()
			if strings.HasSuffix(curText, "  ") {
				trimmed := strings.TrimRight(curText, " ")
				textBuf.Reset()
				textBuf.WriteString(trimmed)
				flushText()
				out = append(out, MarkdownInline{Type: MDInlineLineBreak})
			} else {
				flushText()
				out = append(out, MarkdownInline{Type: MDInlineSoftBreak})
			}
			i++
			continue
		}

		// 2. Backslash escape of ASCII punctuation
		if ch == '\\' && i+1 < n && isASCIIPunctuation(src[i+1]) {
			textBuf.WriteByte(src[i+1])
			i += 2
			continue
		}

		// 3. Inline code span (`...` or ``...``)
		if ch == '`' {
			ticks := 0
			for i+ticks < n && src[i+ticks] == '`' {
				ticks++
			}
			closePos := findMatchingBackticks(src, i+ticks, ticks)
			if closePos != -1 {
				flushText()
				codeContent := strings.ReplaceAll(src[i+ticks:closePos], "\n", " ")
				if len(codeContent) >= 2 && codeContent[0] == ' ' && codeContent[len(codeContent)-1] == ' ' && strings.TrimSpace(codeContent) != "" {
					codeContent = codeContent[1 : len(codeContent)-1]
				}
				// Restore any pre-escaped Blade sentinel if ever present
				codeContent = resolveBladeEscSentinels(codeContent, bladeEsc)
				out = append(out, MarkdownInline{Type: MDInlineCode, Text: codeContent})
				i = closePos + ticks
				continue
			}
			textBuf.WriteString(src[i : i+ticks])
			i += ticks
			continue
		}

		// 4. Image ![alt](src "title")
		if ch == '!' && i+1 < n && src[i+1] == '[' {
			if altContent, dest, title, nextPos, ok := parseLinkOrImage(src, i+1); ok {
				flushText()
				altInlines := parseMarkdownInlines(altContent, bladeEsc)
				var altPlain strings.Builder
				renderInlinesText(&altPlain, altInlines)
				out = append(out, MarkdownInline{
					Type:  MDInlineImage,
					Text:  altPlain.String(),
					URL:   resolveBladeEscSentinels(dest, bladeEsc),
					Title: resolveBladeEscSentinels(title, bladeEsc),
				})
				i = nextPos
				continue
			}
		}

		// 5. Link [text](url "title")
		if ch == '[' {
			if labelContent, dest, title, nextPos, ok := parseLinkOrImage(src, i); ok {
				flushText()
				out = append(out, MarkdownInline{
					Type:     MDInlineLink,
					URL:      resolveBladeEscSentinels(dest, bladeEsc),
					Title:    resolveBladeEscSentinels(title, bladeEsc),
					Children: parseMarkdownInlines(labelContent, bladeEsc),
				})
				i = nextPos
				continue
			}
		}

		// 6. Autolink <https://...> / <mailto:...> or Inline HTML <tag...>
		if ch == '<' {
			if autoURL, label, nextPos, ok := parseAutolink(src, i); ok {
				flushText()
				resolvedAutoURL := resolveBladeEscSentinels(autoURL, bladeEsc)
				resolvedLabel := resolveBladeEscSentinels(label, bladeEsc)
				out = append(out, MarkdownInline{
					Type:     MDInlineLink,
					URL:      resolvedAutoURL,
					Children: []MarkdownInline{{Type: MDInlineText, Text: resolvedLabel}},
				})
				i = nextPos
				continue
			}
			if rawTag, nextPos, ok := parseInlineHTMLTag(src, i); ok {
				flushText()
				out = append(out, MarkdownInline{
					Type: MDInlineRawHTML,
					Text: rawTag,
				})
				i = nextPos
				continue
			}
		}

		// 7. Strikethrough ~~...~~
		if ch == '~' && i+1 < n && src[i+1] == '~' {
			if closeIdx := findInlineDelimiter(src, i+2, "~~"); closeIdx != -1 && closeIdx > i+2 {
				flushText()
				out = append(out, MarkdownInline{
					Type:     MDInlineDel,
					Children: parseMarkdownInlines(src[i+2:closeIdx], bladeEsc),
				})
				i = closeIdx + 2
				continue
			}
		}

		// 8. Strong + Emphasis (* or _)
		if ch == '*' || ch == '_' {
			if ch == '_' && i > 0 && isWordByte(src[i-1]) {
				textBuf.WriteByte(ch)
				i++
				continue
			}
			run := 0
			for i+run < n && src[i+run] == ch {
				run++
			}
			if run >= 3 {
				delim := strings.Repeat(string(ch), 3)
				if closeIdx := findEmphasisClose(src, i+3, delim, ch == '_'); closeIdx != -1 {
					flushText()
					out = append(out, MarkdownInline{
						Type: MDInlineStrong,
						Children: []MarkdownInline{{
							Type:     MDInlineEm,
							Children: parseMarkdownInlines(src[i+3:closeIdx], bladeEsc),
						}},
					})
					i = closeIdx + 3
					continue
				}
			}
			if run >= 2 {
				delim := strings.Repeat(string(ch), 2)
				if closeIdx := findEmphasisClose(src, i+2, delim, ch == '_'); closeIdx != -1 {
					flushText()
					out = append(out, MarkdownInline{
						Type:     MDInlineStrong,
						Children: parseMarkdownInlines(src[i+2:closeIdx], bladeEsc),
					})
					i = closeIdx + 2
					continue
				}
			}
			if run >= 1 && i+1 < n && src[i+1] != ' ' && src[i+1] != '\t' && src[i+1] != '\n' {
				delim := string(ch)
				if closeIdx := findSingleEmphasisClose(src, i+1, ch, ch == '_'); closeIdx != -1 {
					flushText()
					out = append(out, MarkdownInline{
						Type:     MDInlineEm,
						Children: parseMarkdownInlines(src[i+1:closeIdx], bladeEsc),
					})
					i = closeIdx + 1
					continue
				}
				_ = delim
			}
		}

		textBuf.WriteByte(ch)
		i++
	}
	flushText()
	return out
}

func isASCIIPunctuation(b byte) bool {
	return strings.IndexByte(`!"#$%&'()*+,-./:;<=>?@[\]^_`+"`"+`{|}~`, b) != -1
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func findMatchingBackticks(s string, start int, count int) int {
	i := start
	n := len(s)
	for i < n {
		if s[i] == '`' {
			run := 0
			for i+run < n && s[i+run] == '`' {
				run++
			}
			if run == count {
				return i
			}
			i += run
			continue
		}
		i++
	}
	return -1
}

func findInlineDelimiter(s string, start int, delim string) int {
	i := start
	for i <= len(s)-len(delim) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if closePos := findMatchingBackticks(s, i+ticks, ticks); closePos != -1 {
				i = closePos + ticks
				continue
			}
			i += ticks
			continue
		}
		if strings.HasPrefix(s[i:], delim) {
			return i
		}
		i++
	}
	return -1
}

func findEmphasisClose(s string, start int, delim string, checkWordBoundary bool) int {
	if start >= len(s) || s[start] == ' ' || s[start] == '\t' || s[start] == '\n' {
		return -1
	}
	i := start
	for i <= len(s)-len(delim) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if closePos := findMatchingBackticks(s, i+ticks, ticks); closePos != -1 {
				i = closePos + ticks
				continue
			}
			i += ticks
			continue
		}
		if strings.HasPrefix(s[i:], delim) && i > start && s[i-1] != ' ' && s[i-1] != '\t' && s[i-1] != '\n' {
			after := i + len(delim)
			if checkWordBoundary && after < len(s) && isWordByte(s[after]) {
				i++
				continue
			}
			return i
		}
		i++
	}
	return -1
}

func findSingleEmphasisClose(s string, start int, ch byte, checkWordBoundary bool) int {
	i := start
	for i < len(s) {
		if s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if closePos := findMatchingBackticks(s, i+ticks, ticks); closePos != -1 {
				i = closePos + ticks
				continue
			}
			i += ticks
			continue
		}
		if s[i] == ch {
			// Skip double delimiter inside single emphasis scan
			if i+1 < len(s) && s[i+1] == ch {
				if closeDouble := findEmphasisClose(s, i+2, string([]byte{ch, ch}), checkWordBoundary); closeDouble != -1 {
					i = closeDouble + 2
					continue
				}
			}
			if i > start && s[i-1] != ' ' && s[i-1] != '\t' && s[i-1] != '\n' {
				after := i + 1
				if checkWordBoundary && after < len(s) && isWordByte(s[after]) {
					i++
					continue
				}
				return i
			}
		}
		i++
	}
	return -1
}

func parseLinkOrImage(s string, openBracket int) (label, dest, title string, nextPos int, ok bool) {
	depth := 0
	closeBracket := -1
	for i := openBracket; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if cp := findMatchingBackticks(s, i+ticks, ticks); cp != -1 {
				i = cp + ticks - 1
				continue
			}
		}
		if s[i] == '[' {
			depth++
		} else if s[i] == ']' {
			depth--
			if depth == 0 {
				closeBracket = i
				break
			}
		}
	}
	if closeBracket == -1 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return "", "", "", 0, false
	}
	label = s[openBracket+1 : closeBracket]
	p := closeBracket + 2
	for p < len(s) && (s[p] == ' ' || s[p] == '\t' || s[p] == '\n') {
		p++
	}
	if p >= len(s) {
		return "", "", "", 0, false
	}
	if s[p] == ')' {
		return label, "", "", p + 1, true
	}

	// Destination: either <...> or non-whitespace with balanced parens
	if s[p] == '<' {
		p++
		dStart := p
		for p < len(s) && s[p] != '>' && s[p] != '\n' {
			if s[p] == '\\' && p+1 < len(s) {
				p += 2
				continue
			}
			p++
		}
		if p >= len(s) || s[p] != '>' {
			return "", "", "", 0, false
		}
		dest = unescapeMarkdownBackslashes(s[dStart:p])
		p++
	} else {
		dStart := p
		parenDepth := 0
		for p < len(s) {
			c := s[p]
			if c == '\\' && p+1 < len(s) {
				p += 2
				continue
			}
			if c == ' ' || c == '\t' || c == '\n' {
				break
			}
			if c == '(' {
				parenDepth++
			} else if c == ')' {
				if parenDepth == 0 {
					break
				}
				parenDepth--
			}
			p++
		}
		dest = unescapeMarkdownBackslashes(s[dStart:p])
	}

	wsStart := p
	for p < len(s) && (s[p] == ' ' || s[p] == '\t' || s[p] == '\n') {
		p++
	}
	if p < len(s) && p > wsStart && (s[p] == '"' || s[p] == '\'' || s[p] == '(') {
		closeChar := s[p]
		if closeChar == '(' {
			closeChar = ')'
		}
		p++
		tStart := p
		for p < len(s) && s[p] != closeChar {
			if s[p] == '\\' && p+1 < len(s) {
				p += 2
				continue
			}
			p++
		}
		if p >= len(s) || s[p] != closeChar {
			return "", "", "", 0, false
		}
		title = unescapeMarkdownBackslashes(s[tStart:p])
		p++
		for p < len(s) && (s[p] == ' ' || s[p] == '\t' || s[p] == '\n') {
			p++
		}
	}
	if p >= len(s) || s[p] != ')' {
		return "", "", "", 0, false
	}
	return label, dest, title, p + 1, true
}

func unescapeMarkdownBackslashes(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && isASCIIPunctuation(s[i+1]) {
			sb.WriteByte(s[i+1])
			i++
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func parseAutolink(s string, start int) (dest, label string, nextPos int, ok bool) {
	if start >= len(s) || s[start] != '<' {
		return "", "", 0, false
	}
	end := strings.IndexByte(s[start+1:], '>')
	if end == -1 {
		return "", "", 0, false
	}
	inner := s[start+1 : start+1+end]
	if inner == "" || strings.ContainsAny(inner, " \t\n<>") {
		return "", "", 0, false
	}
	lower := strings.ToLower(inner)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		return inner, inner, start + 1 + end + 1, true
	}
	return "", "", 0, false
}

func parseInlineHTMLTag(s string, start int) (rawTag string, nextPos int, ok bool) {
	if start+2 >= len(s) || s[start] != '<' {
		return "", 0, false
	}
	if strings.HasPrefix(s[start:], "<!--") {
		end := strings.Index(s[start+4:], "-->")
		if end == -1 {
			return "", 0, false
		}
		return s[start : start+4+end+3], start + 4 + end + 3, true
	}
	c1 := s[start+1]
	if c1 != '/' && !((c1 >= 'a' && c1 <= 'z') || (c1 >= 'A' && c1 <= 'Z')) {
		return "", 0, false
	}
	if c1 == '/' && (start+2 >= len(s) || !((s[start+2] >= 'a' && s[start+2] <= 'z') || (s[start+2] >= 'A' && s[start+2] <= 'Z'))) {
		return "", 0, false
	}
	end := findTagClosingBracket(s, start)
	if end == -1 {
		return "", 0, false
	}
	return s[start : end+1], end + 1, true
}

// --- URL & Trusted HTML Security Policy ---

func isCleanPrintableASCIIURL(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || c == '&' || c == '%' {
			return false
		}
	}
	return true
}

func hasPrefixFoldASCII(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

// SanitizeMarkdownURL enforces RawGo's strict Markdown URL allowlist, decoding HTML character entities,
// percent-encoded schemes, and stripping control/whitespace obfuscation (e.g. "java&#x09;script:alert(1)").
// Allowed schemes: http://, https://, mailto: (links only), tel: (links only), /relative (not //), #anchor.
func SanitizeMarkdownURL(rawURL string, isImage bool) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}

	if isCleanPrintableASCIIURL(trimmed) {
		if trimmed[0] == '#' {
			return trimmed, true
		}
		if trimmed[0] == '/' {
			if len(trimmed) >= 2 && (trimmed[1] == '/' || trimmed[1] == '\\') {
				return "", false
			}
			return trimmed, true
		}
		if hasPrefixFoldASCII(trimmed, "https://") || hasPrefixFoldASCII(trimmed, "http://") {
			return trimmed, true
		}
		if !isImage && (hasPrefixFoldASCII(trimmed, "mailto:") || hasPrefixFoldASCII(trimmed, "tel:")) {
			return trimmed, true
		}
		return "", false
	}

	// Iteratively decode HTML entities to defeat single/multi-encoded entity obfuscation
	decoded := trimmed
	for pass := 0; pass < 3; pass++ {
		next := html.UnescapeString(decoded)
		if next == decoded {
			break
		}
		decoded = next
	}

	// Strip all ASCII control chars, zero-width/bidi/whitespace chars to inspect normalized scheme
	var cleaned strings.Builder
	for _, r := range decoded {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u200b' || r == '\ufeff' {
			continue
		}
		cleaned.WriteRune(r)
	}
	compact := cleaned.String()
	if compact == "" {
		return "", false
	}

	// Also percent-decode any scheme prefix before ':' to block %6a%61%76%61script:
	compactUnescaped := compact
	if colonIdx := strings.IndexByte(compact, ':'); colonIdx != -1 {
		if uPrefix, err := url.PathUnescape(compact[:colonIdx]); err == nil {
			var normScheme strings.Builder
			for _, r := range uPrefix {
				if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) {
					continue
				}
				normScheme.WriteRune(r)
			}
			compactUnescaped = normScheme.String() + compact[colonIdx:]
		}
	}

	lower := strings.ToLower(compactUnescaped)

	// Explicitly block dangerous schemes
	for _, forbidden := range []string{"javascript:", "vbscript:", "data:", "file:", "blob:"} {
		if strings.HasPrefix(lower, forbidden) {
			return "", false
		}
	}

	// Allow #anchor
	if strings.HasPrefix(compact, "#") {
		return compact, true
	}

	// Allow /relative (strictly single leading '/', blocking protocol-relative '//evil.com' and '/\evil.com')
	if strings.HasPrefix(compact, "/") {
		if strings.HasPrefix(compact, "//") || strings.HasPrefix(compact, `/\`) {
			return "", false
		}
		return compact, true
	}

	// Allow explicit safe schemes
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		// Reject raw control bytes in final emitted URL
		return stripControlCharsKeepURL(decoded), true
	}
	if !isImage && (strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:")) {
		return stripControlCharsKeepURL(decoded), true
	}

	return "", false
}

func stripControlCharsKeepURL(s string) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r == 0x7f {
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

var forbiddenTrustedElementsWithContent = map[string]bool{
	"script":   true,
	"iframe":   true,
	"object":   true,
	"style":    true,
	"textarea": true,
	"title":    true,
	"xmp":      true,
}

var forbiddenTrustedElementsTagOnly = map[string]bool{
	"embed":  true,
	"applet": true,
	"base":   true,
	"meta":   true,
	"link":   true,
	"form":   true,
	"svg":    true,
	"math":   true,
}

var urlBearingHTMLAttrs = map[string]bool{
	"href":       true,
	"src":        true,
	"xlink:href": true,
	"action":     true,
	"formaction": true,
	"poster":     true,
	"cite":       true,
}

// sanitizeTrustedHTMLFragment strips <script>, <iframe>, <object>, <embed>, on* event attributes,
// srcdoc, dangerous CSS expressions, and javascript:/vbscript:/data: URLs from trusted structural HTML.
func sanitizeTrustedHTMLFragment(input string) string {
	var out strings.Builder
	i := 0
	n := len(input)
	skipUntilCloseTag := ""

	for i < n {
		if skipUntilCloseTag != "" {
			if input[i] == '<' {
				end := findTagClosingBracket(input, i)
				if end != -1 {
					inner := strings.TrimSpace(input[i+1 : end])
					if strings.HasPrefix(inner, "/") {
						closeName := strings.ToLower(strings.TrimSpace(inner[1:]))
						if closeName == skipUntilCloseTag {
							skipUntilCloseTag = ""
						}
					}
					i = end + 1
					continue
				}
			}
			i++
			continue
		}

		if strings.HasPrefix(input[i:], "<!--") {
			end := strings.Index(input[i+4:], "-->")
			if end == -1 {
				break
			}
			i += 4 + end + 3
			continue
		}

		if input[i] != '<' {
			out.WriteByte(input[i])
			i++
			continue
		}

		end := findTagClosingBracket(input, i)
		if end == -1 {
			out.WriteString("&lt;")
			i++
			continue
		}
		rawTag := input[i : end+1]
		sanitizedTag, strippedContainer := sanitizeSingleTrustedTag(rawTag)
		if strippedContainer != "" {
			skipUntilCloseTag = strippedContainer
		} else {
			out.WriteString(sanitizedTag)
		}
		i = end + 1
	}

	return out.String()
}

func sanitizeSingleTrustedTag(rawTag string) (sanitized string, skipContainer string) {
	if len(rawTag) < 3 || rawTag[0] != '<' || rawTag[len(rawTag)-1] != '>' {
		return html.EscapeString(rawTag), ""
	}
	inner := strings.TrimSpace(rawTag[1 : len(rawTag)-1])
	if inner == "" {
		return "", ""
	}
	if strings.HasPrefix(inner, "!") || strings.HasPrefix(inner, "?") {
		return "", ""
	}
	isClose := false
	if strings.HasPrefix(inner, "/") {
		isClose = true
		inner = strings.TrimSpace(inner[1:])
	}
	isSelfClose := false
	if strings.HasSuffix(inner, "/") {
		isSelfClose = true
		inner = strings.TrimSpace(inner[:len(inner)-1])
	}

	idx := 0
	for idx < len(inner) && !isTagDelimiterByte(inner[idx]) {
		idx++
	}
	tagName := strings.ToLower(inner[:idx])
	if tagName == "" || !isSafeHTMLTagIdent(tagName) {
		return html.EscapeString(rawTag), ""
	}
	if forbiddenTrustedElementsWithContent[tagName] {
		if !isClose && !isSelfClose {
			return "", tagName
		}
		return "", ""
	}
	if forbiddenTrustedElementsTagOnly[tagName] {
		return "", ""
	}
	if isClose {
		return "</" + tagName + ">", ""
	}

	attrPart := strings.TrimSpace(inner[idx:])
	var cleanAttrs []string
	pos := 0
	for pos < len(attrPart) {
		for pos < len(attrPart) && isTagDelimiterByte(attrPart[pos]) {
			pos++
		}
		if pos >= len(attrPart) {
			break
		}
		nameStart := pos
		for pos < len(attrPart) && !isTagDelimiterByte(attrPart[pos]) && attrPart[pos] != '=' {
			pos++
		}
		aName := strings.ToLower(strings.TrimSpace(attrPart[nameStart:pos]))
		if aName == "" {
			pos++
			continue
		}
		for pos < len(attrPart) && isSpaceByte(attrPart[pos]) {
			pos++
		}
		hasVal := false
		aVal := ""
		if pos < len(attrPart) && attrPart[pos] == '=' {
			hasVal = true
			pos++
			for pos < len(attrPart) && isSpaceByte(attrPart[pos]) {
				pos++
			}
			if pos < len(attrPart) && (attrPart[pos] == '"' || attrPart[pos] == '\'') {
				q := attrPart[pos]
				pos++
				vStart := pos
				for pos < len(attrPart) && attrPart[pos] != q {
					pos++
				}
				aVal = attrPart[vStart:pos]
				if pos < len(attrPart) {
					pos++
				}
			} else {
				vStart := pos
				for pos < len(attrPart) && !isSpaceByte(attrPart[pos]) {
					pos++
				}
				aVal = attrPart[vStart:pos]
			}
		}

		// Block all event handlers (onclick, onerror, onload, ...), srcdoc, and invalid names
		if strings.HasPrefix(aName, "on") || aName == "srcdoc" || !isValidSafeAttrName(aName) {
			continue
		}
		if urlBearingHTMLAttrs[aName] {
			safeURL, ok := SanitizeMarkdownURL(aVal, tagName == "img")
			if !ok {
				continue
			}
			cleanAttrs = append(cleanAttrs, fmt.Sprintf(`%s="%s"`, aName, html.EscapeString(safeURL)))
			continue
		}
		if aName == "style" {
			lowerStyle := strings.ToLower(html.UnescapeString(aVal))
			if strings.Contains(lowerStyle, "expression(") ||
				strings.Contains(lowerStyle, "javascript:") ||
				strings.Contains(lowerStyle, "vbscript:") ||
				strings.Contains(lowerStyle, "@import") ||
				strings.Contains(lowerStyle, "-moz-binding") {
				continue
			}
		}
		if !hasVal {
			cleanAttrs = append(cleanAttrs, aName)
		} else {
			cleanAttrs = append(cleanAttrs, fmt.Sprintf(`%s="%s"`, aName, html.EscapeString(html.UnescapeString(aVal))))
		}
	}

	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(tagName)
	for _, ca := range cleanAttrs {
		b.WriteByte(' ')
		b.WriteString(ca)
	}
	if isSelfClose {
		b.WriteString(" />")
	} else {
		b.WriteByte('>')
	}
	return b.String(), ""
}

func isTagDelimiterByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '/'
}

func isSafeHTMLTagIdent(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (i > 0 && c == '-')) {
			return false
		}
	}
	return true
}

// --- HTML & Plain-Text Renderers ---

func writeMarkdownHTMLEscaped(sb *strings.Builder, s string) {
	last := 0
	for i := 0; i < len(s); i++ {
		var repl string
		switch s[i] {
		case '&':
			repl = "&amp;"
		case '\'':
			repl = "&#39;"
		case '<':
			repl = "&lt;"
		case '>':
			repl = "&gt;"
		case '"':
			repl = "&#34;"
		default:
			continue
		}
		if last < i {
			sb.WriteString(s[last:i])
		}
		sb.WriteString(repl)
		last = i + 1
	}
	if last == 0 {
		sb.WriteString(s)
	} else if last < len(s) {
		sb.WriteString(s[last:])
	}
}

func slugifyHeadingID(text string, prefix string, seenPtr *map[string]int) string {
	var sb strings.Builder
	sb.Grow(len(prefix) + len(text))
	sb.WriteString(prefix)
	baseStart := sb.Len()
	prevHyphen := false
	trimmed := strings.TrimSpace(text)
	for _, r := range trimmed {
		if r < 0x80 {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				sb.WriteByte(byte(r))
				prevHyphen = false
			} else if !prevHyphen && sb.Len() > baseStart {
				sb.WriteByte('-')
				prevHyphen = true
			}
			continue
		}
		lr := unicode.ToLower(r)
		if unicode.IsLetter(lr) || unicode.IsDigit(lr) {
			sb.WriteRune(lr)
			prevHyphen = false
		} else if !prevHyphen && sb.Len() > baseStart {
			sb.WriteByte('-')
			prevHyphen = true
		}
	}
	raw := sb.String()
	end := len(raw)
	for end > baseStart && raw[end-1] == '-' {
		end--
	}
	slug := raw[:end]
	if len(slug) == baseStart {
		slug = prefix + "section"
	}
	if *seenPtr == nil {
		*seenPtr = make(map[string]int, 4)
	}
	seen := *seenPtr
	seen[slug]++
	if seen[slug] > 1 {
		var numBuf [16]byte
		return slug + "-" + string(strconv.AppendInt(numBuf[:0], int64(seen[slug]), 10))
	}
	return slug
}

func renderBlocksHTML(sb *strings.Builder, blocks []MarkdownBlock, opts MarkdownOptions, slugCounts *map[string]int) {
	for idx, b := range blocks {
		if idx > 0 {
			sb.WriteByte('\n')
		}
		switch b.Type {
		case MDBlockHeading:
			var plainBuf strings.Builder
			renderInlinesText(&plainBuf, b.Inlines)
			id := slugifyHeadingID(plainBuf.String(), opts.HeadingIDPrefix, slugCounts)
			lvlByte := byte('0' + b.Level)
			sb.WriteString("<h")
			sb.WriteByte(lvlByte)
			sb.WriteString(` id="`)
			writeMarkdownHTMLEscaped(sb, id)
			sb.WriteString(`">`)
			renderInlinesHTML(sb, b.Inlines, opts)
			sb.WriteString("</h")
			sb.WriteByte(lvlByte)
			sb.WriteByte('>')

		case MDBlockParagraph:
			sb.WriteString("<p>")
			renderInlinesHTML(sb, b.Inlines, opts)
			sb.WriteString("</p>")

		case MDBlockCodeFence:
			if b.Lang != "" {
				sb.WriteString(`<pre><code class="language-`)
				writeMarkdownHTMLEscaped(sb, b.Lang)
				sb.WriteString(`">`)
			} else {
				sb.WriteString("<pre><code>")
			}
			writeMarkdownHTMLEscaped(sb, b.Text)
			sb.WriteString("</code></pre>")

		case MDBlockThematicHR:
			sb.WriteString("<hr>")

		case MDBlockBlockquote:
			sb.WriteString("<blockquote>\n")
			renderBlocksHTML(sb, b.Children, opts, slugCounts)
			sb.WriteString("\n</blockquote>")

		case MDBlockList:
			if b.Ordered {
				sb.WriteString("<ol")
				if b.Start != 1 && b.Start > 0 {
					var numBuf [16]byte
					sb.WriteString(` start="`)
					sb.Write(strconv.AppendInt(numBuf[:0], int64(b.Start), 10))
					sb.WriteByte('"')
				}
				sb.WriteString(">\n")
			} else {
				sb.WriteString("<ul>\n")
			}
			for itemIdx, item := range b.Items {
				if itemIdx > 0 {
					sb.WriteByte('\n')
				}
				if item.Checked != nil {
					sb.WriteString(`<li class="task-list-item">`)
					if *item.Checked {
						sb.WriteString(`<input type="checkbox" checked disabled>`)
					} else {
						sb.WriteString(`<input type="checkbox" disabled>`)
					}
					if len(item.Inlines) > 0 {
						sb.WriteByte(' ')
					}
				} else {
					sb.WriteString("<li>")
				}
				renderInlinesHTML(sb, item.Inlines, opts)
				if len(item.Blocks) > 0 {
					sb.WriteByte('\n')
					renderBlocksHTML(sb, item.Blocks, opts, slugCounts)
				}
				sb.WriteString("</li>")
			}
			if b.Ordered {
				sb.WriteString("\n</ol>")
			} else {
				sb.WriteString("\n</ul>")
			}

		case MDBlockTable:
			sb.WriteString("<table>\n<thead>\n<tr>\n")
			for cIdx, cell := range b.Header {
				sb.WriteString("<th")
				if cIdx < len(b.Alignments) && b.Alignments[cIdx] != "" {
					sb.WriteString(` align="`)
					sb.WriteString(b.Alignments[cIdx])
					sb.WriteByte('"')
				}
				sb.WriteByte('>')
				renderInlinesHTML(sb, cell, opts)
				sb.WriteString("</th>\n")
			}
			sb.WriteString("</tr>\n</thead>")
			if len(b.Rows) > 0 {
				sb.WriteString("\n<tbody>\n")
				for _, row := range b.Rows {
					sb.WriteString("<tr>\n")
					for cIdx, cell := range row {
						sb.WriteString("<td")
						if cIdx < len(b.Alignments) && b.Alignments[cIdx] != "" {
							sb.WriteString(` align="`)
							sb.WriteString(b.Alignments[cIdx])
							sb.WriteByte('"')
						}
						sb.WriteByte('>')
						renderInlinesHTML(sb, cell, opts)
						sb.WriteString("</td>\n")
					}
					sb.WriteString("</tr>\n")
				}
				sb.WriteString("</tbody>")
			}
			sb.WriteString("\n</table>")

		case MDBlockRawHTML:
			if opts.Trusted {
				sb.WriteString(sanitizeTrustedHTMLFragment(replacePreEscapedSentinels(b.Text, opts.bladeEscaped)))
			} else {
				sb.WriteString("<p>")
				writeMarkdownHTMLEscapedWithSentinels(sb, b.Text, opts.bladeEscaped)
				sb.WriteString("</p>")
			}
		}
	}
}

func renderInlinesHTML(sb *strings.Builder, inlines []MarkdownInline, opts MarkdownOptions) {
	for _, inl := range inlines {
		switch inl.Type {
		case MDInlineText:
			writeMarkdownHTMLEscaped(sb, inl.Text)
		case MDInlinePreEscapedVal:
			sb.WriteString(inl.Text)
		case MDInlineCode:
			sb.WriteString("<code>")
			writeMarkdownHTMLEscaped(sb, inl.Text)
			sb.WriteString("</code>")
		case MDInlineLineBreak:
			sb.WriteString("<br>")
		case MDInlineSoftBreak:
			sb.WriteByte('\n')
		case MDInlineStrong:
			sb.WriteString("<strong>")
			renderInlinesHTML(sb, inl.Children, opts)
			sb.WriteString("</strong>")
		case MDInlineEm:
			sb.WriteString("<em>")
			renderInlinesHTML(sb, inl.Children, opts)
			sb.WriteString("</em>")
		case MDInlineDel:
			sb.WriteString("<del>")
			renderInlinesHTML(sb, inl.Children, opts)
			sb.WriteString("</del>")
		case MDInlineLink:
			safeURL, ok := SanitizeMarkdownURL(inl.URL, false)
			if !ok {
				renderInlinesHTML(sb, inl.Children, opts)
				continue
			}
			sb.WriteString(`<a href="`)
			writeMarkdownHTMLEscaped(sb, safeURL)
			sb.WriteByte('"')
			if inl.Title != "" {
				sb.WriteString(` title="`)
				writeMarkdownHTMLEscaped(sb, inl.Title)
				sb.WriteByte('"')
			}
			sb.WriteByte('>')
			renderInlinesHTML(sb, inl.Children, opts)
			sb.WriteString("</a>")
		case MDInlineImage:
			safeURL, ok := SanitizeMarkdownURL(inl.URL, true)
			if !ok {
				if inl.Text != "" {
					writeMarkdownHTMLEscaped(sb, inl.Text)
				}
				continue
			}
			sb.WriteString(`<img src="`)
			writeMarkdownHTMLEscaped(sb, safeURL)
			sb.WriteString(`" alt="`)
			writeMarkdownHTMLEscaped(sb, inl.Text)
			sb.WriteByte('"')
			if inl.Title != "" {
				sb.WriteString(` title="`)
				writeMarkdownHTMLEscaped(sb, inl.Title)
				sb.WriteByte('"')
			}
			sb.WriteByte('>')
		case MDInlineRawHTML:
			if opts.Trusted {
				sb.WriteString(sanitizeTrustedHTMLFragment(replacePreEscapedSentinels(inl.Text, opts.bladeEscaped)))
			} else {
				writeMarkdownHTMLEscapedWithSentinels(sb, inl.Text, opts.bladeEscaped)
			}
		}
	}
}

func renderBlocksText(sb *strings.Builder, blocks []MarkdownBlock) {
	renderBlocksTextWithEsc(sb, blocks, nil)
}

func renderBlocksTextWithEsc(sb *strings.Builder, blocks []MarkdownBlock, bladeEsc map[string]string) {
	for idx, b := range blocks {
		if idx > 0 && sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		switch b.Type {
		case MDBlockHeading, MDBlockParagraph:
			renderInlinesText(sb, b.Inlines)
		case MDBlockCodeFence:
			sb.WriteString(b.Text)
		case MDBlockBlockquote:
			renderBlocksTextWithEsc(sb, b.Children, bladeEsc)
		case MDBlockList:
			for itemIdx, item := range b.Items {
				if itemIdx > 0 {
					sb.WriteByte('\n')
				}
				if b.Ordered {
					sb.WriteString(fmt.Sprintf("%d. ", b.Start+itemIdx))
				} else if item.Checked != nil {
					if *item.Checked {
						sb.WriteString("[x] ")
					} else {
						sb.WriteString("[ ] ")
					}
				} else {
					sb.WriteString("- ")
				}
				renderInlinesText(sb, item.Inlines)
				if len(item.Blocks) > 0 {
					sb.WriteByte('\n')
					renderBlocksTextWithEsc(sb, item.Blocks, bladeEsc)
				}
			}
		case MDBlockTable:
			for cIdx, cell := range b.Header {
				if cIdx > 0 {
					sb.WriteString(" | ")
				}
				renderInlinesText(sb, cell)
			}
			for _, row := range b.Rows {
				sb.WriteByte('\n')
				for cIdx, cell := range row {
					if cIdx > 0 {
						sb.WriteString(" | ")
					}
					renderInlinesText(sb, cell)
				}
			}
		case MDBlockRawHTML:
			// Strip HTML tags in plain-text output while preserving pre-escaped Blade values as literal text.
			if len(bladeEsc) > 0 && strings.Contains(b.Text, bladeEscSentinelPrefix) {
				sb.WriteString(html.UnescapeString(stripHTMLTagsPlain(replacePreEscapedSentinels(b.Text, bladeEsc))))
			} else {
				sb.WriteString(stripHTMLTagsPlain(b.Text))
			}
		}
	}
}

func renderInlinesText(sb *strings.Builder, inlines []MarkdownInline) {
	for _, inl := range inlines {
		switch inl.Type {
		case MDInlineText, MDInlineCode:
			sb.WriteString(inl.Text)
		case MDInlinePreEscapedVal:
			sb.WriteString(html.UnescapeString(inl.Text))
		case MDInlineImage:
			sb.WriteString(inl.Text)
		case MDInlineLineBreak, MDInlineSoftBreak:
			sb.WriteByte('\n')
		case MDInlineStrong, MDInlineEm, MDInlineDel, MDInlineLink:
			renderInlinesText(sb, inl.Children)
		}
	}
}

func stripHTMLTagsPlain(s string) string {
	var sb strings.Builder
	inTag := false
	for i := 0; i < len(s); i++ {
		if s[i] == '<' {
			inTag = true
			continue
		}
		if s[i] == '>' {
			inTag = false
			continue
		}
		if !inTag {
			sb.WriteByte(s[i])
		}
	}
	return strings.TrimSpace(sb.String())
}

// --- Markdown Code Fence & Inline Code Span Protection for Blade ---

const mdCodeGuardPrefix = "\x00MD_CODE_GUARD_"

// protectMarkdownCodeForBlade masks fenced code blocks (``` / ~~~) and inline backtick code spans
// inside a Markdown+Blade source string so literal {{ $expr }} and @if(...) examples inside code blocks
// are never lexed, validated, or evaluated as Blade syntax.
func protectMarkdownCodeForBlade(src string) (masked string, guards map[string]string) {
	guards = make(map[string]string)
	if !strings.ContainsRune(src, '`') && !strings.Contains(src, "~~~") {
		return src, guards
	}

	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var outLines []string
	guardSeq := 0
	newGuard := func(original string) string {
		tok := fmt.Sprintf("%s%d\x00", mdCodeGuardPrefix, guardSeq)
		guardSeq++
		guards[tok] = original
		return tok
	}

	i := 0
	for i < len(lines) {
		// Check fenced code block
		trimmedLeft := strings.TrimLeft(lines[i], " \t")
		if len(trimmedLeft) >= 3 && (strings.HasPrefix(trimmedLeft, "```") || strings.HasPrefix(trimmedLeft, "~~~")) {
			fChar := trimmedLeft[0]
			fLen := 0
			for fLen < len(trimmedLeft) && trimmedLeft[fLen] == fChar {
				fLen++
			}
			info := trimmedLeft[fLen:]
			if fChar != '`' || !strings.ContainsRune(info, '`') {
				fenceStart := i
				i++
				for i < len(lines) {
					tl := strings.TrimSpace(lines[i])
					if len(tl) >= fLen {
						allMatch := true
						for k := 0; k < len(tl); k++ {
							if tl[k] != fChar {
								allMatch = false
								break
							}
						}
						if allMatch {
							i++
							break
						}
					}
					i++
				}
				fullFence := strings.Join(lines[fenceStart:i], "\n")
				outLines = append(outLines, newGuard(fullFence))
				continue
			}
		}

		// Protect inline backtick code spans on non-fenced lines
		line := lines[i]
		if strings.ContainsRune(line, '`') {
			var lb strings.Builder
			pos := 0
			for pos < len(line) {
				if line[pos] == '\\' && pos+1 < len(line) {
					lb.WriteString(line[pos : pos+2])
					pos += 2
					continue
				}
				if line[pos] == '`' {
					ticks := 0
					for pos+ticks < len(line) && line[pos+ticks] == '`' {
						ticks++
					}
					closePos := findMatchingBackticks(line, pos+ticks, ticks)
					if closePos != -1 {
						span := line[pos : closePos+ticks]
						lb.WriteString(newGuard(span))
						pos = closePos + ticks
						continue
					}
					lb.WriteString(line[pos : pos+ticks])
					pos += ticks
					continue
				}
				lb.WriteByte(line[pos])
				pos++
			}
			outLines = append(outLines, lb.String())
		} else {
			outLines = append(outLines, line)
		}
		i++
	}

	return strings.Join(outLines, "\n"), guards
}

// maskMarkdownRegionsPreservingLines replaces fenced/inline code inside @markdown...@endmarkdown
// and <x-markdown...>...</x-markdown> with same-length space/newline padding so ValidateBladeTemplate
// preserves exact 1-based line and column numbers for all surrounding Blade directives and expressions.
func maskMarkdownRegionsPreservingLines(src string) string {
	if !strings.Contains(src, "@markdown") && !strings.Contains(src, "<x-markdown") && !strings.Contains(src, "<x:markdown") {
		return src
	}
	buf := []byte(src)
	maskSpan := func(start, end int) {
		for k := start; k < end && k < len(buf); k++ {
			if buf[k] != '\n' && buf[k] != '\r' {
				buf[k] = ' '
			}
		}
	}
	maskCodeInRegion := func(regStart, regEnd int) {
		sub := src[regStart:regEnd]
		pos := 0
		for pos < len(sub) {
			lineEnd := strings.IndexByte(sub[pos:], '\n')
			if lineEnd == -1 {
				lineEnd = len(sub)
			} else {
				lineEnd = pos + lineEnd
			}
			line := sub[pos:lineEnd]
			tl := strings.TrimLeft(line, " \t")
			if len(tl) >= 3 && (strings.HasPrefix(tl, "```") || strings.HasPrefix(tl, "~~~")) {
				fChar := tl[0]
				fLen := 0
				for fLen < len(tl) && tl[fLen] == fChar {
					fLen++
				}
				if fChar != '`' || !strings.ContainsRune(tl[fLen:], '`') {
					fenceStart := pos
					cur := lineEnd
					if cur < len(sub) && sub[cur] == '\n' {
						cur++
					}
					for cur < len(sub) {
						nextNL := strings.IndexByte(sub[cur:], '\n')
						var cLine string
						var nextCur int
						if nextNL == -1 {
							cLine = sub[cur:]
							nextCur = len(sub)
						} else {
							cLine = sub[cur : cur+nextNL]
							nextCur = cur + nextNL + 1
						}
						ctl := strings.TrimSpace(cLine)
						if len(ctl) >= fLen {
							okClose := true
							for x := 0; x < len(ctl); x++ {
								if ctl[x] != fChar {
									okClose = false
									break
								}
							}
							if okClose {
								cur = nextCur
								break
							}
						}
						cur = nextCur
					}
					maskSpan(regStart+fenceStart, regStart+cur)
					pos = cur
					continue
				}
			}
			// Inline code spans on line
			p := pos
			for p < lineEnd {
				if sub[p] == '\\' && p+1 < lineEnd {
					p += 2
					continue
				}
				if sub[p] == '`' {
					ticks := 0
					for p+ticks < lineEnd && sub[p+ticks] == '`' {
						ticks++
					}
					cp := findMatchingBackticks(sub[:lineEnd], p+ticks, ticks)
					if cp != -1 {
						maskSpan(regStart+p, regStart+cp+ticks)
						p = cp + ticks
						continue
					}
					p += ticks
					continue
				}
				p++
			}
			pos = lineEnd
			if pos < len(sub) && sub[pos] == '\n' {
				pos++
			}
		}
	}

	cursor := 0
	for cursor < len(src) {
		if strings.HasPrefix(src[cursor:], "@markdown") && (cursor+9 >= len(src) || !isDirectiveIdentChar(src[cursor+9])) {
			bodyStart := cursor + 9
			ws := bodyStart
			for ws < len(src) && (src[ws] == ' ' || src[ws] == '\t') {
				ws++
			}
			hasInlineArg := false
			if ws < len(src) && src[ws] == '(' {
				inner, endPos := readBalancedParensChecked(src, ws)
				if endPos != -1 {
					bodyStart = endPos
					// If @markdown($var) has no matching @endmarkdown, it's inline
					if !hasMatchingMarkdownEndDirective(src, bodyStart) && strings.TrimSpace(inner) != "" {
						hasInlineArg = true
					}
				}
			}
			if !hasInlineArg {
				endIdx := findMarkdownEndDirective(src, bodyStart)
				if endIdx != -1 {
					maskCodeInRegion(bodyStart, endIdx)
					cursor = endIdx + len("@endmarkdown")
					continue
				}
			}
		}
		if strings.HasPrefix(src[cursor:], "<x-markdown") || strings.HasPrefix(src[cursor:], "<x:markdown") {
			tagEnd := findTagClosingBracket(src, cursor)
			if tagEnd != -1 && !strings.HasSuffix(strings.TrimSpace(src[cursor:tagEnd]), "/") {
				closeIdx := strings.Index(src[tagEnd+1:], "</x-markdown>")
				closeLen := len("</x-markdown>")
				if closeIdx == -1 {
					closeIdx = strings.Index(src[tagEnd+1:], "</x:markdown>")
				}
				if closeIdx != -1 {
					maskCodeInRegion(tagEnd+1, tagEnd+1+closeIdx)
					cursor = tagEnd + 1 + closeIdx + closeLen
					continue
				}
			}
		}
		cursor++
	}
	return string(buf)
}

func restoreMarkdownCodeGuards(s string, guards map[string]string) string {
	if len(guards) == 0 {
		return s
	}
	out := s
	for tok, orig := range guards {
		out = strings.ReplaceAll(out, tok, orig)
	}
	return out
}

func dedentMarkdownBlock(src string) string {
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	// Trim leading/trailing completely empty lines
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lead, _ := countLeadingSpaces(line)
		if minIndent == -1 || lead < minIndent {
			minIndent = lead
		}
	}
	if minIndent <= 0 {
		return strings.Join(lines, "\n")
	}
	for idx, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[idx] = ""
			continue
		}
		lines[idx] = stripUpToLeadingSpaces(line, minIndent)
	}
	return strings.Join(lines, "\n")
}
