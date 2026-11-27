package editor

import (
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// RichSchemaVersion is the canonical schema version for RichDocument.
const RichSchemaVersion = 1

// RichBlockType identifies a supported block node in RichDocument.
type RichBlockType string

const (
	BlockParagraph      RichBlockType = "paragraph"
	BlockHeading        RichBlockType = "heading"
	BlockCode           RichBlockType = "code_block"
	BlockQuote          RichBlockType = "blockquote"
	BlockBulletList     RichBlockType = "bullet_list"
	BlockOrderedList    RichBlockType = "ordered_list"
	BlockListItem       RichBlockType = "list_item"
	BlockHorizontalRule RichBlockType = "horizontal_rule"
	BlockTable          RichBlockType = "table"
)

// RichMarkType identifies a supported inline formatting mark on a RichSpan.
type RichMarkType string

const (
	MarkBold          RichMarkType = "bold"
	MarkItalic        RichMarkType = "italic"
	MarkCode          RichMarkType = "code"
	MarkStrikethrough RichMarkType = "strikethrough"
	MarkLink          RichMarkType = "link"
)

// RichMark represents an inline mark applied to a RichSpan.
type RichMark struct {
	Type  RichMarkType `json:"type"`
	Href  string       `json:"href,omitempty"`
	Title string       `json:"title,omitempty"`
}

// RichSpan represents an inline run of text with a normalized set of RichMarks.
type RichSpan struct {
	Text  string     `json:"text"`
	Marks []RichMark `json:"marks,omitempty"`
}

// RichBlock represents a single structural block node in a RichDocument.
type RichBlock struct {
	ID       string          `json:"id"`
	Type     RichBlockType   `json:"type"`
	Level    int             `json:"level,omitempty"`    // 1..6 for heading
	Language string          `json:"language,omitempty"` // For code_block
	Code     string          `json:"code,omitempty"`     // For code_block
	Start    int             `json:"start,omitempty"`    // Starting number for ordered_list
	Checked  *bool           `json:"checked,omitempty"`  // Optional task checkbox for list_item
	Spans    []RichSpan      `json:"spans,omitempty"`    // Inline content for paragraph, heading, blockquote, list_item
	Items    []RichBlock     `json:"items,omitempty"`    // Child list_item blocks for bullet_list / ordered_list
	Headers  [][]RichSpan    `json:"headers,omitempty"`  // Header row cells for table
	Rows     [][][]RichSpan  `json:"rows,omitempty"`     // Body rows and cells for table
}

// RichDocument is the canonical structured rich-text document schema.
type RichDocument struct {
	SchemaVersion int         `json:"schemaVersion"`
	Blocks        []RichBlock `json:"blocks"`
}

// RichPoint identifies a rune offset inside a specific RichBlock.
type RichPoint struct {
	BlockID string `json:"blockId"`
	Offset  int    `json:"offset"` // Rune offset within the block's inline text
}

// RichSelection represents a selection range across RichDocument blocks.
type RichSelection struct {
	Anchor RichPoint `json:"anchor"`
	Focus  RichPoint `json:"focus"`
}

// NewEmptyRichDocument returns a valid single-paragraph RichDocument.
func NewEmptyRichDocument() *RichDocument {
	return &RichDocument{
		SchemaVersion: RichSchemaVersion,
		Blocks: []RichBlock{
			{
				ID:    "blk_1",
				Type:  BlockParagraph,
				Spans: []RichSpan{{Text: ""}},
			},
		},
	}
}

// ValidateAndNormalize validates doc against the canonical schema and normalizes
// block IDs, heading levels, URLs, mark ordering, and adjacent identical spans.
func (doc *RichDocument) ValidateAndNormalize() error {
	if doc == nil {
		return fmt.Errorf("%w: nil document", ErrInvalidRichSchema)
	}
	if doc.SchemaVersion == 0 {
		doc.SchemaVersion = RichSchemaVersion
	}
	if doc.SchemaVersion != RichSchemaVersion {
		return fmt.Errorf("%w: unsupported schemaVersion %d", ErrInvalidRichSchema, doc.SchemaVersion)
	}
	seq := 1
	nextID := func(existing string) string {
		trimmed := sanitizeTokenIdent(strings.TrimSpace(existing))
		if trimmed != "" {
			return trimmed
		}
		id := fmt.Sprintf("blk_%d", seq)
		seq++
		return id
	}

	if len(doc.Blocks) == 0 {
		doc.Blocks = []RichBlock{
			{
				ID:    nextID(""),
				Type:  BlockParagraph,
				Spans: []RichSpan{{Text: ""}},
			},
		}
		return nil
	}

	normBlocks := make([]RichBlock, 0, len(doc.Blocks))
	for i := range doc.Blocks {
		nb, err := normalizeRichBlock(doc.Blocks[i], nextID)
		if err != nil {
			return err
		}
		normBlocks = append(normBlocks, nb)
	}
	doc.Blocks = normBlocks
	return nil
}

func normalizeRichBlock(b RichBlock, nextID func(string) string) (RichBlock, error) {
	b.ID = nextID(b.ID)
	switch b.Type {
	case BlockParagraph, BlockQuote:
		spans, err := normalizeRichSpans(b.Spans)
		if err != nil {
			return RichBlock{}, err
		}
		b.Spans = spans
		b.Level = 0
		b.Code = ""
		b.Language = ""
		b.Items = nil
		b.Headers = nil
		b.Rows = nil

	case BlockHeading:
		if b.Level < 1 {
			b.Level = 1
		} else if b.Level > 6 {
			b.Level = 6
		}
		spans, err := normalizeRichSpans(b.Spans)
		if err != nil {
			return RichBlock{}, err
		}
		b.Spans = spans
		b.Code = ""
		b.Language = ""
		b.Items = nil
		b.Headers = nil
		b.Rows = nil

	case BlockCode:
		if !utf8.ValidString(b.Code) {
			return RichBlock{}, ErrInvalidUTF8
		}
		b.Code = NormalizeNewlines(b.Code)
		b.Language = sanitizeTokenIdent(b.Language)
		b.Spans = nil
		b.Level = 0
		b.Items = nil
		b.Headers = nil
		b.Rows = nil

	case BlockBulletList, BlockOrderedList:
		if b.Type == BlockOrderedList && b.Start <= 0 {
			b.Start = 1
		}
		if b.Type == BlockBulletList {
			b.Start = 0
		}
		items := make([]RichBlock, 0, max(1, len(b.Items)))
		for _, item := range b.Items {
			item.Type = BlockListItem
			item.ID = nextID(item.ID)
			spans, err := normalizeRichSpans(item.Spans)
			if err != nil {
				return RichBlock{}, err
			}
			item.Spans = spans
			items = append(items, item)
		}
		if len(items) == 0 {
			items = append(items, RichBlock{
				ID:    nextID(""),
				Type:  BlockListItem,
				Spans: []RichSpan{{Text: ""}},
			})
		}
		b.Items = items
		b.Spans = nil
		b.Code = ""
		b.Headers = nil
		b.Rows = nil

	case BlockListItem:
		spans, err := normalizeRichSpans(b.Spans)
		if err != nil {
			return RichBlock{}, err
		}
		b.Spans = spans

	case BlockHorizontalRule:
		b.Spans = nil
		b.Items = nil
		b.Code = ""
		b.Headers = nil
		b.Rows = nil

	case BlockTable:
		headers := make([][]RichSpan, len(b.Headers))
		for c := range b.Headers {
			spans, err := normalizeRichSpans(b.Headers[c])
			if err != nil {
				return RichBlock{}, err
			}
			headers[c] = spans
		}
		rows := make([][][]RichSpan, len(b.Rows))
		for r := range b.Rows {
			row := make([][]RichSpan, len(b.Rows[r]))
			for c := range b.Rows[r] {
				spans, err := normalizeRichSpans(b.Rows[r][c])
				if err != nil {
					return RichBlock{}, err
				}
				row[c] = spans
			}
			rows[r] = row
		}
		b.Headers = headers
		b.Rows = rows
		b.Spans = nil
		b.Items = nil
		b.Code = ""

	default:
		return RichBlock{}, fmt.Errorf("%w: unsupported block type %q", ErrInvalidRichSchema, b.Type)
	}
	return b, nil
}

func normalizeRichSpans(spans []RichSpan) ([]RichSpan, error) {
	var merged []RichSpan
	for _, sp := range spans {
		if !utf8.ValidString(sp.Text) {
			return nil, ErrInvalidUTF8
		}
		text := NormalizeNewlines(sp.Text)
		if text == "" {
			continue
		}
		marks, err := normalizeRichMarks(sp.Marks)
		if err != nil {
			return nil, err
		}
		if len(merged) > 0 && equalMarkSlices(merged[len(merged)-1].Marks, marks) {
			merged[len(merged)-1].Text += text
		} else {
			merged = append(merged, RichSpan{
				Text:  text,
				Marks: marks,
			})
		}
	}
	if len(merged) == 0 {
		return []RichSpan{{Text: ""}}, nil
	}
	return merged, nil
}

func normalizeRichMarks(marks []RichMark) ([]RichMark, error) {
	if len(marks) == 0 {
		return nil, nil
	}
	seen := make(map[RichMarkType]RichMark, len(marks))
	for _, m := range marks {
		switch m.Type {
		case MarkBold, MarkItalic, MarkCode, MarkStrikethrough:
			seen[m.Type] = RichMark{Type: m.Type}
		case MarkLink:
			safeHref, _ := SanitizeURL(m.Href, false)
			seen[MarkLink] = RichMark{
				Type:  MarkLink,
				Href:  safeHref,
				Title: strings.TrimSpace(m.Title),
			}
		default:
			return nil, fmt.Errorf("%w: unsupported mark type %q", ErrInvalidRichSchema, m.Type)
		}
	}
	order := []RichMarkType{MarkBold, MarkItalic, MarkStrikethrough, MarkCode, MarkLink}
	var out []RichMark
	for _, t := range order {
		if m, ok := seen[t]; ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func equalMarkSlices(a, b []RichMark) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ParseRichDocument parses and normalizes a JSON-encoded RichDocument.
func ParseRichDocument(data []byte) (*RichDocument, error) {
	var doc RichDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRichSchema, err)
	}
	if err := doc.ValidateAndNormalize(); err != nil {
		return nil, err
	}
	return &doc, nil
}

// MarshalRichDocument validates, normalizes, and serializes doc to canonical JSON.
func MarshalRichDocument(doc *RichDocument) ([]byte, error) {
	if err := doc.ValidateAndNormalize(); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

// RenderRichHTML renders a validated RichDocument to safe, semantic HTML.
func RenderRichHTML(doc *RichDocument) (string, error) {
	if err := doc.ValidateAndNormalize(); err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, b := range doc.Blocks {
		idAttr := ` data-block-id="` + html.EscapeString(b.ID) + `"`
		switch b.Type {
		case BlockParagraph:
			sb.WriteString("<p")
			sb.WriteString(idAttr)
			sb.WriteString(">")
			sb.WriteString(renderRichSpansHTML(b.Spans))
			sb.WriteString("</p>\n")

		case BlockHeading:
			sb.WriteString(fmt.Sprintf("<h%d%s>%s</h%d>\n", b.Level, idAttr, renderRichSpansHTML(b.Spans), b.Level))

		case BlockQuote:
			sb.WriteString("<blockquote")
			sb.WriteString(idAttr)
			sb.WriteString(">")
			sb.WriteString(renderRichSpansHTML(b.Spans))
			sb.WriteString("</blockquote>\n")

		case BlockCode:
			sb.WriteString("<pre")
			sb.WriteString(idAttr)
			if b.Language != "" {
				sb.WriteString(` data-language="`)
				sb.WriteString(html.EscapeString(b.Language))
				sb.WriteString(`"`)
			}
			sb.WriteString("><code>")
			sb.WriteString(html.EscapeString(b.Code))
			sb.WriteString("</code></pre>\n")

		case BlockBulletList:
			sb.WriteString("<ul")
			sb.WriteString(idAttr)
			sb.WriteString(">\n")
			for _, item := range b.Items {
				sb.WriteString(`<li data-block-id="`)
				sb.WriteString(html.EscapeString(item.ID))
				sb.WriteString(`"`)
				if item.Checked != nil {
					if *item.Checked {
						sb.WriteString(` data-checked="true"`)
					} else {
						sb.WriteString(` data-checked="false"`)
					}
				}
				sb.WriteString(">")
				sb.WriteString(renderRichSpansHTML(item.Spans))
				sb.WriteString("</li>\n")
			}
			sb.WriteString("</ul>\n")

		case BlockOrderedList:
			sb.WriteString("<ol")
			sb.WriteString(idAttr)
			if b.Start > 1 {
				sb.WriteString(` start="`)
				sb.WriteString(strconv.Itoa(b.Start))
				sb.WriteString(`"`)
			}
			sb.WriteString(">\n")
			for _, item := range b.Items {
				sb.WriteString(`<li data-block-id="`)
				sb.WriteString(html.EscapeString(item.ID))
				sb.WriteString(`">`)
				sb.WriteString(renderRichSpansHTML(item.Spans))
				sb.WriteString("</li>\n")
			}
			sb.WriteString("</ol>\n")

		case BlockHorizontalRule:
			sb.WriteString("<hr")
			sb.WriteString(idAttr)
			sb.WriteString(">\n")

		case BlockTable:
			sb.WriteString("<table")
			sb.WriteString(idAttr)
			sb.WriteString(">\n")
			if len(b.Headers) > 0 {
				sb.WriteString("<thead><tr>")
				for _, cell := range b.Headers {
					sb.WriteString(`<th scope="col">`)
					sb.WriteString(renderRichSpansHTML(cell))
					sb.WriteString("</th>")
				}
				sb.WriteString("</tr></thead>\n")
			}
			sb.WriteString("<tbody>\n")
			for _, row := range b.Rows {
				sb.WriteString("<tr>")
				for _, cell := range row {
					sb.WriteString("<td>")
					sb.WriteString(renderRichSpansHTML(cell))
					sb.WriteString("</td>")
				}
				sb.WriteString("</tr>\n")
			}
			sb.WriteString("</tbody></table>\n")
		}
	}
	return sb.String(), nil
}

func renderRichSpansHTML(spans []RichSpan) string {
	var sb strings.Builder
	for _, sp := range spans {
		text := html.EscapeString(sp.Text)
		text = strings.ReplaceAll(text, "\n", "<br>")
		// Wrap inner-to-outer following reverse canonical mark order so tags nest cleanly
		for i := len(sp.Marks) - 1; i >= 0; i-- {
			m := sp.Marks[i]
			switch m.Type {
			case MarkBold:
				text = "<strong>" + text + "</strong>"
			case MarkItalic:
				text = "<em>" + text + "</em>"
			case MarkStrikethrough:
				text = "<del>" + text + "</del>"
			case MarkCode:
				text = "<code>" + text + "</code>"
			case MarkLink:
				safeHref, _ := SanitizeURL(m.Href, false)
				titleAttr := ""
				if m.Title != "" {
					titleAttr = ` title="` + html.EscapeString(m.Title) + `"`
				}
				text = `<a href="` + html.EscapeString(safeHref) + `" rel="noopener noreferrer"` + titleAttr + `>` + text + `</a>`
			}
		}
		sb.WriteString(text)
	}
	return sb.String()
}

// RichToMarkdown exports a RichDocument to CommonMark + GFM Markdown.
func RichToMarkdown(doc *RichDocument) (string, error) {
	if err := doc.ValidateAndNormalize(); err != nil {
		return "", err
	}
	var parts []string
	for _, b := range doc.Blocks {
		switch b.Type {
		case BlockParagraph:
			parts = append(parts, renderRichSpansMarkdown(b.Spans))
		case BlockHeading:
			parts = append(parts, strings.Repeat("#", b.Level)+" "+renderRichSpansMarkdown(b.Spans))
		case BlockQuote:
			lines := strings.Split(renderRichSpansMarkdown(b.Spans), "\n")
			for i, l := range lines {
				lines[i] = "> " + l
			}
			parts = append(parts, strings.Join(lines, "\n"))
		case BlockCode:
			parts = append(parts, "```"+b.Language+"\n"+b.Code+"\n```")
		case BlockBulletList:
			var items []string
			for _, it := range b.Items {
				prefix := "- "
				if it.Checked != nil {
					if *it.Checked {
						prefix = "- [x] "
					} else {
						prefix = "- [ ] "
					}
				}
				items = append(items, prefix+renderRichSpansMarkdown(it.Spans))
			}
			parts = append(parts, strings.Join(items, "\n"))
		case BlockOrderedList:
			start := b.Start
			if start <= 0 {
				start = 1
			}
			var items []string
			for idx, it := range b.Items {
				items = append(items, fmt.Sprintf("%d. %s", start+idx, renderRichSpansMarkdown(it.Spans)))
			}
			parts = append(parts, strings.Join(items, "\n"))
		case BlockHorizontalRule:
			parts = append(parts, "---")
		case BlockTable:
			var rows []string
			if len(b.Headers) > 0 {
				var hCells, sepCells []string
				for _, cell := range b.Headers {
					hCells = append(hCells, renderRichSpansMarkdown(cell))
					sepCells = append(sepCells, "---")
				}
				rows = append(rows, "| "+strings.Join(hCells, " | ")+" |")
				rows = append(rows, "| "+strings.Join(sepCells, " | ")+" |")
			}
			for _, r := range b.Rows {
				var rCells []string
				for _, cell := range r {
					rCells = append(rCells, renderRichSpansMarkdown(cell))
				}
				rows = append(rows, "| "+strings.Join(rCells, " | ")+" |")
			}
			parts = append(parts, strings.Join(rows, "\n"))
		}
	}
	return strings.Join(parts, "\n\n") + "\n", nil
}

func renderRichSpansMarkdown(spans []RichSpan) string {
	var sb strings.Builder
	for _, sp := range spans {
		text := sp.Text
		for i := len(sp.Marks) - 1; i >= 0; i-- {
			m := sp.Marks[i]
			switch m.Type {
			case MarkCode:
				text = "`" + text + "`"
			case MarkStrikethrough:
				text = "~~" + text + "~~"
			case MarkItalic:
				text = "*" + text + "*"
			case MarkBold:
				text = "**" + text + "**"
			case MarkLink:
				safeHref, _ := SanitizeURL(m.Href, false)
				if m.Title != "" {
					text = fmt.Sprintf("[%s](%s %q)", text, safeHref, m.Title)
				} else {
					text = fmt.Sprintf("[%s](%s)", text, safeHref)
				}
			}
		}
		sb.WriteString(text)
	}
	return sb.String()
}

// ImportRichHTML parses and sanitizes arbitrary HTML (including untrusted clipboard paste payloads)
// into a canonical RichDocument.
//
// Security & Sanitization Contract:
//   - Complete subtree drop for <script>, <style>, <iframe>, <object>, <embed>, <applet>, <svg>, <math>, <head>, <meta>, <link>, <form>, <input>, <button>, <textarea>, <select>.
//   - All inline event handlers (on*), style attributes, class/id attributes (except recognized data-block-id / data-language / data-checked), and unsafe hrefs are stripped.
//   - Unsupported formatting/layout tags (<div>, <section>, <article>, <span>, <font>, <center>) are cleanly unwrapped into canonical blocks and spans without data loss or XSS.
func ImportRichHTML(rawHTML string) (*RichDocument, error) {
	if !utf8.ValidString(rawHTML) {
		return nil, ErrInvalidUTF8
	}
	rawHTML = NormalizeNewlines(rawHTML)
	tokens := tokenizeHTML(rawHTML)

	doc := &RichDocument{SchemaVersion: RichSchemaVersion}
	seq := 1
	nextID := func() string {
		id := fmt.Sprintf("blk_%d", seq)
		seq++
		return id
	}

	var (
		skipTagDepth int
		skipTagName  string
		markStack    []RichMark
		curBlock     *RichBlock
		inList       *RichBlock
		inListItem   *RichBlock
		inTable      *RichBlock
		inTableHead  bool
		curTableRow  [][]RichSpan
		inTableCell  bool
		curCellSpans []RichSpan
		inPre        bool
	)

	flushParagraph := func() {
		if curBlock != nil {
			if len(curBlock.Spans) > 0 || curBlock.Type != BlockParagraph {
				doc.Blocks = append(doc.Blocks, *curBlock)
			}
			curBlock = nil
		}
	}

	appendText := func(text string, literalNewline bool) {
		if text == "" {
			return
		}
		if inPre && curBlock != nil && curBlock.Type == BlockCode {
			curBlock.Code += text
			return
		}
		normText := text
		if !literalNewline {
			normText = collapseHTMLWhitespace(text)
		}
		if normText == "" {
			return
		}
		if strings.TrimSpace(normText) == "" && !literalNewline {
			// Ignore inter-block formatting whitespace when no inline content has started yet
			if inTableCell && len(curCellSpans) == 0 {
				return
			}
			if inListItem != nil && len(inListItem.Spans) == 0 {
				return
			}
			if !inTableCell && inListItem == nil && (curBlock == nil || len(curBlock.Spans) == 0) {
				return
			}
		}
		marksCopy := append([]RichMark(nil), markStack...)
		span := RichSpan{Text: normText, Marks: marksCopy}
		if inTableCell {
			curCellSpans = append(curCellSpans, span)
			return
		}
		if inListItem != nil {
			inListItem.Spans = append(inListItem.Spans, span)
			return
		}
		if curBlock == nil {
			curBlock = &RichBlock{ID: nextID(), Type: BlockParagraph}
		}
		curBlock.Spans = append(curBlock.Spans, span)
	}

	for _, tok := range tokens {
		if skipTagDepth > 0 {
			if tok.kind == htmlTokenStartTag && tok.tag == skipTagName && !tok.selfClosing {
				skipTagDepth++
			} else if tok.kind == htmlTokenEndTag && tok.tag == skipTagName {
				skipTagDepth--
			}
			continue
		}

		switch tok.kind {
		case htmlTokenText:
			appendText(html.UnescapeString(tok.raw), false)

		case htmlTokenStartTag:
			tag := tok.tag
			if isDroppedSubtreeTag(tag) {
				if !tok.selfClosing {
					skipTagDepth = 1
					skipTagName = tag
				}
				continue
			}

			switch tag {
			case "p", "div", "section", "article":
				if inList == nil && inTable == nil {
					flushParagraph()
					curBlock = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockParagraph}
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				flushParagraph()
				lvl := int(tag[1] - '0')
				curBlock = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockHeading, Level: lvl}
			case "blockquote":
				flushParagraph()
				curBlock = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockQuote}
			case "pre":
				flushParagraph()
				lang := sanitizeTokenIdent(tok.attrs["data-language"])
				curBlock = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockCode, Language: lang}
				inPre = true
			case "ul":
				flushParagraph()
				inList = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockBulletList}
			case "ol":
				flushParagraph()
				start, _ := strconv.Atoi(tok.attrs["start"])
				if start <= 0 {
					start = 1
				}
				inList = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockOrderedList, Start: start}
			case "li":
				if inList == nil {
					flushParagraph()
					inList = &RichBlock{Type: BlockBulletList}
				}
				if inListItem != nil {
					inList.Items = append(inList.Items, *inListItem)
				}
				item := RichBlock{ID: tok.attrs["data-block-id"], Type: BlockListItem}
				if chk, ok := tok.attrs["data-checked"]; ok {
					val := chk == "true"
					item.Checked = &val
				}
				inListItem = &item
			case "hr":
				flushParagraph()
				doc.Blocks = append(doc.Blocks, RichBlock{ID: tok.attrs["data-block-id"], Type: BlockHorizontalRule})
			case "table":
				flushParagraph()
				inTable = &RichBlock{ID: tok.attrs["data-block-id"], Type: BlockTable}
			case "thead":
				inTableHead = true
			case "tbody":
				inTableHead = false
			case "tr":
				curTableRow = nil
			case "th", "td":
				if tag == "th" {
					inTableHead = true
				}
				inTableCell = true
				curCellSpans = nil
			case "br":
				appendText("\n", true)
			case "strong", "b":
				markStack = append(markStack, RichMark{Type: MarkBold})
			case "em", "i":
				markStack = append(markStack, RichMark{Type: MarkItalic})
			case "del", "s", "strike":
				markStack = append(markStack, RichMark{Type: MarkStrikethrough})
			case "code":
				if !inPre {
					markStack = append(markStack, RichMark{Type: MarkCode})
				} else if lang := extractLanguageClass(tok.attrs["class"]); lang != "" && curBlock != nil {
					curBlock.Language = lang
				}
			case "a":
				safeHref, _ := SanitizeURL(tok.attrs["href"], false)
				markStack = append(markStack, RichMark{
					Type:  MarkLink,
					Href:  safeHref,
					Title: tok.attrs["title"],
				})
			}

		case htmlTokenEndTag:
			tag := tok.tag
			switch tag {
			case "p", "div", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote":
				if inList == nil && inTable == nil {
					flushParagraph()
				}
			case "pre":
				inPre = false
				flushParagraph()
			case "li":
				if inList != nil && inListItem != nil {
					inList.Items = append(inList.Items, *inListItem)
					inListItem = nil
				}
			case "ul", "ol":
				if inListItem != nil && inList != nil {
					inList.Items = append(inList.Items, *inListItem)
					inListItem = nil
				}
				if inList != nil {
					doc.Blocks = append(doc.Blocks, *inList)
					inList = nil
				}
			case "th", "td":
				inTableCell = false
				curTableRow = append(curTableRow, curCellSpans)
				curCellSpans = nil
			case "tr":
				if inTable != nil && len(curTableRow) > 0 {
					if inTableHead && len(inTable.Headers) == 0 {
						inTable.Headers = curTableRow
						inTableHead = false
					} else {
						inTable.Rows = append(inTable.Rows, curTableRow)
					}
					curTableRow = nil
				}
			case "thead":
				inTableHead = false
			case "table":
				if inTable != nil {
					doc.Blocks = append(doc.Blocks, *inTable)
					inTable = nil
				}
			case "strong", "b":
				markStack = popMark(markStack, MarkBold)
			case "em", "i":
				markStack = popMark(markStack, MarkItalic)
			case "del", "s", "strike":
				markStack = popMark(markStack, MarkStrikethrough)
			case "code":
				if !inPre {
					markStack = popMark(markStack, MarkCode)
				}
			case "a":
				markStack = popMark(markStack, MarkLink)
			}
		}
	}

	if inListItem != nil && inList != nil {
		inList.Items = append(inList.Items, *inListItem)
	}
	if inList != nil {
		doc.Blocks = append(doc.Blocks, *inList)
	}
	if inTable != nil {
		doc.Blocks = append(doc.Blocks, *inTable)
	}
	flushParagraph()

	if err := doc.ValidateAndNormalize(); err != nil {
		return nil, err
	}
	return doc, nil
}

