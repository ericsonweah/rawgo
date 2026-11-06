package highlight

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Version is the semantic version of the rawgo-code-highlighter primitive.
const Version = "v0.1.0"

// Sentinel errors returned by tokenization, validation, and rendering operations.
var (
	// ErrInputTooLarge indicates that the source byte length exceeded Limits.MaxInputBytes.
	ErrInputTooLarge = errors.New("highlight: input exceeds maximum allowed byte length")
	// ErrLineTooLong indicates that a single line exceeded Limits.MaxLineBytes.
	ErrLineTooLong = errors.New("highlight: single line exceeds maximum allowed byte length")
	// ErrTokenLimitExceeded indicates that tokenization exceeded Limits.MaxTokens.
	ErrTokenLimitExceeded = errors.New("highlight: token count exceeds maximum allowed limit")
	// ErrNestingLimitExceeded indicates that embedded/interpolated lexical nesting exceeded Limits.MaxNestingDepth.
	ErrNestingLimitExceeded = errors.New("highlight: lexical nesting depth exceeds maximum allowed limit")
	// ErrOutputLimitExceeded indicates that rendered HTML exceeded Limits.MaxOutputBytes.
	ErrOutputLimitExceeded = errors.New("highlight: rendered HTML output exceeds maximum allowed byte length")
	// ErrInvalidUTF8 indicates that the source contains invalid UTF-8 sequences when InvalidUTF8Policy is UTF8Reject.
	ErrInvalidUTF8 = errors.New("highlight: source contains invalid UTF-8 byte sequence")
	// ErrInvalidTokenStream indicates that a custom or internal tokenizer produced non-contiguous, overlapping, or out-of-bounds spans.
	ErrInvalidTokenStream = errors.New("highlight: token stream spans do not form a contiguous partition of source")
	// ErrUnknownLanguage indicates that a language identifier is not registered and FallbackToPlainText is false.
	ErrUnknownLanguage = errors.New("highlight: unknown language")
	// ErrInvalidExtension indicates an invalid custom LanguageSpec or LanguageTokenizer registration.
	ErrInvalidExtension = errors.New("highlight: invalid language extension registration")
)

// TokenKind classifies a lexical token within the stable RawGo token taxonomy.
type TokenKind string

const (
	TokenText               TokenKind = "text"
	TokenWhitespace         TokenKind = "whitespace"
	TokenKeyword            TokenKind = "keyword"
	TokenKeywordDeclaration TokenKind = "keyword.declaration"
	TokenKeywordType        TokenKind = "keyword.type"
	TokenKeywordConstant    TokenKind = "keyword.constant"
	TokenIdentifier         TokenKind = "identifier"
	TokenFunction           TokenKind = "function"
	TokenType               TokenKind = "type"
	TokenBuiltin            TokenKind = "builtin"
	TokenString             TokenKind = "string"
	TokenStringEscape       TokenKind = "string.escape"
	TokenNumber             TokenKind = "number"
	TokenComment            TokenKind = "comment"
	TokenOperator           TokenKind = "operator"
	TokenPunctuation        TokenKind = "punctuation"
	TokenTag                TokenKind = "tag"
	TokenAttribute          TokenKind = "attribute"
	TokenProperty           TokenKind = "property"
	TokenSelector           TokenKind = "selector"
	TokenVariable           TokenKind = "variable"
	TokenDirective          TokenKind = "directive"
	TokenTemplate           TokenKind = "template"
	TokenError              TokenKind = "error"
)

// AllTokenKinds returns the complete set of supported standard token kinds.
func AllTokenKinds() []TokenKind {
	return []TokenKind{
		TokenText,
		TokenWhitespace,
		TokenKeyword,
		TokenKeywordDeclaration,
		TokenKeywordType,
		TokenKeywordConstant,
		TokenIdentifier,
		TokenFunction,
		TokenType,
		TokenBuiltin,
		TokenString,
		TokenStringEscape,
		TokenNumber,
		TokenComment,
		TokenOperator,
		TokenPunctuation,
		TokenTag,
		TokenAttribute,
		TokenProperty,
		TokenSelector,
		TokenVariable,
		TokenDirective,
		TokenTemplate,
		TokenError,
	}
}

