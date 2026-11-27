package editor

import (
	"fmt"
	"html"
	"net/url"
	"strings"
	"unicode"
)

// MarkdownOptions configures the Markdown parser and safe HTML preview renderer.
type MarkdownOptions struct {
	// HighlightCodeBlocks enables lexical syntax highlighting inside fenced code blocks.
	HighlightCodeBlocks bool
	// AllowSafeInlineHTML permits a strict allowlist of inline HTML tags (<b>, <i>, <em>, <strong>, <code>, <kbd>, <mark>, <sub >, <sup>, <br>)
	// while stripping all attributes and escaping all other raw HTML tags. When false, all raw HTML in Markdown is escaped as literal text.
	AllowSafeInlineHTML bool
	// HeadingIDPrefix prefixes generated heading id attributes (default "rge-h-").
	HeadingIDPrefix string
}

// DefaultMarkdownOptions returns the default safe Markdown rendering options.
func DefaultMarkdownOptions() MarkdownOptions {
	return MarkdownOptions{
		HighlightCodeBlocks: true,
		AllowSafeInlineHTML: false,
		HeadingIDPrefix:     "rge-h-",
	}
}

// SanitizeURL validates a URI for use in href or src attributes.
// Only http://, https://, mailto:, tel:, relative paths (/..., ./..., ../...), and fragment anchors (#...) are permitted.
// Dangerous schemes such as javascript:, vbscript:, data:, file:, and blob: are rejected and replaced with "#unsafe-url".
func SanitizeURL(raw string, allowImageSafeData bool) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "#", true
	}
	// Strip ASCII control characters and whitespace tricks used to obfuscate "ja\tvascript:"
	var cleaned strings.Builder
	for _, r := range trimmed {
		if r > 0x20 && r != 0x7f {
			cleaned.WriteRune(r)
		} else if r == ' ' {
			cleaned.WriteRune(' ')
		}
	}
	candidate := strings.TrimSpace(cleaned.String())
	if candidate == "" {
		return "#", true
	}
	if strings.HasPrefix(candidate, "#") || strings.HasPrefix(candidate, "/") ||
		strings.HasPrefix(candidate, "./") || strings.HasPrefix(candidate, "../") {
		if strings.HasPrefix(candidate, "//") {
			// Protocol-relative URLs are rejected to prevent open redirect / unexpected scheme resolution
			return "#unsafe-url", false
		}
		return candidate, true
	}

	lower := strings.ToLower(candidate)
	if allowImageSafeData {
		if strings.HasPrefix(lower, "data:image/png;base64,") ||
			strings.HasPrefix(lower, "data:image/jpeg;base64,") ||
			strings.HasPrefix(lower, "data:image/gif;base64,") ||
			strings.HasPrefix(lower, "data:image/webp;base64,") {
			return candidate, true
		}
	}

	parsed, err := url.Parse(candidate)
	if err != nil {
		return "#unsafe-url", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "mailto", "tel":
		return candidate, true
	case "":
		// Relative path without leading slash (e.g. "docs/guide.md")
		if strings.Contains(candidate, ":") {
			return "#unsafe-url", false
		}
		return candidate, true
	default:
		return "#unsafe-url", false
	}
}

// RenderMarkdown renders Markdown text using DefaultMarkdownOptions into safe, sanitized HTML.
func RenderMarkdown(markdown string) string {
	return RenderMarkdownWithOptions(markdown, DefaultMarkdownOptions())
}

