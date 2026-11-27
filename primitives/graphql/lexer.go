package graphql

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokBang          // !
	tokDollar        // $
	tokAmp           // &
	tokParenL        // (
	tokParenR        // )
	tokSpread        // ...
	tokColon         // :
	tokEquals        // =
	tokAt            // @
	tokBracketL      // [
	tokBracketR      // ]
	tokBraceL        // {
	tokPipe          // |
	tokBraceR        // }
	tokName
	tokInt
	tokFloat
	tokString
)

type token struct {
	kind tokenKind
	val  string
	loc  Location
}

type lexer struct {
	src  string
	pos  int
	line int
	col  int
}

func newLexer(src string) *lexer {
	// Strip optional leading UTF-8 BOM
	src = strings.TrimPrefix(src, "\xef\xbb\xbf")
	return &lexer{
		src:  src,
		pos:  0,
		line: 1,
		col:  1,
	}
}

func (l *lexer) peekByte() byte {
	if l.pos >= len(l.src) {
		return 0
	}
	return l.src[l.pos]
}

func (l *lexer) advanceByte() byte {
	if l.pos >= len(l.src) {
		return 0
	}
	b := l.src[l.pos]
	l.pos++
	if b == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return b
}

func (l *lexer) skipIgnored() {
	for l.pos < len(l.src) {
		b := l.src[l.pos]
		switch b {
		case ' ', '\t', ',', '\r', '\n':
			if b == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
				l.pos += 2
				l.line++
				l.col = 1
				continue
			}
			if b == '\r' || b == '\n' {
				l.pos++
				l.line++
				l.col = 1
				continue
			}
			l.pos++
			l.col++
		case '#':
			for l.pos < len(l.src) && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' {
				l.pos++
				l.col++
			}
		default:
			return
		}
	}
}

func (l *lexer) nextToken() (token, error) {
	l.skipIgnored()
	loc := Location{Line: l.line, Column: l.col}
	if l.pos >= len(l.src) {
		return token{kind: tokEOF, loc: loc}, nil
	}

	b := l.src[l.pos]
	switch b {
	case '!':
		l.advanceByte()
		return token{kind: tokBang, val: "!", loc: loc}, nil
	case '$':
		l.advanceByte()
		return token{kind: tokDollar, val: "$", loc: loc}, nil
	case '&':
		l.advanceByte()
		return token{kind: tokAmp, val: "&", loc: loc}, nil
	case '(':
		l.advanceByte()
		return token{kind: tokParenL, val: "(", loc: loc}, nil
	case ')':
		l.advanceByte()
		return token{kind: tokParenR, val: ")", loc: loc}, nil
	case '.':
		if l.pos+2 < len(l.src) && l.src[l.pos+1] == '.' && l.src[l.pos+2] == '.' {
			l.advanceByte()
			l.advanceByte()
			l.advanceByte()
			return token{kind: tokSpread, val: "...", loc: loc}, nil
		}
		return token{}, GraphQLError{Message: fmt.Sprintf("unexpected character %q", b), Locations: []Location{loc}}
	case ':':
		l.advanceByte()
		return token{kind: tokColon, val: ":", loc: loc}, nil
	case '=':
		l.advanceByte()
		return token{kind: tokEquals, val: "=", loc: loc}, nil
	case '@':
		l.advanceByte()
		return token{kind: tokAt, val: "@", loc: loc}, nil
	case '[':
		l.advanceByte()
		return token{kind: tokBracketL, val: "[", loc: loc}, nil
	case ']':
		l.advanceByte()
		return token{kind: tokBracketR, val: "]", loc: loc}, nil
	case '{':
		l.advanceByte()
		return token{kind: tokBraceL, val: "{", loc: loc}, nil
	case '|':
		l.advanceByte()
		return token{kind: tokPipe, val: "|", loc: loc}, nil
	case '}':
		l.advanceByte()
		return token{kind: tokBraceR, val: "}", loc: loc}, nil
	case '"':
		if l.pos+2 < len(l.src) && l.src[l.pos+1] == '"' && l.src[l.pos+2] == '"' {
			return l.readBlockString(loc)
		}
		return l.readString(loc)
	}

	if isNameStart(b) {
		start := l.pos
		for l.pos < len(l.src) && isNameContinue(l.src[l.pos]) {
			l.advanceByte()
		}
		return token{kind: tokName, val: l.src[start:l.pos], loc: loc}, nil
	}

	if b == '-' || (b >= '0' && b <= '9') {
		return l.readNumber(loc)
	}

	return token{}, GraphQLError{Message: fmt.Sprintf("unexpected character %q", b), Locations: []Location{loc}}
}

