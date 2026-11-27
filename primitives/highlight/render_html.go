package highlight

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"io"
	"strconv"
	"strings"
)

// RenderHTML tokenizes source and writes semantic, accessible, strictly escaped HTML to w.
//
// Writer Safety Contract:
//
// RenderHTML buffers and validates the complete HTML fragment against Limits.MaxOutputBytes
// before writing to w. Consequently:
//   - If tokenization, validation, or output-size limits fail, zero bytes are written to w.
//   - If w.Write fails partway through, RenderHTML returns the underlying write error immediately
//     and never emits a second fallback block after partial markup.
func (h *Highlighter) RenderHTML(ctx context.Context, w io.Writer, source string, opts Options) error {
	if w == nil {
		return fmt.Errorf("highlight: nil io.Writer")
	}
	htmlStr, err := h.HighlightString(ctx, source, opts)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, htmlStr)
	return err
}

// Highlight tokenizes source and returns a trusted html/template.HTML block fragment.
// The returned value is safe for direct inclusion in html/template because every source byte,
// attribute, title, filename, and language label is strictly escaped by the controlled renderer.
func (h *Highlighter) Highlight(ctx context.Context, source string, opts Options) (template.HTML, error) {
	s, err := h.HighlightString(ctx, source, opts)
	if err != nil {
		return "", err
	}
	return template.HTML(s), nil
}

// HighlightString tokenizes source and returns the rendered HTML block as a string.
func (h *Highlighter) HighlightString(ctx context.Context, source string, opts Options) (string, error) {
	res, err := h.Tokenize(ctx, source, opts)
	if err != nil {
		return "", err
	}
	return h.RenderTokenizeResult(ctx, res, opts)
}

// HighlightInline renders an inline <code class="rg-code-inline ...">...</code> fragment
// suitable for prose documentation sentences.
func (h *Highlighter) HighlightInline(ctx context.Context, source, language string) (template.HTML, error) {
	opts := Options{
		Language: language,
	}
	res, err := h.Tokenize(ctx, source, opts)
	if err != nil {
		return "", err
	}
	limits := h.limits
	if opts.Limits != (Limits{}) {
		limits = opts.Limits.withDefaults()
	}

	var buf bytes.Buffer
	buf.Grow(len(res.NormalizedSource) + 96)
	buf.WriteString(`<code class="rg-code-inline" data-language="`)
	writeEscapedAttr(&buf, res.Language)
	buf.WriteString(`">`)
	for _, tok := range res.Tokens {
		writeTokenSpan(&buf, tok.Kind, tok.Value)
		if buf.Len() > limits.MaxOutputBytes {
			return "", fmt.Errorf("%w: inline output exceeded %d bytes", ErrOutputLimitExceeded, limits.MaxOutputBytes)
		}
	}
	buf.WriteString(`</code>`)
	if buf.Len() > limits.MaxOutputBytes {
		return "", fmt.Errorf("%w: inline output exceeded %d bytes", ErrOutputLimitExceeded, limits.MaxOutputBytes)
	}
	return template.HTML(buf.String()), nil
}