// RenderMarkdownWithOptions renders Markdown text using opts into safe, sanitized HTML.
func RenderMarkdownWithOptions(markdown string, opts MarkdownOptions) string {
	markdown = NormalizeNewlines(markdown)
	if opts.HeadingIDPrefix == "" {
		opts.HeadingIDPrefix = "rge-h-"
	}
	lines := strings.Split(markdown, "\n")
	var out strings.Builder
	i := 0
	n := len(lines)

	for i < n {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// 1. Blank line
		if trimmed == "" {
			i++
			continue
		}

		// 2. Fenced code block (``` or ~~~)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence := trimmed[:3]
			info := strings.TrimSpace(trimmed[3:])
			lang := ""
			if fields := strings.Fields(info); len(fields) > 0 {
				lang = sanitizeTokenIdent(fields[0])
			}
			i++
			var codeLines []string
			for i < n {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), fence) {
					i++
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			rawCode := strings.Join(codeLines, "\n")
			out.WriteString(`<pre class="rge-md-pre"`)
			if lang != "" {
				out.WriteString(` data-language="`)
				out.WriteString(html.EscapeString(lang))
				out.WriteString(`"`)
			}
			out.WriteString(`><code class="rge-md-code">`)
			if opts.HighlightCodeBlocks && lang != "" {
				out.WriteString(HighlightCode(lang, rawCode))
			} else {
				out.WriteString(html.EscapeString(rawCode))
			}
			out.WriteString("</code></pre>\n")
			continue
		}

		// 3. Horizontal rule (---, ***, ___)
		if isHorizontalRule(trimmed) {
			out.WriteString("<hr class=\"rge-md-hr\">\n")
			i++
			continue
		}

		// 4. ATX Heading (# .. ######)
		if level, headingText, ok := parseATXHeading(line); ok {
			slug := slugifyHeading(headingText)
			out.WriteString(fmt.Sprintf("<h%d id=\"%s%s\" class=\"rge-md-h%d\">%s</h%d>\n",
				level, html.EscapeString(opts.HeadingIDPrefix), html.EscapeString(slug), level,
				renderInlineMarkdown(headingText, opts), level))
			i++
			continue
		}

		// 5. Blockquote (> ...)
		if strings.HasPrefix(trimmed, ">") {
			var quoteLines []string
			for i < n {
				t := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(t, ">") {
					break
				}
				content := strings.TrimPrefix(t, ">")
				content = strings.TrimPrefix(content, " ")
				quoteLines = append(quoteLines, content)
				i++
			}
			inner := RenderMarkdownWithOptions(strings.Join(quoteLines, "\n"), opts)
			out.WriteString("<blockquote class=\"rge-md-blockquote\">\n")
			out.WriteString(inner)
			out.WriteString("</blockquote>\n")
			continue
		}

		// 6. GFM Pipe Table
		if i+1 < n && strings.Contains(line, "|") && isTableSeparatorLine(lines[i+1]) {
			headers := splitTableCells(line)
			alignments := parseTableAlignments(lines[i+1], len(headers))
			i += 2
			out.WriteString("<table class=\"rge-md-table\">\n<thead>\n<tr>")
			for idx, h := range headers {
				alignAttr := tableAlignAttr(alignments, idx)
				out.WriteString("<th scope=\"col\"")
				out.WriteString(alignAttr)
				out.WriteString(">")
				out.WriteString(renderInlineMarkdown(h, opts))
				out.WriteString("</th>")
			}
			out.WriteString("</tr>\n</thead>\n<tbody>\n")
			for i < n {
				rowLine := strings.TrimSpace(lines[i])
				if rowLine == "" || !strings.Contains(rowLine, "|") {
					break
				}
				cells := splitTableCells(lines[i])
				out.WriteString("<tr>")
				for idx := 0; idx < len(headers); idx++ {
					cellText := ""
					if idx < len(cells) {
						cellText = cells[idx]
					}
					alignAttr := tableAlignAttr(alignments, idx)
					out.WriteString("<td")
					out.WriteString(alignAttr)
					out.WriteString(">")
					out.WriteString(renderInlineMarkdown(cellText, opts))
					out.WriteString("</td>")
				}
				out.WriteString("</tr>\n")
				i++
			}
			out.WriteString("</tbody>\n</table>\n")
			continue
		}

		// 7. Unordered / Task List (-, *, +)
		if itemText, isTask, checked, ok := parseUnorderedListItem(line); ok {
			out.WriteString("<ul class=\"rge-md-ul\">\n")
			out.WriteString(renderListItemHTML(itemText, isTask, checked, opts))
			i++
			for i < n {
				nextText, nextTask, nextChecked, nextOK := parseUnorderedListItem(lines[i])
				if !nextOK {
					break
				}
				out.WriteString(renderListItemHTML(nextText, nextTask, nextChecked, opts))
				i++
			}
			out.WriteString("</ul>\n")
			continue
		}

		// 8. Ordered List (1. ...)
		if itemText, ok := parseOrderedListItem(line); ok {
			out.WriteString("<ol class=\"rge-md-ol\">\n")
			out.WriteString("<li>")
			out.WriteString(renderInlineMarkdown(itemText, opts))
			out.WriteString("</li>\n")
			i++
			for i < n {
				nextText, nextOK := parseOrderedListItem(lines[i])
				if !nextOK {
					break
				}
				out.WriteString("<li>")
				out.WriteString(renderInlineMarkdown(nextText, opts))
				out.WriteString("</li>\n")
				i++
			}
			out.WriteString("</ol>\n")
			continue
		}

		// 9. Paragraph (coalesce consecutive non-block lines)
		var paraLines []string
		for i < n {
			l := lines[i]
			t := strings.TrimSpace(l)
			if t == "" || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") ||
				isHorizontalRule(t) || strings.HasPrefix(t, ">") {
				break
			}
			if _, _, ok := parseATXHeading(l); ok {
				break
			}
			if _, _, _, ok := parseUnorderedListItem(l); ok {
				break
			}
			if _, ok := parseOrderedListItem(l); ok {
				break
			}
			if i+1 < n && strings.Contains(l, "|") && isTableSeparatorLine(lines[i+1]) {
				break
			}
			paraLines = append(paraLines, t)
			i++
		}
		out.WriteString("<p class=\"rge-md-p\">")
		out.WriteString(renderInlineMarkdown(strings.Join(paraLines, "\n"), opts))
		out.WriteString("</p>\n")
	}

	return out.String()
}