// IsValid reports whether k is one of the recognized standard TokenKind values.
func (k TokenKind) IsValid() bool {
	switch k {
	case TokenText, TokenWhitespace,
		TokenKeyword, TokenKeywordDeclaration, TokenKeywordType, TokenKeywordConstant,
		TokenIdentifier, TokenFunction, TokenType, TokenBuiltin,
		TokenString, TokenStringEscape, TokenNumber, TokenComment,
		TokenOperator, TokenPunctuation,
		TokenTag, TokenAttribute, TokenProperty, TokenSelector,
		TokenVariable, TokenDirective, TokenTemplate, TokenError:
		return true
	default:
		return false
	}
}

// CSSClass returns the deterministic, scoped CSS class name for a TokenKind.
// Plain text and whitespace return an empty string because they require no wrapping <span>.
func (k TokenKind) CSSClass() string {
	switch k {
	case TokenText, TokenWhitespace:
		return ""
	case TokenKeyword:
		return "rg-hl-kw"
	case TokenKeywordDeclaration:
		return "rg-hl-kwd"
	case TokenKeywordType:
		return "rg-hl-kwt"
	case TokenKeywordConstant:
		return "rg-hl-kwc"
	case TokenIdentifier:
		return "rg-hl-id"
	case TokenFunction:
		return "rg-hl-fn"
	case TokenType:
		return "rg-hl-ty"
	case TokenBuiltin:
		return "rg-hl-bi"
	case TokenString:
		return "rg-hl-str"
	case TokenStringEscape:
		return "rg-hl-esc"
	case TokenNumber:
		return "rg-hl-num"
	case TokenComment:
		return "rg-hl-com"
	case TokenOperator:
		return "rg-hl-op"
	case TokenPunctuation:
		return "rg-hl-punc"
	case TokenTag:
		return "rg-hl-tag"
	case TokenAttribute:
		return "rg-hl-attr"
	case TokenProperty:
		return "rg-hl-prop"
	case TokenSelector:
		return "rg-hl-sel"
	case TokenVariable:
		return "rg-hl-var"
	case TokenDirective:
		return "rg-hl-dir"
	case TokenTemplate:
		return "rg-hl-tpl"
	case TokenError:
		return "rg-hl-err"
	default:
		return ""
	}
}

// Token represents a contiguous lexical slice of source code.
//
// Offset units:
//   - StartByte and EndByte are 0-based UTF-8 byte offsets into TokenizeResult.NormalizedSource
//     such that Value == NormalizedSource[StartByte:EndByte].
//   - StartLine and EndLine are 1-based line numbers.
//   - StartCol and EndCol are 1-based UTF-8 rune column indices within their respective lines.
type Token struct {
	Kind      TokenKind `json:"kind"`
	Value     string    `json:"value"`
	Language  string    `json:"language,omitempty"`
	StartByte int       `json:"start_byte"`
	EndByte   int       `json:"end_byte"`
	StartLine int       `json:"start_line"`
	StartCol  int       `json:"start_col"`
	EndLine   int       `json:"end_line"`
	EndCol    int       `json:"end_col"`
}