// RenderTokenizeResult renders a previously computed TokenizeResult into a semantic HTML block.
// It re-validates the token stream before rendering so caller-constructed or modified token slices
// cannot bypass escaping or span invariants.
func (h *Highlighter) RenderTokenizeResult(ctx context.Context, res *TokenizeResult, opts Options) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if res == nil {
		return "", fmt.Errorf("highlight: nil TokenizeResult")
	}

	limits := h.limits
	if opts.Limits != (Limits{}) {
		limits = opts.Limits.withDefaults()
	}

	// Re-validate token stream integrity even if caller passed a custom TokenizeResult.
	if len(res.NormalizedSource) > 0 {
		if _, _, err := populateTokenCoordinates(res.NormalizedSource, res.Tokens, res.Language, limits); err != nil {
			return "", err
		}
	}

	hlRanges := opts.HighlightLines
	if len(hlRanges) == 0 && strings.TrimSpace(opts.HighlightLinesSpec) != "" {
		parsed, err := ParseLineRanges(opts.HighlightLinesSpec)
		if err != nil {
			return "", err
		}
		hlRanges = parsed
	}

	startLine := opts.StartLine
	if startLine < 1 {
		startLine = 1
	}

	theme := NormalizeTheme(opts.Theme)
	langName := res.Language
	if langName == "" {
		langName = "text"
	}
	displayName := strings.ToUpper(langName)
	if spec, ok := h.registry.Resolve(langName); ok && spec.DisplayName != "" {
		displayName = spec.DisplayName
	}

	blockID := sanitizeID(opts.BlockID)
	showHeader := opts.ShowHeader || opts.Title != "" || opts.Filename != "" || opts.ShowCopyButton

	var buf bytes.Buffer
	buf.Grow(len(res.NormalizedSource)*2 + 512)

	// Outer container <figure class="rg-code ...">
	buf.WriteString(`<figure class="rg-code`)
	if opts.WrapLines {
		buf.WriteString(` rg-code--wrap`)
	}
	if opts.WithLineNumbers {
		buf.WriteString(` rg-code--line-numbers`)
	}
	buf.WriteString(`" data-rg-code="true" data-language="`)
	writeEscapedAttr(&buf, langName)
	buf.WriteString(`" data-theme="`)
	writeEscapedAttr(&buf, string(theme))
	buf.WriteString(`"`)
	if res.FallbackUsed {
		buf.WriteString(` data-fallback="plain-text"`)
	}
	if res.Detection.Uncertain {
		buf.WriteString(` data-detection-uncertain="true"`)
	}
	if blockID != "" {
		buf.WriteString(` id="`)
		writeEscapedAttr(&buf, blockID)
		buf.WriteString(`"`)
	}
	buf.WriteString(`>`)

	// Optional Header Bar
	if showHeader {
		buf.WriteString(`<figcaption class="rg-code__header">`)
		buf.WriteString(`<div class="rg-code__meta">`)
		buf.WriteString(`<span class="rg-code__badge" data-language-badge="`)
		writeEscapedAttr(&buf, langName)
		buf.WriteString(`">`)
		writeEscapedText(&buf, displayName)
		buf.WriteString(`</span>`)

		headerLabel := strings.TrimSpace(opts.Title)
		if headerLabel == "" {
			headerLabel = strings.TrimSpace(opts.Filename)
		}
		if headerLabel != "" {
			buf.WriteString(`<span class="rg-code__title">`)
			writeEscapedText(&buf, headerLabel)
			buf.WriteString(`</span>`)
		}
		buf.WriteString(`</div>`)

		if opts.ShowCopyButton {
			buf.WriteString(`<div class="rg-code__actions">`)
			buf.WriteString(`<button type="button" class="rg-code__copy" data-rg-copy="true" aria-label="Copy `)
			writeEscapedAttr(&buf, displayName)
			buf.WriteString(` code to clipboard">`)
			buf.WriteString(`<svg class="rg-code__icon" aria-hidden="true" focusable="false" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5"><rect x="5" y="5" width="9" height="9" rx="1.5"/><path d="M3 11V3a1 1 0 0 1 1-1h8"/></svg>`)
			buf.WriteString(`<span class="rg-code__copy-label">Copy</span>`)
			buf.WriteString(`</button>`)
			buf.WriteString(`<span class="rg-code__status" role="status" aria-live="polite"></span>`)
			buf.WriteString(`</div>`)
		}
		buf.WriteString(`</figcaption>`)
	}

	// Scrollable <pre><code> region
	buf.WriteString(`<pre class="rg-code__pre" tabindex="0"><code class="rg-code__body language-`)
	writeEscapedAttr(&buf, langName)
	buf.WriteString(`">`)

	useLineStructure := opts.WithLineNumbers || len(hlRanges) > 0 || blockID != ""
	if !useLineStructure {
		for _, tok := range res.Tokens {
			writeTokenSpan(&buf, tok.Kind, tok.Value)
			if buf.Len() > limits.MaxOutputBytes {
				return "", fmt.Errorf("%w: output exceeded %d bytes", ErrOutputLimitExceeded, limits.MaxOutputBytes)
			}
		}
	} else {
		lines := splitTokensByLine(res.NormalizedSource, res.Tokens)
		for idx, lineTokens := range lines {
			lineNum := startLine + idx
			isHighlighted := isLineHighlighted(lineNum, hlRanges)

			buf.WriteString(`<span class="rg-code__line`)
			if isHighlighted {
				buf.WriteString(` rg-code__line--highlighted`)
			}
			buf.WriteString(`" data-line="`)
			buf.WriteString(strconv.Itoa(lineNum))
			buf.WriteString(`"`)
			if blockID != "" {
				buf.WriteString(` id="`)
				writeEscapedAttr(&buf, blockID)
				buf.WriteString(`-L`)
				buf.WriteString(strconv.Itoa(lineNum))
				buf.WriteString(`"`)
			}
			buf.WriteString(`>`)

			if opts.WithLineNumbers {
				// Line number is rendered via CSS ::before content: attr(data-line-number)
				// so DOM textContent and native copy-paste never include line number digits!
				buf.WriteString(`<span class="rg-code__ln" aria-hidden="true" data-line-number="`)
				buf.WriteString(strconv.Itoa(lineNum))
				buf.WriteString(`"></span>`)
			}

			buf.WriteString(`<span class="rg-code__lc">`)
			for _, seg := range lineTokens {
				writeTokenSpan(&buf, seg.kind, seg.text)
			}
			// Preserve newline inside the line container for multi-line copy fidelity
			if idx < len(lines)-1 {
				buf.WriteByte('\n')
			}
			buf.WriteString(`</span></span>`)

			if buf.Len() > limits.MaxOutputBytes {
				return "", fmt.Errorf("%w: output exceeded %d bytes", ErrOutputLimitExceeded, limits.MaxOutputBytes)
			}
		}
	}

	buf.WriteString(`</code></pre></figure>`)
	if buf.Len() > limits.MaxOutputBytes {
		return "", fmt.Errorf("%w: output exceeded %d bytes", ErrOutputLimitExceeded, limits.MaxOutputBytes)
	}
	return buf.String(), nil
}