func renderListItemHTML(text string, isTask, checked bool, opts MarkdownOptions) string {
	if !isTask {
		return "<li>" + renderInlineMarkdown(text, opts) + "</li>\n"
	}
	chkAttr := ""
	if checked {
		chkAttr = " checked"
	}
	return `<li class="rge-md-task-item"><input type="checkbox" disabled` + chkAttr + `> ` + renderInlineMarkdown(text, opts) + "</li>\n"
}

func isHorizontalRule(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	ch := rune(trimmed[0])
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for _, r := range trimmed {
		if r == ch {
			count++
		} else if r != ' ' {
			return false
		}
	}
	return count >= 3
}

func parseATXHeading(line string) (int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level < 1 || level > 6 {
		return 0, "", false
	}
	if level < len(trimmed) && trimmed[level] != ' ' && trimmed[level] != '\t' {
		return 0, "", false
	}
	rest := strings.TrimSpace(trimmed[level:])
	rest = strings.TrimRight(rest, "#")
	rest = strings.TrimSpace(rest)
	return level, rest, true
}

func slugifyHeading(text string) string {
	var sb strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
			lastDash = false
		} else if !lastDash && sb.Len() > 0 {
			sb.WriteByte('-')
			lastDash = true
		}
	}
	res := strings.Trim(sb.String(), "-")
	if res == "" {
		return "section"
	}
	return res
}

func parseUnorderedListItem(line string) (text string, isTask bool, checked bool, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 2 {
		return "", false, false, false
	}
	if (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && (trimmed[1] == ' ' || trimmed[1] == '\t') {
		body := strings.TrimSpace(trimmed[2:])
		if strings.HasPrefix(body, "[ ] ") || body == "[ ]" {
			return strings.TrimSpace(strings.TrimPrefix(body, "[ ]")), true, false, true
		}
		if strings.HasPrefix(body, "[x] ") || strings.HasPrefix(body, "[X] ") || body == "[x]" || body == "[X]" {
			return strings.TrimSpace(body[3:]), true, true, true
		}
		return body, false, false, true
	}
	return "", false, false, false
}

func parseOrderedListItem(line string) (string, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	i := 0
	for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(trimmed) || trimmed[i] != '.' || (trimmed[i+1] != ' ' && trimmed[i+1] != '\t') {
		return "", false
	}
	return strings.TrimSpace(trimmed[i+2:]), true
}

func isTableSeparatorLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.Contains(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return false
	}
	cells := splitTableCells(trimmed)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if c == "" {
			return false
		}
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if len(c) < 1 {
			return false
		}
		for _, r := range c {
			if r != '-' {
				return false
			}
		}
	}
	return true
}

func splitTableCells(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	parts := strings.Split(trimmed, "|")
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = strings.TrimSpace(p)
	}
	return out
}

func parseTableAlignments(line string, count int) []string {
	cells := splitTableCells(line)
	out := make([]string, count)
	for i := 0; i < count && i < len(cells); i++ {
		c := strings.TrimSpace(cells[i])
		left := strings.HasPrefix(c, ":")
		right := strings.HasSuffix(c, ":")
		switch {
		case left && right:
			out[i] = "center"
		case right:
			out[i] = "right"
		case left:
			out[i] = "left"
		default:
			out[i] = ""
		}
	}
	return out
}