// TokenizeResult contains the structured output of a lexical tokenization pass.
type TokenizeResult struct {
	// Language is the canonical language identifier used for tokenization (e.g., "go", "html", "text").
	Language string `json:"language"`
	// RequestedLanguage is the original language string supplied by the caller.
	RequestedLanguage string `json:"requested_language,omitempty"`
	// Detection holds metadata when filename or content detection was used.
	Detection DetectionResult `json:"detection"`
	// NormalizedSource is the exact UTF-8 source string partitioned by Tokens.
	NormalizedSource string `json:"normalized_source"`
	// InvalidUTF8Replaced reports whether invalid UTF-8 bytes were replaced with U+FFFD.
	InvalidUTF8Replaced bool `json:"invalid_utf8_replaced"`
	// FallbackUsed reports whether the tokenizer fell back to plain text due to an unknown language.
	FallbackUsed bool `json:"fallback_used"`
	// LineCount is the number of visual lines in NormalizedSource (at least 1).
	LineCount int `json:"line_count"`
	// Tokens is the contiguous, non-overlapping sequence of tokens covering NormalizedSource.
	Tokens []Token `json:"tokens"`
}

// InvalidUTF8Policy controls how invalid UTF-8 byte sequences in input source are handled.
type InvalidUTF8Policy int

const (
	// UTF8Replace replaces invalid UTF-8 byte sequences with the Unicode replacement rune (U+FFFD)
	// and marks TokenizeResult.InvalidUTF8Replaced = true. This is the default safe policy.
	UTF8Replace InvalidUTF8Policy = iota
	// UTF8Reject causes Tokenize or RenderHTML to return ErrInvalidUTF8 when input is not valid UTF-8.
	UTF8Reject
)

// Limits defines explicit resource bounds for tokenization, detection, and rendering.
type Limits struct {
	// MaxInputBytes is the maximum source length in bytes (default: 1 MiB).
	MaxInputBytes int
	// MaxLineBytes is the maximum single line length in bytes (default: 64 KiB).
	MaxLineBytes int
	// MaxTokens is the maximum number of lexical tokens emitted for a single input (default: 200,000).
	MaxTokens int
	// MaxNestingDepth is the maximum embedded/template recursion depth (default: 16).
	MaxNestingDepth int
	// MaxOutputBytes is the maximum rendered HTML size in bytes (default: 8 MiB).
	MaxOutputBytes int
	// MaxDetectBytes is the maximum prefix bytes inspected during heuristic language detection (default: 8 KiB).
	MaxDetectBytes int
}

// DefaultLimits returns conservative, production-safe resource limits suitable for server requests.
func DefaultLimits() Limits {
	return Limits{
		MaxInputBytes:   1 << 20, // 1 MiB
		MaxLineBytes:    64 << 10, // 64 KiB
		MaxTokens:       200_000,
		MaxNestingDepth: 16,
		MaxOutputBytes:  8 << 20, // 8 MiB
		MaxDetectBytes:  8 << 10, // 8 KiB
	}
}

func (l Limits) withDefaults() Limits {
	def := DefaultLimits()
	if l.MaxInputBytes <= 0 {
		l.MaxInputBytes = def.MaxInputBytes
	}
	if l.MaxLineBytes <= 0 {
		l.MaxLineBytes = def.MaxLineBytes
	}
	if l.MaxTokens <= 0 {
		l.MaxTokens = def.MaxTokens
	}
	if l.MaxNestingDepth <= 0 {
		l.MaxNestingDepth = def.MaxNestingDepth
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = def.MaxOutputBytes
	}
	if l.MaxDetectBytes <= 0 {
		l.MaxDetectBytes = def.MaxDetectBytes
	}
	return l
}

// Theme identifies the color scheme mode for rendered code blocks.
type Theme string

const (
	// ThemeAuto adapts automatically to light/dark preferences using CSS light-dark() and prefers-color-scheme.
	ThemeAuto Theme = "auto"
	// ThemeLight forces the built-in high-contrast light palette (rawgo-light).
	ThemeLight Theme = "light"
	// ThemeDark forces the built-in high-contrast dark palette (rawgo-dark).
	ThemeDark Theme = "dark"
)

// NormalizeTheme returns a valid Theme value, defaulting to ThemeAuto.
func NormalizeTheme(t Theme) Theme {
	switch strings.ToLower(strings.TrimSpace(string(t))) {
	case "light", "rawgo-light":
		return ThemeLight
	case "dark", "rawgo-dark":
		return ThemeDark
	default:
		return ThemeAuto
	}
}

