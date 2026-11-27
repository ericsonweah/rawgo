package css

import (
	"fmt"
	"sort"
	"strings"
)

// MaxInputBytes is the default upper bound (4 MiB) accepted by ValidateCSS, Minify, and Analyze.
const MaxInputBytes = 4 * 1024 * 1024

// StylesheetStats summarizes the structural and token properties of a CSS stylesheet.
type StylesheetStats struct {
	ByteLength             int      `json:"byte_length"`
	MinifiedByteLength     int      `json:"minified_byte_length"`
	RuleBlocks             int      `json:"rule_blocks"`
	LayerStatements        int      `json:"layer_statements"`
	MediaQueries           int      `json:"media_queries"`
	ContainerQueries       int      `json:"container_queries"`
	SupportsQueries        int      `json:"supports_queries"`
	ScopeBlocks            int      `json:"scope_blocks"`
	DefinedTokens          []string `json:"defined_tokens"`
	ReferencedTokens       []string `json:"referenced_tokens"`
	UndefinedRawReferences []string `json:"undefined_raw_references"`
}

// ValidateCSS performs a lexical and structural check on input, verifying that size limits
// are respected, no NUL bytes exist, comments and string literals are terminated, and all
// braces '{}', parentheses '()', and brackets '[]' are properly balanced.
func ValidateCSS(input string) error {
	if len(input) > MaxInputBytes {
		return fmt.Errorf("%w: %d bytes (max %d)", ErrInputTooLarge, len(input), MaxInputBytes)
	}

	var stack []byte
	inSingle := false
	inDouble := false
	inComment := false
	line := 1

	for i := 0; i < len(input); i++ {
		c := input[i]
		if c == '\n' {
			line++
		}
		if c == 0 {
			return fmt.Errorf("%w: NUL byte at line %d", ErrSyntaxError, line)
		}

		if inComment {
			if c == '*' && i+1 < len(input) && input[i+1] == '/' {
				inComment = false
				i++
			}
			continue
		}

		if inSingle {
			if c == '\\' && i+1 < len(input) {
				i++
				continue
			}
			if c == '\n' || c == '\r' {
				return fmt.Errorf("%w: unescaped newline in single-quoted string at line %d", ErrSyntaxError, line)
			}
			if c == '\'' {
				inSingle = false
			}
			continue
		}

		if inDouble {
			if c == '\\' && i+1 < len(input) {
				i++
				continue
			}
			if c == '\n' || c == '\r' {
				return fmt.Errorf("%w: unescaped newline in double-quoted string at line %d", ErrSyntaxError, line)
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}

		if c == '/' && i+1 < len(input) && input[i+1] == '*' {
			inComment = true
			i++
			continue
		}

		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '{', '(', '[':
			stack = append(stack, c)
		case '}', ')', ']':
			if len(stack) == 0 {
				return fmt.Errorf("%w: unexpected closing %q at line %d", ErrSyntaxError, c, line)
			}
			top := stack[len(stack)-1]
			if (c == '}' && top != '{') || (c == ')' && top != '(') || (c == ']' && top != '[') {
				return fmt.Errorf("%w: mismatched delimiter %q (expected match for %q) at line %d", ErrSyntaxError, c, top, line)
			}
			stack = stack[:len(stack)-1]
		}
	}

	if inComment {
		return fmt.Errorf("%w: unterminated comment at EOF", ErrSyntaxError)
	}
	if inSingle || inDouble {
		return fmt.Errorf("%w: unterminated string literal at EOF", ErrSyntaxError)
	}
	if len(stack) > 0 {
		return fmt.Errorf("%w: unclosed delimiter %q at EOF", ErrSyntaxError, stack[len(stack)-1])
	}
	return nil
}