type lineSegment struct {
	kind TokenKind
	text string
}

// splitTokensByLine splits a token stream across '\n' boundaries into per-line slices.
func splitTokensByLine(source string, tokens []Token) [][]lineSegment {
	if len(source) == 0 {
		return [][]lineSegment{{}}
	}
	lines := make([][]lineSegment, 1)
	curLine := 0

	for _, tok := range tokens {
		val := tok.Value
		for {
			nl := strings.IndexByte(val, '\n')
			if nl < 0 {
				if len(val) > 0 {
					lines[curLine] = append(lines[curLine], lineSegment{kind: tok.Kind, text: val})
				}
				break
			}
			before := val[:nl]
			if len(before) > 0 {
				lines[curLine] = append(lines[curLine], lineSegment{kind: tok.Kind, text: before})
			}
			lines = append(lines, nil)
			curLine++
			val = val[nl+1:]
		}
	}
	return lines
}

func isLineHighlighted(line int, ranges []LineRange) bool {
	for _, r := range ranges {
		if r.Contains(line) {
			return true
		}
	}
	return false
}

func writeTokenSpan(buf *bytes.Buffer, kind TokenKind, text string) {
	if len(text) == 0 {
		return
	}
	cls := kind.CSSClass()
	if cls == "" {
		writeEscapedText(buf, text)
		return
	}
	buf.WriteString(`<span class="`)
	buf.WriteString(cls)
	buf.WriteString(`">`)
	writeEscapedText(buf, text)
	buf.WriteString(`</span>`)
}

// writeEscapedText escapes HTML text nodes strictly, including '<', '>', '&', '"', and '\''.
func writeEscapedText(buf *bytes.Buffer, s string) {
	last := 0
	for i := 0; i < len(s); i++ {
		var esc string
		switch s[i] {
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '"':
			esc = "&quot;"
		case '\'':
			esc = "&#39;"
		default:
			continue
		}
		if i > last {
			buf.WriteString(s[last:i])
		}
		buf.WriteString(esc)
		last = i + 1
	}
	if last < len(s) {
		buf.WriteString(s[last:])
	}
}

// writeEscapedAttr escapes HTML attribute values strictly, including control characters.
func writeEscapedAttr(buf *bytes.Buffer, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		case '"':
			buf.WriteString("&quot;")
		case '\'':
			buf.WriteString("&#39;")
		case '`':
			buf.WriteString("&#96;")
		case '\n':
			buf.WriteString("&#10;")
		case '\r':
			buf.WriteString("&#13;")
		case '\t':
			buf.WriteString("&#9;")
		default:
			if c < 0x20 {
				continue
			}
			buf.WriteByte(c)
		}
	}
}

func sanitizeID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(id))
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// Package-level convenience rendering functions using the default Highlighter.

// RenderHTML renders source as a highlighted HTML block to w using the default Highlighter.
func RenderHTML(ctx context.Context, w io.Writer, source string, opts Options) error {
	return defaultHighlighter().RenderHTML(ctx, w, source, opts)
}

// Highlight renders source as a trusted html/template.HTML block using the default Highlighter.
func Highlight(ctx context.Context, source string, opts Options) (template.HTML, error) {
	return defaultHighlighter().Highlight(ctx, source, opts)
}

// HighlightString renders source as a highlighted HTML string using the default Highlighter.
func HighlightString(ctx context.Context, source string, opts Options) (string, error) {
	return defaultHighlighter().HighlightString(ctx, source, opts)
}

// HighlightInline renders source as an inline <code> fragment using the default Highlighter.
func HighlightInline(ctx context.Context, source, language string) (template.HTML, error) {
	return defaultHighlighter().HighlightInline(ctx, source, language)
}
