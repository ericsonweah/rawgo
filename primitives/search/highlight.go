package search

import (
	"html"
	"strings"
	"unicode/utf8"
)

// HighlightSnippet generates an XSS-safe HTML snippet from text, escaping all raw document text
// via html.EscapeString and wrapping matched analyzed token spans in literal `<mark>` and `</mark>`.
func HighlightSnippet(text string, matchedTerms map[string]struct{}, prefixes []string, analyzer *Analyzer, maxWindowBytes int) string {
	if text == "" {
		return ""
	}
	if maxWindowBytes <= 0 {
		maxWindowBytes = 240
	}
	if analyzer == nil {
		analyzer = NewAnalyzer(DefaultAnalyzerConfig())
	}

	tokens := analyzer.AnalyzeKeepStopWords(text)
	type byteSpan struct {
		start int
		end   int
	}
	var hits []byteSpan
	for _, tok := range tokens {
		isHit := false
		if _, ok := matchedTerms[tok.Term]; ok {
			isHit = true
		}
		if !isHit && len(prefixes) > 0 {
			rawFold := strings.ToLower(tok.Original)
			if analyzer.cfg.ASCIIFold {
				rawFold = FoldASCII(rawFold)
			}
			for _, pfx := range prefixes {
				if pfx != "" && (strings.HasPrefix(rawFold, pfx) || strings.HasPrefix(tok.Term, pfx)) {
					isHit = true
					break
				}
			}
		}
		if isHit {
			hits = append(hits, byteSpan{start: tok.StartByte, end: tok.EndByte})
		}
	}

	if len(hits) == 0 {
		win := clampUTF8Slice(text, 0, min(len(text), maxWindowBytes))
		escaped := html.EscapeString(win)
		if len(win) < len(text) {
			escaped += "…"
		}
		return escaped
	}

	// Center window around the first matched token.
	first := hits[0]
	winStart := max(0, first.start-maxWindowBytes/3)
	for winStart > 0 && !utf8.RuneStart(text[winStart]) {
		winStart--
	}
	winEnd := min(len(text), winStart+maxWindowBytes)
	for winEnd < len(text) && !utf8.RuneStart(text[winEnd]) {
		winEnd++
	}
	if first.end > winEnd {
		winEnd = first.end
	}

	var b strings.Builder
	if winStart > 0 {
		b.WriteString("…")
	}
	cursor := winStart
	for _, sp := range hits {
		if sp.end <= winStart || sp.start >= winEnd {
			continue
		}
		s := max(sp.start, cursor)
		e := min(sp.end, winEnd)
		if s > cursor {
			b.WriteString(html.EscapeString(text[cursor:s]))
		}
		if e > s {
			b.WriteString("<mark>")
			b.WriteString(html.EscapeString(text[s:e]))
			b.WriteString("</mark>")
			cursor = e
		}
	}
	if cursor < winEnd {
		b.WriteString(html.EscapeString(text[cursor:winEnd]))
	}
	if winEnd < len(text) {
		b.WriteString("…")
	}
	return b.String()
}

func clampUTF8Slice(s string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(s) {
		end = len(s)
	}
	for start < end && !utf8.RuneStart(s[start]) {
		start++
	}
	for end > start && end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[start:end]
}