func isNameStart(b byte) bool {
	return b == '_' || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isNameContinue(b byte) bool {
	return isNameStart(b) || (b >= '0' && b <= '9')
}

func (l *lexer) readNumber(loc Location) (token, error) {
	start := l.pos
	isFloat := false
	if l.peekByte() == '-' {
		l.advanceByte()
	}
	if l.pos >= len(l.src) || l.peekByte() < '0' || l.peekByte() > '9' {
		return token{}, GraphQLError{Message: "invalid number literal", Locations: []Location{loc}}
	}
	if l.peekByte() == '0' {
		l.advanceByte()
		if l.pos < len(l.src) && l.peekByte() >= '0' && l.peekByte() <= '9' {
			return token{}, GraphQLError{Message: "invalid number literal: leading zero", Locations: []Location{loc}}
		}
	} else {
		for l.pos < len(l.src) && l.peekByte() >= '0' && l.peekByte() <= '9' {
			l.advanceByte()
		}
	}
	if l.pos < len(l.src) && l.peekByte() == '.' {
		isFloat = true
		l.advanceByte()
		if l.pos >= len(l.src) || l.peekByte() < '0' || l.peekByte() > '9' {
			return token{}, GraphQLError{Message: "invalid float literal: missing fractional digits", Locations: []Location{loc}}
		}
		for l.pos < len(l.src) && l.peekByte() >= '0' && l.peekByte() <= '9' {
			l.advanceByte()
		}
	}
	if l.pos < len(l.src) && (l.peekByte() == 'e' || l.peekByte() == 'E') {
		isFloat = true
		l.advanceByte()
		if l.pos < len(l.src) && (l.peekByte() == '+' || l.peekByte() == '-') {
			l.advanceByte()
		}
		if l.pos >= len(l.src) || l.peekByte() < '0' || l.peekByte() > '9' {
			return token{}, GraphQLError{Message: "invalid float exponent", Locations: []Location{loc}}
		}
		for l.pos < len(l.src) && l.peekByte() >= '0' && l.peekByte() <= '9' {
			l.advanceByte()
		}
	}
	if l.pos < len(l.src) && isNameStart(l.peekByte()) {
		return token{}, GraphQLError{Message: "number cannot be immediately followed by name character", Locations: []Location{loc}}
	}
	raw := l.src[start:l.pos]
	if isFloat {
		return token{kind: tokFloat, val: raw, loc: loc}, nil
	}
	return token{kind: tokInt, val: raw, loc: loc}, nil
}

func (l *lexer) readString(loc Location) (token, error) {
	l.advanceByte() // consume opening "
	var sb strings.Builder
	for l.pos < len(l.src) {
		b := l.peekByte()
		if b == '"' {
			l.advanceByte()
			return token{kind: tokString, val: sb.String(), loc: loc}, nil
		}
		if b == '\n' || b == '\r' {
			return token{}, GraphQLError{Message: "unterminated string literal", Locations: []Location{loc}}
		}
		if b == '\\' {
			l.advanceByte()
			if l.pos >= len(l.src) {
				return token{}, GraphQLError{Message: "unterminated escape in string literal", Locations: []Location{loc}}
			}
			esc := l.advanceByte()
			switch esc {
			case '"':
				sb.WriteByte('"')
			case '\\':
				sb.WriteByte('\\')
			case '/':
				sb.WriteByte('/')
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'u':
				if l.pos+4 > len(l.src) {
					return token{}, GraphQLError{Message: "invalid unicode escape in string literal", Locations: []Location{loc}}
				}
				hexStr := l.src[l.pos : l.pos+4]
				for range 4 {
					l.advanceByte()
				}
				code, err := strconv.ParseUint(hexStr, 16, 32)
				if err != nil || !utf8.ValidRune(rune(code)) {
					return token{}, GraphQLError{Message: "invalid unicode escape \\u" + hexStr, Locations: []Location{loc}}
				}
				sb.WriteRune(rune(code))
			default:
				return token{}, GraphQLError{Message: fmt.Sprintf("invalid string escape \\%c", esc), Locations: []Location{loc}}
			}
			continue
		}
		r, width := utf8.DecodeRuneInString(l.src[l.pos:])
		for range width {
			l.advanceByte()
		}
		sb.WriteRune(r)
	}
	return token{}, GraphQLError{Message: "unterminated string literal", Locations: []Location{loc}}
}

func (l *lexer) readBlockString(loc Location) (token, error) {
	l.advanceByte()
	l.advanceByte()
	l.advanceByte()
	var sb strings.Builder
	for l.pos < len(l.src) {
		if l.pos+3 < len(l.src) && l.src[l.pos] == '\\' && l.src[l.pos+1] == '"' && l.src[l.pos+2] == '"' && l.src[l.pos+3] == '"' {
			l.advanceByte()
			l.advanceByte()
			l.advanceByte()
			l.advanceByte()
			sb.WriteString(`"""`)
			continue
		}
		if l.pos+2 < len(l.src) && l.src[l.pos] == '"' && l.src[l.pos+1] == '"' && l.src[l.pos+2] == '"' {
			l.advanceByte()
			l.advanceByte()
			l.advanceByte()
			return token{kind: tokString, val: formatBlockString(sb.String()), loc: loc}, nil
		}
		b := l.advanceByte()
		sb.WriteByte(b)
	}
	return token{}, GraphQLError{Message: "unterminated block string literal", Locations: []Location{loc}}
}

func formatBlockString(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	commonIndent := -1
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		indent := 0
		for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
			indent++
		}
		if indent < len(line) && (commonIndent == -1 || indent < commonIndent) {
			commonIndent = indent
		}
	}
	if commonIndent > 0 {
		for i := 1; i < len(lines); i++ {
			if len(lines[i]) >= commonIndent {
				lines[i] = lines[i][commonIndent:]
			} else {
				lines[i] = ""
			}
		}
	}
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}
