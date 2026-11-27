package sqlite

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
)

type tokenKind uint8

const (
	tokEOF tokenKind = iota
	tokIdent
	tokQuotedIdent
	tokNumber
	tokString
	tokBlob
	tokPlaceholder
	tokLParen
	tokRParen
	tokComma
	tokSemicolon
	tokDot
	tokStar
	tokPlus
	tokMinus
	tokSlash
	tokPercent
	tokEq
	tokNeq
	tokLt
	tokLte
	tokGt
	tokGte
	tokConcat
	tokArrow
	tokArrowText
)

type token struct {
	kind  tokenKind
	text  string
	upper string
	pos   int
	end   int
	blob  []byte
}

func tokenizeSQL(input string) ([]token, error) {
	var tokens []token
	n := len(input)
	i := 0

	for i < n {
		ch := input[i]

		// Whitespace
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' {
			i++
			continue
		}

		// Line comment: -- ...
		if ch == '-' && i+1 < n && input[i+1] == '-' {
			i += 2
			for i < n && input[i] != '\n' {
				i++
			}
			continue
		}

		// Block comment: /* ... */
		if ch == '/' && i+1 < n && input[i+1] == '*' {
			i += 2
			closed := false
			for i+1 < n {
				if input[i] == '*' && input[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated block comment", ErrSyntax)
			}
			continue
		}

		start := i

		// Hex blob literal: X'...' or x'...'
		if (ch == 'x' || ch == 'X') && i+1 < n && input[i+1] == '\'' {
			i += 2
			hexStart := i
			for i < n && input[i] != '\'' {
				i++
			}
			if i >= n {
				return nil, fmt.Errorf("%w: unterminated blob literal at %d", ErrSyntax, start)
			}
			rawHex := input[hexStart:i]
			i++ // consume closing quote
			decoded, err := hex.DecodeString(rawHex)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid hex blob literal %q: %v", ErrSyntax, rawHex, err)
			}
			tokens = append(tokens, token{kind: tokBlob, text: rawHex, blob: decoded, pos: start, end: i})
			continue
		}

		// Single-quoted string literal: '...' with '' escaping
		if ch == '\'' {
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if input[i] == '\'' {
					if i+1 < n && input[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(input[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated string literal at %d", ErrSyntax, start)
			}
			tokens = append(tokens, token{kind: tokString, text: sb.String(), pos: start, end: i})
			continue
		}

		// Quoted identifiers: "...", `...`, [...]
		if ch == '"' || ch == '`' || ch == '[' {
			endQuote := ch
			if ch == '[' {
				endQuote = ']'
			}
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if input[i] == endQuote {
					if endQuote != ']' && i+1 < n && input[i+1] == endQuote {
						sb.WriteByte(endQuote)
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(input[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated quoted identifier at %d", ErrSyntax, start)
			}
			txt := sb.String()
			tokens = append(tokens, token{
				kind:  tokQuotedIdent,
				text:  txt,
				upper: strings.ToUpper(txt),
				pos:   start,
				end:   i,
			})
			continue
		}

		// Placeholders: ?, ?NNN, $NNN, :name, @name
		if ch == '?' {
			i++
			for i < n && input[i] >= '0' && input[i] <= '9' {
				i++
			}
			tokens = append(tokens, token{kind: tokPlaceholder, text: input[start:i], pos: start, end: i})
			continue
		}
		if ch == '$' || ch == ':' || ch == '@' {
			i++
			if i >= n || !(isIdentStart(input[i]) || (input[i] >= '0' && input[i] <= '9')) {
				return nil, fmt.Errorf("%w: invalid parameter token at %d", ErrSyntax, start)
			}
			for i < n && isIdentPart(input[i]) {
				i++
			}
			tokens = append(tokens, token{kind: tokPlaceholder, text: input[start:i], pos: start, end: i})
			continue
		}

		// Numeric literal: digits, 0x..., or .digits
		if (ch >= '0' && ch <= '9') || (ch == '.' && i+1 < n && input[i+1] >= '0' && input[i+1] <= '9') {
			if ch == '0' && i+1 < n && (input[i+1] == 'x' || input[i+1] == 'X') {
				i += 2
				for i < n && isHexDigit(input[i]) {
					i++
				}
			} else {
				for i < n && input[i] >= '0' && input[i] <= '9' {
					i++
				}
				if i < n && input[i] == '.' {
					i++
					for i < n && input[i] >= '0' && input[i] <= '9' {
						i++
					}
				}
				if i < n && (input[i] == 'e' || input[i] == 'E') {
					i++
					if i < n && (input[i] == '+' || input[i] == '-') {
						i++
					}
					if i >= n || input[i] < '0' || input[i] > '9' {
						return nil, fmt.Errorf("%w: malformed exponent at %d", ErrSyntax, start)
					}
					for i < n && input[i] >= '0' && input[i] <= '9' {
						i++
					}
				}
			}
			tokens = append(tokens, token{kind: tokNumber, text: input[start:i], pos: start, end: i})
			continue
		}

		// Unquoted identifier or keyword (ASCII + UTF-8 letters)
		if isIdentStart(ch) || ch >= 0x80 {
			for i < n {
				b := input[i]
				if isIdentPart(b) || b >= 0x80 {
					i++
				} else {
					break
				}
			}
			txt := input[start:i]
			tokens = append(tokens, token{
				kind:  tokIdent,
				text:  txt,
				upper: strings.ToUpper(txt),
				pos:   start,
				end:   i,
			})
			continue
		}

		// Punctuation and operators
		switch ch {
		case '(':
			i++
			tokens = append(tokens, token{kind: tokLParen, text: "(", pos: start, end: i})
		case ')':
			i++
			tokens = append(tokens, token{kind: tokRParen, text: ")", pos: start, end: i})
		case ',':
			i++
			tokens = append(tokens, token{kind: tokComma, text: ",", pos: start, end: i})
		case ';':
			i++
			tokens = append(tokens, token{kind: tokSemicolon, text: ";", pos: start, end: i})
		case '.':
			i++
			tokens = append(tokens, token{kind: tokDot, text: ".", pos: start, end: i})
		case '*':
			i++
			tokens = append(tokens, token{kind: tokStar, text: "*", pos: start, end: i})
		case '+':
			i++
			tokens = append(tokens, token{kind: tokPlus, text: "+", pos: start, end: i})
		case '-':
			if i+2 < n && input[i+1] == '>' && input[i+2] == '>' {
				i += 3
				tokens = append(tokens, token{kind: tokArrowText, text: "->>", pos: start, end: i})
			} else if i+1 < n && input[i+1] == '>' {
				i += 2
				tokens = append(tokens, token{kind: tokArrow, text: "->", pos: start, end: i})
			} else {
				i++
				tokens = append(tokens, token{kind: tokMinus, text: "-", pos: start, end: i})
			}
		case '/':
			i++
			tokens = append(tokens, token{kind: tokSlash, text: "/", pos: start, end: i})
		case '%':
			i++
			tokens = append(tokens, token{kind: tokPercent, text: "%", pos: start, end: i})
		case '=':
			if i+1 < n && input[i+1] == '=' {
				i += 2
				tokens = append(tokens, token{kind: tokEq, text: "==", pos: start, end: i})
			} else {
				i++
				tokens = append(tokens, token{kind: tokEq, text: "=", pos: start, end: i})
			}
		case '!':
			if i+1 < n && input[i+1] == '=' {
				i += 2
				tokens = append(tokens, token{kind: tokNeq, text: "!=", pos: start, end: i})
			} else {
				return nil, fmt.Errorf("%w: unexpected '!' at %d", ErrSyntax, start)
			}
		case '<':
			if i+1 < n && input[i+1] == '=' {
				i += 2
				tokens = append(tokens, token{kind: tokLte, text: "<=", pos: start, end: i})
			} else if i+1 < n && input[i+1] == '>' {
				i += 2
				tokens = append(tokens, token{kind: tokNeq, text: "<>", pos: start, end: i})
			} else {
				i++
				tokens = append(tokens, token{kind: tokLt, text: "<", pos: start, end: i})
			}
		case '>':
			if i+1 < n && input[i+1] == '=' {
				i += 2
				tokens = append(tokens, token{kind: tokGte, text: ">=", pos: start, end: i})
			} else {
				i++
				tokens = append(tokens, token{kind: tokGt, text: ">", pos: start, end: i})
			}
		case '|':
			if i+1 < n && input[i+1] == '|' {
				i += 2
				tokens = append(tokens, token{kind: tokConcat, text: "||", pos: start, end: i})
			} else {
				return nil, fmt.Errorf("%w: unexpected '|' at %d", ErrSyntax, start)
			}
		default:
			if unicode.IsSpace(rune(ch)) {
				i++
				continue
			}
			return nil, fmt.Errorf("%w: unexpected character %q at %d", ErrSyntax, ch, start)
		}
	}

	tokens = append(tokens, token{kind: tokEOF, pos: n, end: n})
	return tokens, nil
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