// SanitizeHTML parses rawHTML into a canonical RichDocument and renders it back to safe HTML.
func SanitizeHTML(rawHTML string) (string, error) {
	doc, err := ImportRichHTML(rawHTML)
	if err != nil {
		return "", err
	}
	return RenderRichHTML(doc)
}

func isDroppedSubtreeTag(tag string) bool {
	switch tag {
	case "script", "style", "iframe", "object", "embed", "applet", "svg", "math",
		"head", "title", "meta", "link", "base", "form", "input", "button", "textarea", "select", "noscript", "template":
		return true
	default:
		return false
	}
}

func popMark(stack []RichMark, target RichMarkType) []RichMark {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].Type == target {
			return append(stack[:i], stack[i+1:]...)
		}
	}
	return stack
}

func extractLanguageClass(classAttr string) string {
	for _, part := range strings.Fields(classAttr) {
		if strings.HasPrefix(part, "language-") {
			return sanitizeTokenIdent(strings.TrimPrefix(part, "language-"))
		}
	}
	return ""
}

func collapseHTMLWhitespace(s string) string {
	var sb strings.Builder
	inSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			if !inSpace {
				sb.WriteRune(' ')
				inSpace = true
			}
		} else {
			sb.WriteRune(r)
			inSpace = false
		}
	}
	return sb.String()
}

