package highlight

import (
	"html"
	"strings"
	"unicode/utf16"
)

// IsomorphicTokenSchemaVersion matches CODE_HIGHLIGHTER_TOKEN_SCHEMA = 2 in
// frontend/highlighter/core/HighlighterRuntime.js.
const IsomorphicTokenSchemaVersion = 2

// IsomorphicToken is a single token conforming to frontend/highlighter/core/TokenContract.js
// (`validateTokenResult` and `enrichTokenPositions`).
type IsomorphicToken struct {
	Type     string `json:"type"`
	Value    string `json:"value"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Language string `json:"language,omitempty"`
}

// IsomorphicTokenEnvelope wraps a source-conserving token stream exported for
// frontend/highlighter/core/HighlighterRuntime.js and <docs-code>.
type IsomorphicTokenEnvelope struct {
	TokenSchema int               `json:"tokenSchema"`
	Language    string            `json:"language"`
	Source      string            `json:"source"`
	SourceBytes int               `json:"sourceBytes"`
	LineCount   int               `json:"lineCount"`
	Tokens      []IsomorphicToken `json:"tokens"`
}

// MapKindToFrontendType maps a Go TokenKind (which may contain dots such as "keyword.declaration")
// to the CSS/theme token type taxonomy used by frontend/highlighter/engine.js and TokenContract.js
// (`TOKEN_TYPE = /^[a-z][a-z0-9_-]{0,63}$/i`).
func MapKindToFrontendType(k TokenKind) string {
	switch k {
	case TokenKeyword, TokenKeywordDeclaration:
		return "keyword"
	case TokenKeywordType, TokenType, TokenBuiltin:
		return "class"
	case TokenKeywordConstant:
		return "constant"
	case TokenFunction:
		return "func"
	case TokenString, TokenStringEscape:
		return "string"
	case TokenNumber:
		return "number"
	case TokenComment:
		return "comment"
	case TokenOperator:
		return "operator"
	case TokenPunctuation:
		return "punctuation"
	case TokenTag:
		return "tag"
	case TokenAttribute:
		return "attr"
	case TokenProperty, TokenSelector:
		return "property"
	case TokenVariable, TokenIdentifier:
		return "variable"
	case TokenDirective:
		return "directive"
	case TokenTemplate:
		return "echo"
	default:
		return "text"
	}
}

// ExportIsomorphicTokens converts a Go TokenizeResult into an IsomorphicTokenEnvelope
// with UTF-16 code-unit offsets (`Start`, `End`) and 1-based line/column positions
// 100% compatible with `validateTokenResult` and `enrichTokenPositions` in TokenContract.js.
func (r TokenizeResult) ExportIsomorphicTokens() IsomorphicTokenEnvelope {
	tokens := make([]IsomorphicToken, 0, len(r.Tokens))
	utf16Offset := 0
	line := 1
	col := 1

	for _, t := range r.Tokens {
		if t.Value == "" {
			continue
		}
		feType := MapKindToFrontendType(t.Kind)
		u16Len := utf16StringLen(t.Value)
		tok := IsomorphicToken{
			Type:     feType,
			Value:    t.Value,
			Start:    utf16Offset,
			End:      utf16Offset + u16Len,
			Line:     line,
			Column:   col,
			Language: t.Language,
		}
		tokens = append(tokens, tok)

		for i := 0; i < len(t.Value); i++ {
			if t.Value[i] == '\n' {
				line++
				col = 1
			} else {
				col++
			}
		}
		utf16Offset += u16Len
	}

	return IsomorphicTokenEnvelope{
		TokenSchema: IsomorphicTokenSchemaVersion,
		Language:    r.Language,
		Source:      r.NormalizedSource,
		SourceBytes: len(r.NormalizedSource),
		LineCount:   r.LineCount,
		Tokens:      tokens,
	}
}

func utf16StringLen(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// DocsCodeOptions configures a <docs-code> Web Component element rendered by Go.
type DocsCodeOptions struct {
	Language       string
	Theme          string
	Title          string
	Filename       string
	HighlightLines string
	LineNumbers    bool
	Wrap           bool
}

// RenderDocsCodeElement renders a <docs-code> Web Component markup block compatible with
// frontend/components/DocsCode.js.
func RenderDocsCodeElement(source string, opts DocsCodeOptions) string {
	lang := strings.TrimSpace(opts.Language)
	if lang == "" {
		lang = "go"
	}
	theme := strings.TrimSpace(opts.Theme)
	if theme == "" {
		theme = "vs-modern"
	}

	var b strings.Builder
	b.WriteString(`<docs-code lang="`)
	b.WriteString(html.EscapeString(lang))
	b.WriteString(`" theme="`)
	b.WriteString(html.EscapeString(theme))
	b.WriteString(`"`)
	if opts.Title != "" {
		b.WriteString(` title="`)
		b.WriteString(html.EscapeString(opts.Title))
		b.WriteString(`"`)
	}
	if opts.Filename != "" {
		b.WriteString(` filename="`)
		b.WriteString(html.EscapeString(opts.Filename))
		b.WriteString(`"`)
	}
	if opts.HighlightLines != "" {
		b.WriteString(` highlight-lines="`)
		b.WriteString(html.EscapeString(opts.HighlightLines))
		b.WriteString(`"`)
	}
	if opts.LineNumbers {
		b.WriteString(` line-numbers="true"`)
	}
	if opts.Wrap {
		b.WriteString(` wrap="true"`)
	}
	b.WriteString(`><pre><code>`)
	b.WriteString(html.EscapeString(source))
	b.WriteString(`</code></pre></docs-code>`)
	return b.String()
}