// Minify compacts a CSS stylesheet deterministically while preserving string literals,
// custom property declarations, calc()/min()/max()/clamp() operator spacing,
// descendant combinators before pseudo-classes (e.g. ".raw-scope :where(a)"),
// container queries, and @layer declarations.
func Minify(input string) (string, error) {
	if err := ValidateCSS(input); err != nil {
		return "", err
	}

	buf := make([]byte, 0, len(input))

	inSingle := false
	inDouble := false
	inComment := false
	pendingSpace := false
	var lastEmitted byte

	isSpace := func(b byte) bool {
		return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
	}

	stripSpaceAfter := func(b byte) bool {
		switch b {
		case 0, '{', '}', ';', ',', '(', '[', ':':
			return true
		default:
			return false
		}
	}

	stripSpaceBefore := func(b byte) bool {
		switch b {
		case '{', '}', ';', ',', ')', ']':
			return true
		default:
			return false
		}
	}

	for i := 0; i < len(input); i++ {
		c := input[i]

		if inComment {
			if c == '*' && i+1 < len(input) && input[i+1] == '/' {
				inComment = false
				i++
				pendingSpace = true
			}
			continue
		}

		if inSingle {
			buf = append(buf, c)
			if c == '\\' && i+1 < len(input) {
				i++
				buf = append(buf, input[i])
				continue
			}
			if c == '\'' {
				inSingle = false
				lastEmitted = '\''
			}
			continue
		}

		if inDouble {
			buf = append(buf, c)
			if c == '\\' && i+1 < len(input) {
				i++
				buf = append(buf, input[i])
				continue
			}
			if c == '"' {
				inDouble = false
				lastEmitted = '"'
			}
			continue
		}

		if c == '/' && i+1 < len(input) && input[i+1] == '*' {
			inComment = true
			i++
			continue
		}

		if isSpace(c) {
			pendingSpace = true
			continue
		}

		if pendingSpace {
			if !stripSpaceAfter(lastEmitted) && !stripSpaceBefore(c) {
				buf = append(buf, ' ')
				lastEmitted = ' '
			} else if lastEmitted == ':' && (c == ';' || c == '}') {
				// Preserve empty custom property space e.g. "--empty: ;"
				buf = append(buf, ' ')
				lastEmitted = ' '
			}
			pendingSpace = false
		}

		// Omit redundant semicolon immediately before closing brace in O(1) without reallocating
		if c == '}' && lastEmitted == ';' && len(buf) > 0 {
			buf = buf[:len(buf)-1]
		}

		buf = append(buf, c)
		lastEmitted = c

		if c == '\'' {
			inSingle = true
		} else if c == '"' {
			inDouble = true
		}
	}

	return string(buf), nil
}

// Analyze inspects a CSS stylesheet and returns structural metrics alongside
// all defined and referenced --raw-* design tokens.
func Analyze(input string) (StylesheetStats, error) {
	minified, err := Minify(input)
	if err != nil {
		return StylesheetStats{}, err
	}

	stats := StylesheetStats{
		ByteLength:         len(input),
		MinifiedByteLength: len(minified),
	}

	definedSet := make(map[string]bool)
	referencedSet := make(map[string]bool)

	isIdentChar := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_'
	}

	inSingle := false
	inDouble := false
	for i := 0; i < len(minified); i++ {
		c := minified[i]
		if inSingle {
			if c == '\\' && i+1 < len(minified) {
				i++
				continue
			}
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(minified) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}

		switch c {
		case '\'':
			inSingle = true
			continue
		case '"':
			inDouble = true
			continue
		case '{':
			stats.RuleBlocks++
		case '@':
			rest := minified[i:]
			switch {
			case strings.HasPrefix(rest, "@layer"):
				stats.LayerStatements++
			case strings.HasPrefix(rest, "@media"):
				stats.MediaQueries++
			case strings.HasPrefix(rest, "@container"):
				stats.ContainerQueries++
			case strings.HasPrefix(rest, "@supports"):
				stats.SupportsQueries++
			case strings.HasPrefix(rest, "@scope"):
				stats.ScopeBlocks++
			}
		case '-':
			if strings.HasPrefix(minified[i:], "--raw-") {
				end := i + 2
				for end < len(minified) && isIdentChar(minified[end]) {
					end++
				}
				tokenName := minified[i:end]
				if end < len(minified) && minified[end] == ':' {
					// Check that this is a declaration (preceded by '{' or ';') rather than a pseudo-selector
					if i > 0 && (minified[i-1] == '{' || minified[i-1] == ';') {
						definedSet[tokenName] = true
					}
				} else if i >= 4 && minified[i-4:i] == "var(" {
					referencedSet[tokenName] = true
				}
				i = end - 1
			}
		}
	}

	for k := range definedSet {
		stats.DefinedTokens = append(stats.DefinedTokens, k)
	}
	sort.Strings(stats.DefinedTokens)

	for k := range referencedSet {
		stats.ReferencedTokens = append(stats.ReferencedTokens, k)
		if !definedSet[k] {
			stats.UndefinedRawReferences = append(stats.UndefinedRawReferences, k)
		}
	}
	sort.Strings(stats.ReferencedTokens)
	sort.Strings(stats.UndefinedRawReferences)

	return stats, nil
}