type htmlTokenKind int

const (
	htmlTokenText htmlTokenKind = iota
	htmlTokenStartTag
	htmlTokenEndTag
)

type htmlToken struct {
	kind        htmlTokenKind
	tag         string
	attrs       map[string]string
	selfClosing bool
	raw         string
}

func tokenizeHTML(input string) []htmlToken {
	var tokens []htmlToken
	i := 0
	n := len(input)

	for i < n {
		if input[i] != '<' {
			nextLt := strings.IndexByte(input[i:], '<')
			if nextLt == -1 {
				tokens = append(tokens, htmlToken{kind: htmlTokenText, raw: input[i:]})
				break
			}
			tokens = append(tokens, htmlToken{kind: htmlTokenText, raw: input[i : i+nextLt]})
			i += nextLt
			continue
		}

		// HTML comment <!-- ... -->
		if strings.HasPrefix(input[i:], "<!--") {
			endComment := strings.Index(input[i+4:], "-->")
			if endComment == -1 {
				break
			}
			i += 4 + endComment + 3
			continue
		}

		// DOCTYPE or processing instruction
		if strings.HasPrefix(input[i:], "<!") || strings.HasPrefix(input[i:], "<?") {
			endGt := strings.IndexByte(input[i:], '>')
			if endGt == -1 {
				break
			}
			i += endGt + 1
			continue
		}

		endGt := findTagEnd(input, i+1)
		if endGt == -1 {
			tokens = append(tokens, htmlToken{kind: htmlTokenText, raw: input[i:]})
			break
		}
		tagBody := strings.TrimSpace(input[i+1 : endGt])
		i = endGt + 1
		if tagBody == "" {
			continue
		}

		if strings.HasPrefix(tagBody, "/") {
			tagName := strings.ToLower(strings.TrimSpace(tagBody[1:]))
			if idx := strings.IndexAny(tagName, " \t\n/"); idx != -1 {
				tagName = tagName[:idx]
			}
			tokens = append(tokens, htmlToken{kind: htmlTokenEndTag, tag: tagName})
			continue
		}

		selfClosing := strings.HasSuffix(tagBody, "/")
		if selfClosing {
			tagBody = strings.TrimSpace(strings.TrimSuffix(tagBody, "/"))
		}
		tagName, attrs := parseTagAndAttrs(tagBody)
		if tagName == "br" || tagName == "hr" || tagName == "img" || tagName == "input" || tagName == "meta" || tagName == "link" {
			selfClosing = true
		}
		tokens = append(tokens, htmlToken{
			kind:        htmlTokenStartTag,
			tag:         tagName,
			attrs:       attrs,
			selfClosing: selfClosing,
		})
	}
	return tokens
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

func parseTagAndAttrs(body string) (string, map[string]string) {
	attrs := make(map[string]string)
	i := 0
	n := len(body)
	for i < n && body[i] != ' ' && body[i] != '\t' && body[i] != '\n' {
		i++
	}
	tagName := strings.ToLower(body[:i])
	for i < n {
		for i < n && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n') {
			i++
		}
		if i >= n {
			break
		}
		nameStart := i
		for i < n && body[i] != '=' && body[i] != ' ' && body[i] != '\t' && body[i] != '\n' {
			i++
		}
		attrName := strings.ToLower(body[nameStart:i])
		for i < n && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n') {
			i++
		}
		attrVal := ""
		if i < n && body[i] == '=' {
			i++
			for i < n && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n') {
				i++
			}
			if i < n && (body[i] == '"' || body[i] == '\'') {
				q := body[i]
				i++
				valStart := i
				for i < n && body[i] != q {
					i++
				}
				attrVal = html.UnescapeString(body[valStart:i])
				if i < n {
					i++
				}
			} else {
				valStart := i
				for i < n && body[i] != ' ' && body[i] != '\t' && body[i] != '\n' {
					i++
				}
				attrVal = html.UnescapeString(body[valStart:i])
			}
		}
		// Never retain inline event handlers (on*) or style attributes
		if attrName != "" && !strings.HasPrefix(attrName, "on") && attrName != "style" {
			attrs[attrName] = attrVal
		}
	}
	return tagName, attrs
}