// LineRange represents an inclusive 1-based range of line numbers [Start, End].
type LineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Contains reports whether 1-based line number n falls within the range.
func (r LineRange) Contains(line int) bool {
	return line >= r.Start && line <= r.End
}

// ParseLineRanges parses a human-friendly line specification such as "2, 4-6, 10"
// into normalized, sorted, 1-based inclusive LineRange values.
func ParseLineRanges(spec string) ([]LineRange, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	parts := strings.Split(spec, ",")
	ranges := make([]LineRange, 0, len(parts))
	for _, rawPart := range parts {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		if dashIdx := strings.IndexByte(part, '-'); dashIdx >= 0 {
			startStr := strings.TrimSpace(part[:dashIdx])
			endStr := strings.TrimSpace(part[dashIdx+1:])
			start, err1 := strconv.Atoi(startStr)
			end, err2 := strconv.Atoi(endStr)
			if err1 != nil || err2 != nil || start < 1 || end < start {
				return nil, fmt.Errorf("highlight: invalid line range %q", part)
			}
			ranges = append(ranges, LineRange{Start: start, End: end})
		} else {
			line, err := strconv.Atoi(part)
			if err != nil || line < 1 {
				return nil, fmt.Errorf("highlight: invalid line number %q", part)
			}
			ranges = append(ranges, LineRange{Start: line, End: line})
		}
	}
	return ranges, nil
}

// Options configures tokenization and HTML presentation for a code snippet.
type Options struct {
	// Language is the explicit language identifier or alias (e.g., "go", "html", "js", "sql").
	Language string
	// Filename is an optional filename or path (e.g., "cmd/server/main.go", "Dockerfile")
	// used for filename-based detection and optional header presentation.
	Filename string
	// Title is an optional human-readable header title displayed above the code block.
	Title string
	// AllowContentDetection enables bounded heuristic content inspection when Language and Filename
	// do not resolve a known language. When false (default), unresolved inputs fall back to plain text.
	AllowContentDetection bool
	// StrictLanguage causes unknown languages to return ErrUnknownLanguage instead of falling back to plain text.
	StrictLanguage bool
	// InvalidUTF8Policy controls whether invalid UTF-8 sequences are replaced with U+FFFD (default) or rejected.
	InvalidUTF8Policy InvalidUTF8Policy
	// Theme selects ThemeAuto (default), ThemeLight, or ThemeDark.
	Theme Theme
	// WithLineNumbers enables 1-based line numbers in rendered HTML block output.
	WithLineNumbers bool
	// StartLine sets the starting line number for display and HighlightLines matching (default: 1).
	StartLine int
	// HighlightLines specifies 1-based line ranges to visually emphasize (e.g. via ParseLineRanges("2,5-7")).
	HighlightLines []LineRange
	// HighlightLinesSpec is an optional string shorthand (e.g. "2,5-7") parsed automatically if HighlightLines is empty.
	HighlightLinesSpec string
	// WrapLines enables soft line wrapping instead of horizontal scrolling.
	WrapLines bool
	// ShowCopyButton renders an accessible copy button in the block header (enhanced by BuiltinJS).
	ShowCopyButton bool
	// ShowHeader forces rendering the metadata header bar (title/filename/language badge/actions).
	// If false, the header is still rendered automatically when Title, Filename, or ShowCopyButton is set.
	ShowHeader bool
	// BlockID is an optional HTML id prefix for line anchors (sanitized to [a-zA-Z0-9_-]).
	BlockID string
	// Limits overrides DefaultLimits() when non-zero fields are provided.
	Limits Limits
}