func tableAlignAttr(alignments []string, idx int) string {
	if idx < 0 || idx >= len(alignments) || alignments[idx] == "" {
		return ""
	}
	return ` style="text-align:` + alignments[idx] + `"`
}

func sanitizeTokenIdent(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '+' {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// renderInlineMarkdown processes inline Markdown constructs with strict HTML escaping.
func renderInlineMarkdown(s string, opts MarkdownOptions) string {
	var out strings.Builder
	i := 0
	n := len(s)

	for i < n {
		// 1. Backslash escape
		if s[i] == '\\' && i+1 < n && strings.ContainsRune("\\`*_{}[]()#+-.!|~<>", rune(s[i+1])) {
			out.WriteString(html.EscapeString(string(s[i+1])))
			i += 2
			continue
		}

		// 2. Inline code span (`...`)
		if s[i] == '`' {
			end := strings.IndexByte(s[i+1:], '`')
			if end != -1 {
				codeContent := s[i+1 : i+1+end]
				out.WriteString(`<code class="rge-md-inline-code">`)
				out.WriteString(html.EscapeString(codeContent))
				out.WriteString(`</code>`)
				i += end + 2
				continue
			}
		}

		// 3. Image ![alt](url "title")
		if strings.HasPrefix(s[i:], "![") {
			if closeBracket := strings.IndexByte(s[i+2:], ']'); closeBracket != -1 {
				altText := s[i+2 : i+2+closeBracket]
				afterBracket := i + 2 + closeBracket + 1
				if afterBracket < n && s[afterBracket] == '(' {
					if closeParen := strings.IndexByte(s[afterBracket+1:], ')'); closeParen != -1 {
						rawTarget := strings.TrimSpace(s[afterBracket+1 : afterBracket+1+closeParen])
						urlPart, titlePart := splitLinkTarget(rawTarget)
						safeURL, ok := SanitizeURL(urlPart, true)
						if ok {
							out.WriteString(`<img class="rge-md-img" src="`)
							out.WriteString(html.EscapeString(safeURL))
							out.WriteString(`" alt="`)
							out.WriteString(html.EscapeString(altText))
							out.WriteString(`"`)
							if titlePart != "" {
								out.WriteString(` title="`)
								out.WriteString(html.EscapeString(titlePart))
								out.WriteString(`"`)
							}
							out.WriteString(`>`)
						} else {
							out.WriteString(`<span class="rge-md-unsafe-img">[Blocked Image: `)
							out.WriteString(html.EscapeString(altText))
							out.WriteString(`]</span>`)
						}
						i = afterBracket + 1 + closeParen + 1
						continue
					}
				}
			}
		}

		// 4. Link [label](url "title")
		if s[i] == '[' {
			if closeBracket := strings.IndexByte(s[i+1:], ']'); closeBracket != -1 {
				label := s[i+1 : i+1+closeBracket]
				afterBracket := i + 1 + closeBracket + 1
				if afterBracket < n && s[afterBracket] == '(' {
					if closeParen := strings.IndexByte(s[afterBracket+1:], ')'); closeParen != -1 {
						rawTarget := strings.TrimSpace(s[afterBracket+1 : afterBracket+1+closeParen])
						urlPart, titlePart := splitLinkTarget(rawTarget)
						safeURL, _ := SanitizeURL(urlPart, false)
						out.WriteString(`<a class="rge-md-link" href="`)
						out.WriteString(html.EscapeString(safeURL))
						out.WriteString(`" rel="noopener noreferrer"`)
						if titlePart != "" {
							out.WriteString(` title="`)
							out.WriteString(html.EscapeString(titlePart))
							out.WriteString(`"`)
						}
						out.WriteString(`>`)
						out.WriteString(renderInlineMarkdown(label, opts))
						out.WriteString(`</a>`)
						i = afterBracket + 1 + closeParen + 1
						continue
					}
				}
			}
		}

		// 5. Bold + Italic (***...***)
		if strings.HasPrefix(s[i:], "***") {
			if end := strings.Index(s[i+3:], "***"); end > 0 {
				out.WriteString("<strong><em>")
				out.WriteString(renderInlineMarkdown(s[i+3:i+3+end], opts))
				out.WriteString("</em></strong>")
				i += 6 + end
				continue
			}
		}

		// 6. Bold (**...** or __...__)
		if strings.HasPrefix(s[i:], "**") || strings.HasPrefix(s[i:], "__") {
			delim := s[i : i+2]
			if end := strings.Index(s[i+2:], delim); end > 0 {
				out.WriteString("<strong>")
				out.WriteString(renderInlineMarkdown(s[i+2:i+2+end], opts))
				out.WriteString("</strong>")
				i += 4 + end
				continue
			}
		}

		// 7. Strikethrough (~~...~~)
		if strings.HasPrefix(s[i:], "~~") {
			if end := strings.Index(s[i+2:], "~~"); end > 0 {
				out.WriteString("<del>")
				out.WriteString(renderInlineMarkdown(s[i+2:i+2+end], opts))
				out.WriteString("</del>")
				i += 4 + end
				continue
			}
		}

		// 8. Italic (*...* or _..._)
		if s[i] == '*' || s[i] == '_' {
			delim := s[i : i+1]
			if end := strings.Index(s[i+1:], delim); end > 0 && s[i+1] != ' ' {
				out.WriteString("<em>")
				out.WriteString(renderInlineMarkdown(s[i+1:i+1+end], opts))
				out.WriteString("</em>")
				i += 2 + end
				continue
			}
		}

		// 9. Autolink (https://... or http://...)
		if strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://") {
			end := i
			for end < n && !unicode.IsSpace(rune(s[end])) && !strings.ContainsRune("<>\"'()", rune(s[end])) {
				end++
			}
			// Trim trailing punctuation from autolinks
			for end > i && strings.ContainsRune(".,;:!?", rune(s[end-1])) {
				end--
			}
			rawURL := s[i:end]
			safeURL, ok := SanitizeURL(rawURL, false)
			if ok {
				escaped := html.EscapeString(safeURL)
				out.WriteString(`<a class="rge-md-link" href="`)
				out.WriteString(escaped)
				out.WriteString(`" rel="noopener noreferrer">`)
				out.WriteString(escaped)
				out.WriteString(`</a>`)
				i = end
				continue
			}
		}

		// 10. Optional safe inline HTML tag allowlist when AllowSafeInlineHTML is true
		if opts.AllowSafeInlineHTML && s[i] == '<' {
			if safeTag, consumed, ok := matchSafeInlineTag(s[i:]); ok {
				out.WriteString(safeTag)
				i += consumed
				continue
			}
		}

		// 11. Hard / soft line break inside paragraph
		if s[i] == '\n' {
			out.WriteString("<br>\n")
			i++
			continue
		}

		// 12. Escape standard characters
		switch s[i] {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '"':
			out.WriteString("&#34;")
		case '\'':
			out.WriteString("&#39;")
		default:
			out.WriteByte(s[i])
		}
		i++
	}

	return out.String()
}

func splitLinkTarget(raw string) (urlPart, titlePart string) {
	raw = strings.TrimSpace(raw)
	if idx := strings.IndexAny(raw, " \t"); idx != -1 {
		urlPart = strings.TrimSpace(raw[:idx])
		rest := strings.TrimSpace(raw[idx:])
		if len(rest) >= 2 && ((rest[0] == '"' && rest[len(rest)-1] == '"') || (rest[0] == '\'' && rest[len(rest)-1] == '\'')) {
			titlePart = rest[1 : len(rest)-1]
		}
		return urlPart, titlePart
	}
	return raw, ""
}

var allowedInlineHTMLTags = map[string]string{
	"<b>":        "<b>",
	"</b>":       "</b>",
	"<i>":        "<i>",
	"</i>":       "</i>",
	"<em>":       "<em>",
	"</em>":      "</em>",
	"<strong>":   "<strong>",
	"</strong>":  "</strong>",
	"<code>":     "<code>",
	"</code>":    "</code>",
	"<kbd>":      "<kbd>",
	"</kbd>":     "</kbd>",
	"<mark>":     "<mark>",
	"</mark>":    "</mark>",
	"<sub>":      "<sub>",
	"</sub>":     "</sub>",
	"<sup>":      "<sup>",
	"</sup>":     "</sup>",
	"<br>":       "<br>",
	"<br/>":      "<br>",
	"<br />":     "<br>",
}

func matchSafeInlineTag(s string) (string, int, bool) {
	end := strings.IndexByte(s, '>')
	if end == -1 || end > 16 {
		return "", 0, false
	}
	candidate := strings.ToLower(s[:end+1])
	if safe, ok := allowedInlineHTMLTags[candidate]; ok {
		return safe, end + 1, true
	}
	return "", 0, false
}