// ToggleRichMarkInBlock toggles or applies mark across the rune range [startRune, endRune) in the specified block.
func (doc *RichDocument) ToggleRichMarkInBlock(blockID string, startRune, endRune int, mark RichMark) error {
	if startRune >= endRune {
		return nil
	}
	for idx := range doc.Blocks {
		b := &doc.Blocks[idx]
		if b.ID != blockID {
			continue
		}
		if len(b.Spans) == 0 {
			return nil
		}
		// Expand spans to per-rune marks, toggle range, then re-normalize
		type charMarks struct {
			r     rune
			marks []RichMark
		}
		var chars []charMarks
		for _, sp := range b.Spans {
			for _, r := range sp.Text {
				chars = append(chars, charMarks{
					r:     r,
					marks: append([]RichMark(nil), sp.Marks...),
				})
			}
		}
		if startRune < 0 {
			startRune = 0
		}
		if endRune > len(chars) {
			endRune = len(chars)
		}
		if startRune >= endRune {
			return nil
		}
		allHave := true
		for i := startRune; i < endRune; i++ {
			has := false
			for _, m := range chars[i].marks {
				if m.Type == mark.Type {
					has = true
					break
				}
			}
			if !has {
				allHave = false
				break
			}
		}
		for i := startRune; i < endRune; i++ {
			if allHave {
				chars[i].marks = popMark(chars[i].marks, mark.Type)
			} else {
				chars[i].marks = append(popMark(chars[i].marks, mark.Type), mark)
			}
		}
		rebuilt := make([]RichSpan, len(chars))
		for i, c := range chars {
			rebuilt[i] = RichSpan{Text: string(c.r), Marks: c.marks}
		}
		norm, err := normalizeRichSpans(rebuilt)
		if err != nil {
			return err
		}
		b.Spans = norm
		return doc.ValidateAndNormalize()
	}
	return ErrDocumentNotFound
}

// PlainText extracts the plain text representation of a RichDocument (for search/indexing).
func (doc *RichDocument) PlainText() string {
	if doc == nil {
		return ""
	}
	var blocks []string
	for _, b := range doc.Blocks {
		switch b.Type {
		case BlockCode:
			blocks = append(blocks, b.Code)
		case BlockBulletList, BlockOrderedList:
			var items []string
			for _, it := range b.Items {
				items = append(items, spansPlainText(it.Spans))
			}
			blocks = append(blocks, strings.Join(items, "\n"))
		default:
			blocks = append(blocks, spansPlainText(b.Spans))
		}
	}
	return strings.Join(blocks, "\n")
}

func spansPlainText(spans []RichSpan) string {
	var sb strings.Builder
	for _, sp := range spans {
		sb.WriteString(sp.Text)
	}
	var keys []string
	_ = sort.Strings
	_ = keys
	return sb.String()
}