// prepareSource validates input limits and UTF-8 encoding, returning the normalized UTF-8 string
// and whether any invalid UTF-8 sequences were replaced.
func prepareSource(source string, policy InvalidUTF8Policy, limits Limits) (string, bool, error) {
	limits = limits.withDefaults()
	if len(source) > limits.MaxInputBytes {
		return "", false, fmt.Errorf("%w: %d bytes > max %d bytes", ErrInputTooLarge, len(source), limits.MaxInputBytes)
	}

	replaced := false
	if !utf8.ValidString(source) {
		if policy == UTF8Reject {
			return "", false, ErrInvalidUTF8
		}
		source = strings.ToValidUTF8(source, "\uFFFD")
		replaced = true
		if len(source) > limits.MaxInputBytes {
			return "", replaced, fmt.Errorf("%w: %d bytes after UTF-8 replacement > max %d bytes", ErrInputTooLarge, len(source), limits.MaxInputBytes)
		}
	}

	// Check single-line byte bound in O(n) scan.
	lineStart := 0
	for i := 0; i < len(source); i++ {
		if source[i] == '\n' {
			lineLen := i - lineStart
			if lineLen > limits.MaxLineBytes {
				return "", replaced, fmt.Errorf("%w: line length %d bytes > max %d bytes", ErrLineTooLong, lineLen, limits.MaxLineBytes)
			}
			lineStart = i + 1
		}
	}
	if len(source)-lineStart > limits.MaxLineBytes {
		return "", replaced, fmt.Errorf("%w: line length %d bytes > max %d bytes", ErrLineTooLong, len(source)-lineStart, limits.MaxLineBytes)
	}

	return source, replaced, nil
}

// populateTokenCoordinates computes 1-based StartLine, StartCol, EndLine, EndCol for each token
// and validates that the token stream forms an exact contiguous partition of source.
func populateTokenCoordinates(source string, tokens []Token, defaultLang string, limits Limits) ([]Token, int, error) {
	limits = limits.withDefaults()
	if len(tokens) > limits.MaxTokens {
		return nil, 0, fmt.Errorf("%w: %d tokens > max %d", ErrTokenLimitExceeded, len(tokens), limits.MaxTokens)
	}

	if len(source) == 0 {
		return nil, 1, nil
	}
	if len(tokens) == 0 {
		return nil, 0, fmt.Errorf("%w: empty token list for non-empty source", ErrInvalidTokenStream)
	}

	curByte := 0
	curLine := 1
	curCol := 1

	for i := range tokens {
		tok := &tokens[i]
		if !tok.Kind.IsValid() {
			return nil, 0, fmt.Errorf("%w: token %d has invalid kind %q", ErrInvalidTokenStream, i, tok.Kind)
		}
		if tok.StartByte != curByte {
			return nil, 0, fmt.Errorf("%w: token %d start_byte=%d expected=%d", ErrInvalidTokenStream, i, tok.StartByte, curByte)
		}
		if tok.EndByte <= tok.StartByte || tok.EndByte > len(source) {
			return nil, 0, fmt.Errorf("%w: token %d invalid byte span [%d:%d] (source len %d)", ErrInvalidTokenStream, i, tok.StartByte, tok.EndByte, len(source))
		}
		expectedVal := source[tok.StartByte:tok.EndByte]
		if tok.Value == "" {
			tok.Value = expectedVal
		} else if tok.Value != expectedVal {
			return nil, 0, fmt.Errorf("%w: token %d value mismatch against source[%d:%d]", ErrInvalidTokenStream, i, tok.StartByte, tok.EndByte)
		}
		if tok.Language == "" {
			tok.Language = defaultLang
		}

		tok.StartLine = curLine
		tok.StartCol = curCol

		for _, r := range expectedVal {
			if r == '\n' {
				curLine++
				curCol = 1
			} else {
				curCol++
			}
		}

		tok.EndLine = curLine
		tok.EndCol = curCol
		curByte = tok.EndByte
	}

	if curByte != len(source) {
		return nil, 0, fmt.Errorf("%w: final end_byte=%d does not match source length=%d", ErrInvalidTokenStream, curByte, len(source))
	}

	return tokens, curLine, nil
}
