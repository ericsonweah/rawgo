package highlight

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// 1. Go Tokenizer
// ---------------------------------------------------------------------------

var (
	goDeclKeywords = map[string]struct{}{
		"package": {}, "import": {}, "func": {}, "type": {},
		"var": {}, "const": {}, "struct": {}, "interface": {},
	}
	goControlKeywords = map[string]struct{}{
		"if": {}, "else": {}, "for": {}, "range": {}, "switch": {},
		"case": {}, "default": {}, "select": {}, "return": {}, "go": {},
		"defer": {}, "break": {}, "continue": {}, "goto": {},
		"fallthrough": {}, "chan": {}, "map": {},
	}
	goConstKeywords = map[string]struct{}{
		"true": {}, "false": {}, "nil": {}, "iota": {},
	}
	goTypeKeywords = map[string]struct{}{
		"string": {}, "int": {}, "int8": {}, "int16": {}, "int32": {}, "int64": {},
		"uint": {}, "uint8": {}, "uint16": {}, "uint32": {}, "uint64": {}, "uintptr": {},
		"byte": {}, "rune": {}, "float32": {}, "float64": {},
		"complex64": {}, "complex128": {}, "bool": {}, "error": {},
		"any": {}, "comparable": {},
	}
	goBuiltins = map[string]struct{}{
		"make": {}, "new": {}, "len": {}, "cap": {}, "append": {}, "copy": {},
		"delete": {}, "close": {}, "panic": {}, "recover": {}, "print": {},
		"println": {}, "clear": {}, "min": {}, "max": {}, "complex": {},
		"real": {}, "imag": {},
	}
)

func tokenizeGo(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "go", limits)
	n := len(source)
	i := 0

	for i < n {
		c := source[i]

		// Whitespace
		if isASCIIWhitespace(c) {
			start := i
			for i < n && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emit(TokenWhitespace, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Comments & //go: directives
		if c == '/' && i+1 < n {
			if source[i+1] == '/' {
				start := i
				i += 2
				for i < n && source[i] != '\n' {
					i++
				}
				kind := TokenComment
				if strings.HasPrefix(source[start:i], "//go:") || strings.HasPrefix(source[start:i], "// +build") {
					kind = TokenDirective
				}
				if err := em.emit(kind, start, i); err != nil {
					return nil, err
				}
				continue
			}
			if source[i+1] == '*' {
				start := i
				i += 2
				for i < n {
					if source[i] == '*' && i+1 < n && source[i+1] == '/' {
						i += 2
						break
					}
					i++
				}
				if err := em.emit(TokenComment, start, i); err != nil {
					return nil, err
				}
				continue
			}
		}

		// Raw string literal `...`
		if c == '`' {
			start := i
			i++
			for i < n && source[i] != '`' {
				i++
			}
			if i < n {
				i++
			}
			if err := em.emit(TokenString, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Interpreted string "..." or rune literal '...'
		if c == '"' || c == '\'' {
			nextIdx, err := emitQuotedLiteralWithEscapes(em, source, i, c, false)
			if err != nil {
				return nil, err
			}
			i = nextIdx
			continue
		}

		// Numeric literals
		if isASCIIDigit(c) || (c == '.' && i+1 < n && isASCIIDigit(source[i+1])) {
			start := i
			i = scanNumberLiteral(source, i)
			if err := em.emit(TokenNumber, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Identifiers & keywords
		if isIdentStartByte(c) {
			start := i
			i = scanUnicodeIdentifier(source, i)
			word := source[start:i]
			kind := classifyGoWord(word, source, start, i)
			if err := em.emit(kind, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Multi-character operators
		if opLen := matchGoOperator(source[i:]); opLen > 0 {
			if err := em.emit(TokenOperator, i, i+opLen); err != nil {
				return nil, err
			}
			i += opLen
			continue
		}

		// Punctuation
		if isPunctuationByte(c) {
			if err := em.emit(TokenPunctuation, i, i+1); err != nil {
				return nil, err
			}
			i++
			continue
		}

		// Fallback single UTF-8 rune
		_, width := utf8.DecodeRuneInString(source[i:])
		if width <= 0 {
			width = 1
		}
		if err := em.emit(TokenText, i, i+width); err != nil {
			return nil, err
		}
		i += width
	}

	return em.finish()
}

func classifyGoWord(word, source string, start, end int) TokenKind {
	if _, ok := goDeclKeywords[word]; ok {
		return TokenKeywordDeclaration
	}
	if _, ok := goControlKeywords[word]; ok {
		return TokenKeyword
	}
	if _, ok := goConstKeywords[word]; ok {
		return TokenKeywordConstant
	}
	if _, ok := goTypeKeywords[word]; ok {
		return TokenKeywordType
	}
	if _, ok := goBuiltins[word]; ok {
		if peekNonSpaceByte(source, end) == '(' {
			return TokenBuiltin
		}
	}
	if peekNonSpaceByte(source, end) == '(' {
		return TokenFunction
	}
	if len(word) > 0 && word[0] >= 'A' && word[0] <= 'Z' && start > 0 && source[start-1] == '.' {
		return TokenType
	}
	return TokenIdentifier
}

func matchGoOperator(rem string) int {
	if len(rem) >= 3 {
		switch rem[:3] {
		case "...", "<<=", ">>=", "&^=":
			return 3
		}
	}
	if len(rem) >= 2 {
		switch rem[:2] {
		case ":=", "<-", "==", "!=", "<=", ">=", "&&", "||", "++", "--",
			"+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<", ">>", "&^":
			return 2
		}
	}
	switch rem[0] {
	case '+', '-', '*', '/', '%', '&', '|', '^', '<', '>', '=', '!', '~':
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// 2. JavaScript Tokenizer
// ---------------------------------------------------------------------------

var (
	jsDeclKeywords = map[string]struct{}{
		"const": {}, "let": {}, "var": {}, "function": {}, "class": {},
		"interface": {}, "type": {}, "enum": {},
	}
	jsControlKeywords = map[string]struct{}{
		"if": {}, "else": {}, "for": {}, "while": {}, "do": {}, "switch": {},
		"case": {}, "default": {}, "break": {}, "continue": {}, "return": {},
		"try": {}, "catch": {}, "finally": {}, "throw": {}, "async": {},
		"await": {}, "yield": {}, "import": {}, "export": {}, "from": {},
		"as": {}, "new": {}, "delete": {}, "typeof": {}, "instanceof": {},
		"in": {}, "of": {}, "void": {}, "debugger": {}, "with": {},
		"extends": {}, "implements": {}, "static": {}, "get": {}, "set": {},
	}
	jsConstKeywords = map[string]struct{}{
		"true": {}, "false": {}, "null": {}, "undefined": {},
		"NaN": {}, "Infinity": {}, "this": {}, "super": {}, "globalThis": {},
	}
	jsBuiltins = map[string]struct{}{
		"console": {}, "window": {}, "document": {}, "navigator": {},
		"Promise": {}, "Array": {}, "Object": {}, "Map": {}, "Set": {},
		"WeakMap": {}, "WeakSet": {}, "Symbol": {}, "BigInt": {},
		"Number": {}, "String": {}, "Boolean": {}, "Date": {}, "RegExp": {},
		"Error": {}, "TypeError": {}, "RangeError": {}, "SyntaxError": {},
		"JSON": {}, "Math": {}, "Intl": {}, "Reflect": {}, "Proxy": {},
		"fetch": {}, "URL": {}, "URLSearchParams": {}, "Headers": {},
		"Request": {}, "Response": {}, "CustomEvent": {}, "Event": {},
		"EventTarget": {}, "HTMLElement": {}, "Node": {}, "Element": {},
		"setTimeout": {}, "clearTimeout": {}, "setInterval": {}, "clearInterval": {},
		"requestAnimationFrame": {}, "queueMicrotask": {}, "structuredClone": {},
	}
	jsRegexPrecedingKeywords = map[string]struct{}{
		"return": {}, "yield": {}, "await": {}, "throw": {}, "case": {},
		"delete": {}, "typeof": {}, "void": {}, "in": {}, "of": {},
		"instanceof": {}, "new": {}, "else": {}, "do": {},
	}
)

func tokenizeJavaScript(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "javascript", limits)
	if err := scanJavaScriptRange(em, source, 0, len(source), 0); err != nil {
		return nil, err
	}
	return em.finish()
}

func scanJavaScriptRange(em *tokenEmitter, source string, startIdx, endIdx, depth int) error {
	if depth > em.limits.MaxNestingDepth {
		return fmt.Errorf("%w: depth %d > max %d", ErrNestingLimitExceeded, depth, em.limits.MaxNestingDepth)
	}
	i := startIdx
	canPrecedeRegex := true

	for i < endIdx {
		c := source[i]

		// Shebang at start of file
		if i == 0 && c == '#' && i+1 < endIdx && source[i+1] == '!' {
			start := i
			for i < endIdx && source[i] != '\n' {
				i++
			}
			if err := em.emitWithLang(TokenDirective, start, i, "javascript"); err != nil {
				return err
			}
			canPrecedeRegex = true
			continue
		}

		// Whitespace
		if isASCIIWhitespace(c) {
			start := i
			for i < endIdx && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emitWithLang(TokenWhitespace, start, i, "javascript"); err != nil {
				return err
			}
			continue
		}

		// Comments
		if c == '/' && i+1 < endIdx {
			if source[i+1] == '/' {
				start := i
				i += 2
				for i < endIdx && source[i] != '\n' {
					i++
				}
				if err := em.emitWithLang(TokenComment, start, i, "javascript"); err != nil {
					return err
				}
				continue
			}
			if source[i+1] == '*' {
				start := i
				i += 2
				for i < endIdx {
					if source[i] == '*' && i+1 < endIdx && source[i+1] == '/' {
						i += 2
						break
					}
					i++
				}
				if err := em.emitWithLang(TokenComment, start, i, "javascript"); err != nil {
					return err
				}
				continue
			}
		}

		// Regex literal vs division operator
		if c == '/' && canPrecedeRegex {
			if regEnd := scanJSRegexLiteral(source, i, endIdx); regEnd > i {
				if err := em.emitWithLang(TokenString, i, regEnd, "javascript"); err != nil {
					return err
				}
				i = regEnd
				canPrecedeRegex = false
				continue
			}
		}

		// Template literal `...${...}...`
		if c == '`' {
			nextI, err := scanJSTemplateLiteral(em, source, i, endIdx, depth)
			if err != nil {
				return err
			}
			i = nextI
			canPrecedeRegex = false
			continue
		}

		// Single or double quoted string
		if c == '"' || c == '\'' {
			nextI, err := emitQuotedLiteralWithEscapesLang(em, source, i, endIdx, c, true, "javascript")
			if err != nil {
				return err
			}
			i = nextI
			canPrecedeRegex = false
			continue
		}

		// Numeric literal (including BigInt 10n)
		if isASCIIDigit(c) || (c == '.' && i+1 < endIdx && isASCIIDigit(source[i+1])) {
			start := i
			i = scanNumberLiteralBounded(source, i, endIdx)
			if i < endIdx && source[i] == 'n' {
				i++
			}
			if err := em.emitWithLang(TokenNumber, start, i, "javascript"); err != nil {
				return err
			}
			canPrecedeRegex = false
			continue
		}

		// Private field #ident or decorator @ident
		if (c == '#' || c == '@') && i+1 < endIdx && isIdentStartByte(source[i+1]) {
			start := i
			i++
			i = scanUnicodeIdentifierBounded(source, i, endIdx)
			kind := TokenProperty
			if c == '@' {
				kind = TokenDirective
			}
			if err := em.emitWithLang(kind, start, i, "javascript"); err != nil {
				return err
			}
			canPrecedeRegex = false
			continue
		}

		// Identifiers & keywords
		if isIdentStartByte(c) || c == '$' {
			start := i
			i = scanJSIdentifierBounded(source, i, endIdx)
			word := source[start:i]
			kind := classifyJSWord(word, source, start, i, endIdx)
			if err := em.emitWithLang(kind, start, i, "javascript"); err != nil {
				return err
			}
			_, canPrecedeRegex = jsRegexPrecedingKeywords[word]
			continue
		}

		// Multi-character operators
		if opLen := matchJSOperator(source[i:endIdx]); opLen > 0 {
			opStr := source[i : i+opLen]
			if err := em.emitWithLang(TokenOperator, i, i+opLen, "javascript"); err != nil {
				return err
			}
			i += opLen
			canPrecedeRegex = opStr != "++" && opStr != "--"
			continue
		}

		// Punctuation
		if isPunctuationByte(c) {
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "javascript"); err != nil {
				return err
			}
			i++
			canPrecedeRegex = c != ')' && c != ']'
			continue
		}

		_, width := utf8.DecodeRuneInString(source[i:endIdx])
		if width <= 0 {
			width = 1
		}
		if err := em.emitWithLang(TokenText, i, i+width, "javascript"); err != nil {
			return err
		}
		i += width
	}
	return nil
}

func scanJSRegexLiteral(source string, start, endIdx int) int {
	// Must start with '/' and not '//' or '/*'
	if start+1 >= endIdx || source[start] != '/' {
		return 0
	}
	if source[start+1] == '/' || source[start+1] == '*' || source[start+1] == ' ' || source[start+1] == '\t' || source[start+1] == '\n' || source[start+1] == '\r' || source[start+1] == '=' {
		return 0
	}
	i := start + 1
	inCharClass := false
	for i < endIdx {
		c := source[i]
		if c == '\n' || c == '\r' {
			return 0 // Unterminated regex on line; treat '/' as division operator
		}
		if c == '\\' {
			i += 2
			continue
		}
		if c == '[' {
			inCharClass = true
			i++
			continue
		}
		if c == ']' && inCharClass {
			inCharClass = false
			i++
			continue
		}
		if c == '/' && !inCharClass {
			i++
			// Scan optional regex flags [dgimsuvy]
			for i < endIdx && ((source[i] >= 'a' && source[i] <= 'z') || (source[i] >= 'A' && source[i] <= 'Z')) {
				i++
			}
			return i
		}
		i++
	}
	return 0
}

func scanJSTemplateLiteral(em *tokenEmitter, source string, start, endIdx, depth int) (int, error) {
	if depth+1 > em.limits.MaxNestingDepth {
		return 0, fmt.Errorf("%w: template literal nesting %d > max %d", ErrNestingLimitExceeded, depth+1, em.limits.MaxNestingDepth)
	}
	// Emit opening backtick as part of string
	segStart := start
	i := start + 1
	for i < endIdx {
		c := source[i]
		if c == '\\' {
			if i > segStart {
				if err := em.emitWithLang(TokenString, segStart, i, "javascript"); err != nil {
					return 0, err
				}
			}
			escEnd := scanEscapeEnd(source, i, endIdx)
			if err := em.emitWithLang(TokenStringEscape, i, escEnd, "javascript"); err != nil {
				return 0, err
			}
			i = escEnd
			segStart = i
			continue
		}
		if c == '`' {
			i++
			if err := em.emitWithLang(TokenString, segStart, i, "javascript"); err != nil {
				return 0, err
			}
			return i, nil
		}
		if c == '$' && i+1 < endIdx && source[i+1] == '{' {
			if i > segStart {
				if err := em.emitWithLang(TokenString, segStart, i, "javascript"); err != nil {
					return 0, err
				}
			}
			if err := em.emitWithLang(TokenTemplate, i, i+2, "javascript"); err != nil {
				return 0, err
			}
			i += 2
			exprStart := i
			exprEnd, hasClose := findMatchingBraceInJS(source, exprStart, endIdx)
			if err := scanJavaScriptRange(em, source, exprStart, exprEnd, depth+1); err != nil {
				return 0, err
			}
			i = exprEnd
			if hasClose && i < endIdx && source[i] == '}' {
				if err := em.emitWithLang(TokenTemplate, i, i+1, "javascript"); err != nil {
					return 0, err
				}
				i++
			}
			segStart = i
			continue
		}
		i++
	}
	if i > segStart {
		if err := em.emitWithLang(TokenString, segStart, i, "javascript"); err != nil {
			return 0, err
		}
	}
	return i, nil
}

func findMatchingBraceInJS(source string, start, endIdx int) (int, bool) {
	depth := 1
	i := start
	for i < endIdx {
		c := source[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote := c
			i++
			for i < endIdx {
				if source[i] == '\\' {
					i += 2
					continue
				}
				if source[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		if c == '/' && i+1 < endIdx {
			if source[i+1] == '/' {
				i += 2
				for i < endIdx && source[i] != '\n' {
					i++
				}
				continue
			}
			if source[i+1] == '*' {
				i += 2
				for i < endIdx {
					if source[i] == '*' && i+1 < endIdx && source[i+1] == '/' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return i, true
			}
		}
		i++
	}
	return endIdx, false
}

func classifyJSWord(word, source string, start, end, endIdx int) TokenKind {
	if _, ok := jsDeclKeywords[word]; ok {
		return TokenKeywordDeclaration
	}
	if _, ok := jsControlKeywords[word]; ok {
		return TokenKeyword
	}
	if _, ok := jsConstKeywords[word]; ok {
		return TokenKeywordConstant
	}
	if _, ok := jsBuiltins[word]; ok {
		return TokenBuiltin
	}
	if peekNonSpaceByteBounded(source, end, endIdx) == '(' {
		return TokenFunction
	}
	if start > 0 && source[start-1] == '.' {
		return TokenProperty
	}
	return TokenIdentifier
}

func matchJSOperator(rem string) int {
	if len(rem) >= 4 {
		switch rem[:4] {
		case ">>>=":
			return 4
		}
	}
	if len(rem) >= 3 {
		switch rem[:3] {
		case "===", "!==", ">>>", "<<=", ">>=", "**=", "&&=", "||=", "??=", "...":
			return 3
		}
	}
	if len(rem) >= 2 {
		switch rem[:2] {
		case "=>", "==", "!=", "<=", ">=", "&&", "||", "??", "?.", "++", "--",
			"**", "<<", ">>", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=":
			return 2
		}
	}
	switch rem[0] {
	case '+', '-', '*', '/', '%', '&', '|', '^', '<', '>', '=', '!', '?', '~':
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// 3. JSON / JSONC Tokenizer
// ---------------------------------------------------------------------------

func tokenizeJSON(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "json", limits)
	n := len(source)
	i := 0

	for i < n {
		c := source[i]

		// Whitespace
		if isASCIIWhitespace(c) {
			start := i
			for i < n && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emit(TokenWhitespace, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// JSONC comments
		if c == '/' && i+1 < n {
			if source[i+1] == '/' {
				start := i
				i += 2
				for i < n && source[i] != '\n' {
					i++
				}
				if err := em.emit(TokenComment, start, i); err != nil {
					return nil, err
				}
				continue
			}
			if source[i+1] == '*' {
				start := i
				i += 2
				for i < n {
					if source[i] == '*' && i+1 < n && source[i+1] == '/' {
						i += 2
						break
					}
					i++
				}
				if err := em.emit(TokenComment, start, i); err != nil {
					return nil, err
				}
				continue
			}
		}

		// Quoted string or property key
		if c == '"' {
			strEnd := scanQuotedStringEnd(source, i, n, '"')
			isKey := peekJSONColon(source, strEnd, n)
			if isKey {
				if err := em.emit(TokenProperty, i, strEnd); err != nil {
					return nil, err
				}
				i = strEnd
			} else {
				nextI, err := emitQuotedLiteralWithEscapes(em, source, i, '"', false)
				if err != nil {
					return nil, err
				}
				i = nextI
			}
			continue
		}

		// Numbers (including negative numbers)
		if isASCIIDigit(c) || (c == '-' && i+1 < n && isASCIIDigit(source[i+1])) {
			start := i
			if c == '-' {
				i++
			}
			i = scanNumberLiteral(source, i)
			if err := em.emit(TokenNumber, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Punctuation
		switch c {
		case '{', '}', '[', ']', ',', ':':
			if err := em.emit(TokenPunctuation, i, i+1); err != nil {
				return nil, err
			}
			i++
			continue
		}

		// Keywords true, false, null or invalid bare words
		if isIdentStartByte(c) {
			start := i
			i = scanUnicodeIdentifier(source, i)
			word := source[start:i]
			switch word {
			case "true", "false", "null":
				if err := em.emit(TokenKeywordConstant, start, i); err != nil {
					return nil, err
				}
			default:
				if err := em.emit(TokenError, start, i); err != nil {
					return nil, err
				}
			}
			continue
		}

		// Any other unexpected byte in JSON is flagged as TokenError while preserving exact bytes
		_, width := utf8.DecodeRuneInString(source[i:])
		if width <= 0 {
			width = 1
		}
		if err := em.emit(TokenError, i, i+width); err != nil {
			return nil, err
		}
		i += width
	}

	return em.finish()
}

func peekJSONColon(source string, pos, n int) bool {
	i := pos
	for i < n {
		c := source[i]
		if isASCIIWhitespace(c) {
			i++
			continue
		}
		if c == '/' && i+1 < n && (source[i+1] == '/' || source[i+1] == '*') {
			if source[i+1] == '/' {
				i += 2
				for i < n && source[i] != '\n' {
					i++
				}
				continue
			}
			i += 2
			for i < n {
				if source[i] == '*' && i+1 < n && source[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}
		return c == ':'
	}
	return false
}

// ---------------------------------------------------------------------------
// 4. Shell (sh / bash / zsh) Tokenizer
// ---------------------------------------------------------------------------

var (
	shellKeywords = map[string]struct{}{
		"if": {}, "then": {}, "elif": {}, "else": {}, "fi": {},
		"for": {}, "in": {}, "do": {}, "done": {}, "while": {},
		"until": {}, "case": {}, "esac": {}, "function": {}, "select": {},
		"time": {}, "coproc": {},
	}
	shellBuiltins = map[string]struct{}{
		"export": {}, "local": {}, "readonly": {}, "declare": {}, "typeset": {},
		"unset": {}, "set": {}, "shopt": {}, "alias": {}, "unalias": {},
		"source": {}, "eval": {}, "exec": {}, "exit": {}, "return": {},
		"shift": {}, "trap": {}, "wait": {}, "cd": {}, "pwd": {},
		"echo": {}, "printf": {}, "read": {}, "test": {}, "true": {}, "false": {},
	}
)

func tokenizeShell(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "sh", limits)
	n := len(source)
	i := 0
	var pendingHeredocs []heredocSpec

	for i < n {
		c := source[i]

		// Handle pending heredoc bodies immediately after newline
		if c == '\n' && len(pendingHeredocs) > 0 {
			if err := em.emit(TokenWhitespace, i, i+1); err != nil {
				return nil, err
			}
			i++
			for len(pendingHeredocs) > 0 && i < n {
				hd := pendingHeredocs[0]
				pendingHeredocs = pendingHeredocs[1:]
				bodyStart := i
				for i < n {
					lineStart := i
					for i < n && source[i] != '\n' {
						i++
					}
					line := strings.TrimSuffix(source[lineStart:i], "\r")
					checkLine := line
					if hd.stripTabs {
						checkLine = strings.TrimLeft(checkLine, "\t")
					}
					if checkLine == hd.delim {
						if lineStart > bodyStart {
							if err := em.emit(TokenString, bodyStart, lineStart); err != nil {
								return nil, err
							}
						}
						if err := em.emit(TokenDirective, lineStart, i); err != nil {
							return nil, err
						}
						if i < n && source[i] == '\n' {
							if err := em.emit(TokenWhitespace, i, i+1); err != nil {
								return nil, err
							}
							i++
						}
						bodyStart = i
						break
					}
					if i < n && source[i] == '\n' {
						i++
					}
				}
				if i > bodyStart {
					if err := em.emit(TokenString, bodyStart, i); err != nil {
						return nil, err
					}
				}
			}
			continue
		}

		// Whitespace
		if isASCIIWhitespace(c) {
			start := i
			for i < n && isASCIIWhitespace(source[i]) && !(source[i] == '\n' && len(pendingHeredocs) > 0) {
				i++
			}
			if err := em.emit(TokenWhitespace, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Shebang or comment (# at start of file or after whitespace/operator/punctuation)
		if c == '#' && (i == 0 || isShellCommentBoundary(source[i-1])) {
			start := i
			for i < n && source[i] != '\n' {
				i++
			}
			kind := TokenComment
			if start == 0 && strings.HasPrefix(source, "#!") {
				kind = TokenDirective
			}
			if err := em.emit(kind, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Heredoc operator << or <<-
		if c == '<' && i+1 < n && source[i+1] == '<' && (i+2 >= n || source[i+2] != '<') {
			opStart := i
			i += 2
			stripTabs := false
			if i < n && source[i] == '-' {
				stripTabs = true
				i++
			}
			if err := em.emit(TokenOperator, opStart, i); err != nil {
				return nil, err
			}
			// Skip horizontal whitespace before delimiter
			wsStart := i
			for i < n && (source[i] == ' ' || source[i] == '\t') {
				i++
			}
			if i > wsStart {
				if err := em.emit(TokenWhitespace, wsStart, i); err != nil {
					return nil, err
				}
			}
			delimStart := i
			delim := ""
			if i < n && (source[i] == '\'' || source[i] == '"') {
				q := source[i]
				i++
				dStart := i
				for i < n && source[i] != q && source[i] != '\n' {
					i++
				}
				delim = source[dStart:i]
				if i < n && source[i] == q {
					i++
				}
			} else {
				for i < n && !isASCIIWhitespace(source[i]) && source[i] != ';' && source[i] != '&' && source[i] != '|' {
					i++
				}
				delim = strings.TrimPrefix(source[delimStart:i], "\\")
			}
			if i > delimStart && delim != "" {
				if err := em.emit(TokenDirective, delimStart, i); err != nil {
					return nil, err
				}
				pendingHeredocs = append(pendingHeredocs, heredocSpec{delim: delim, stripTabs: stripTabs})
			}
			continue
		}

		// Single-quoted raw string
		if c == '\'' {
			start := i
			i++
			for i < n && source[i] != '\'' {
				i++
			}
			if i < n {
				i++
			}
			if err := em.emit(TokenString, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Double-quoted shell string with variable & escape highlighting
		if c == '"' {
			nextI, err := scanShellDoubleQuoted(em, source, i, n)
			if err != nil {
				return nil, err
			}
			i = nextI
			continue
		}

		// Variables $VAR, ${VAR}, $(...), $((...)), $'...'
		if c == '$' {
			if i+1 < n && source[i+1] == '\'' {
				if err := em.emit(TokenOperator, i, i+1); err != nil {
					return nil, err
				}
				nextI, err := emitQuotedLiteralWithEscapes(em, source, i+1, '\'', false)
				if err != nil {
					return nil, err
				}
				i = nextI
				continue
			}
			varEnd := scanShellVariable(source, i, n)
			if varEnd > i+1 {
				if err := em.emit(TokenVariable, i, varEnd); err != nil {
					return nil, err
				}
				i = varEnd
				continue
			}
		}

		// CLI Flags (-v, --flag=val) when preceded by whitespace
		if c == '-' && (i == 0 || isASCIIWhitespace(source[i-1])) && i+1 < n && !isASCIIWhitespace(source[i+1]) && source[i+1] != '-' ||
			(c == '-' && (i == 0 || isASCIIWhitespace(source[i-1])) && i+2 < n && source[i+1] == '-' && isIdentStartByte(source[i+2])) {
			start := i
			i++
			if i < n && source[i] == '-' {
				i++
			}
			for i < n && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			if err := em.emit(TokenAttribute, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Numbers
		if isASCIIDigit(c) {
			// Check file descriptor redirection like 2>&1
			if i+2 < n && (source[i+1] == '>' || source[i+1] == '<') {
				start := i
				i++
				for i < n && (source[i] == '>' || source[i] == '<' || source[i] == '&' || isASCIIDigit(source[i])) {
					i++
				}
				if err := em.emit(TokenOperator, start, i); err != nil {
					return nil, err
				}
				continue
			}
			start := i
			for i < n && (isASCIIDigit(source[i]) || source[i] == '.') {
				i++
			}
			if err := em.emit(TokenNumber, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Words / Identifiers / Assignments
		if isIdentStartByte(c) {
			start := i
			for i < n && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			word := source[start:i]
			// Variable assignment FOO=bar
			if i < n && source[i] == '=' && !strings.Contains(word, "-") {
				if err := em.emit(TokenVariable, start, i); err != nil {
					return nil, err
				}
				continue
			}
			kind := TokenIdentifier
			if _, ok := shellKeywords[word]; ok {
				kind = TokenKeyword
			} else if _, ok := shellBuiltins[word]; ok {
				kind = TokenBuiltin
			}
			if err := em.emit(kind, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Shell operators
		if opLen := matchShellOperator(source[i:]); opLen > 0 {
			if err := em.emit(TokenOperator, i, i+opLen); err != nil {
				return nil, err
			}
			i += opLen
			continue
		}

		// Punctuation
		if isPunctuationByte(c) {
			if err := em.emit(TokenPunctuation, i, i+1); err != nil {
				return nil, err
			}
			i++
			continue
		}

		_, width := utf8.DecodeRuneInString(source[i:])
		if width <= 0 {
			width = 1
		}
		if err := em.emit(TokenText, i, i+width); err != nil {
			return nil, err
		}
		i += width
	}

	return em.finish()
}

type heredocSpec struct {
	delim     string
	stripTabs bool
}

func isShellCommentBoundary(b byte) bool {
	return isASCIIWhitespace(b) || b == ';' || b == '&' || b == '|' || b == '(' || b == '{'
}

func scanShellDoubleQuoted(em *tokenEmitter, source string, start, n int) (int, error) {
	segStart := start
	i := start + 1
	for i < n {
		c := source[i]
		if c == '\\' && i+1 < n {
			if i > segStart {
				if err := em.emit(TokenString, segStart, i); err != nil {
					return 0, err
				}
			}
			if err := em.emit(TokenStringEscape, i, i+2); err != nil {
				return 0, err
			}
			i += 2
			segStart = i
			continue
		}
		if c == '$' {
			varEnd := scanShellVariable(source, i, n)
			if varEnd > i+1 {
				if i > segStart {
					if err := em.emit(TokenString, segStart, i); err != nil {
						return 0, err
					}
				}
				if err := em.emit(TokenVariable, i, varEnd); err != nil {
					return 0, err
				}
				i = varEnd
				segStart = i
				continue
			}
		}
		if c == '"' {
			i++
			if err := em.emit(TokenString, segStart, i); err != nil {
				return 0, err
			}
			return i, nil
		}
		i++
	}
	if i > segStart {
		if err := em.emit(TokenString, segStart, i); err != nil {
			return 0, err
		}
	}
	return i, nil
}

func scanShellVariable(source string, start, n int) int {
	if start+1 >= n || source[start] != '$' {
		return start
	}
	next := source[start+1]
	if next == '{' {
		i := start + 2
		depth := 1
		for i < n && depth > 0 {
			if source[i] == '{' {
				depth++
			} else if source[i] == '}' {
				depth--
			}
			i++
		}
		return i
	}
	if next == '(' {
		i := start + 2
		depth := 1
		for i < n && depth > 0 {
			if source[i] == '(' {
				depth++
			} else if source[i] == ')' {
				depth--
			}
			i++
		}
		return i
	}
	if isIdentStartByte(next) {
		i := start + 2
		for i < n && isIdentContinueByte(source[i]) {
			i++
		}
		return i
	}
	switch next {
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '@', '*', '#', '?', '-', '$', '!':
		return start + 2
	}
	return start + 1
}

func matchShellOperator(rem string) int {
	if len(rem) >= 3 {
		switch rem[:3] {
		case "<<<", "&>>", ";;&":
			return 3
		}
	}
	if len(rem) >= 2 {
		switch rem[:2] {
		case "&&", "||", ">>", "<<", "|&", "&>", ">&", "<&", ";;", "==", "!=":
			return 2
		}
	}
	switch rem[0] {
	case '|', '&', '>', '<', '=', '!':
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// 5. SQL Tokenizer
// ---------------------------------------------------------------------------

var (
	sqlDeclKeywords = map[string]struct{}{
		"CREATE": {}, "ALTER": {}, "DROP": {}, "TABLE": {}, "VIEW": {},
		"INDEX": {}, "SCHEMA": {}, "DATABASE": {}, "TRIGGER": {}, "PROCEDURE": {},
		"FUNCTION": {}, "SEQUENCE": {}, "EXTENSION": {}, "TYPE": {},
	}
	sqlKeywords = map[string]struct{}{
		"SELECT": {}, "FROM": {}, "WHERE": {}, "JOIN": {}, "LEFT": {},
		"RIGHT": {}, "INNER": {}, "OUTER": {}, "FULL": {}, "CROSS": {},
		"ON": {}, "USING": {}, "GROUP": {}, "BY": {}, "HAVING": {},
		"ORDER": {}, "ASC": {}, "DESC": {}, "NULLS": {}, "FIRST": {}, "LAST": {},
		"LIMIT": {}, "OFFSET": {}, "FETCH": {}, "NEXT": {}, "ROWS": {}, "ONLY": {},
		"INSERT": {}, "INTO": {}, "VALUES": {}, "UPDATE": {}, "SET": {},
		"DELETE": {}, "TRUNCATE": {}, "MERGE": {}, "RETURNING": {},
		"WITH": {}, "RECURSIVE": {}, "AS": {}, "DISTINCT": {}, "ALL": {},
		"UNION": {}, "INTERSECT": {}, "EXCEPT": {}, "CASE": {}, "WHEN": {},
		"THEN": {}, "ELSE": {}, "END": {}, "EXISTS": {}, "IN": {},
		"BETWEEN": {}, "LIKE": {}, "ILIKE": {}, "SIMILAR": {}, "TO": {},
		"IS": {}, "NOT": {}, "AND": {}, "OR": {}, "XOR": {},
		"CONFLICT": {}, "DO": {}, "NOTHING": {}, "BEGIN": {}, "COMMIT": {},
		"ROLLBACK": {}, "SAVEPOINT": {}, "TRANSACTION": {}, "ISOLATION": {},
		"LEVEL": {}, "SERIALIZABLE": {}, "PRIMARY": {}, "KEY": {},
		"FOREIGN": {}, "REFERENCES": {}, "UNIQUE": {}, "CHECK": {},
		"DEFAULT": {}, "CONSTRAINT": {}, "CASCADE": {}, "RESTRICT": {},
		"ADD": {}, "COLUMN": {}, "RENAME": {}, "IF": {}, "EXPLAIN": {},
		"ANALYZE": {}, "VACUUM": {}, "GRANT": {}, "REVOKE": {}, "LOCK": {},
		"FOR": {}, "SHARE": {}, "NOWAIT": {}, "SKIP": {}, "LOCKED": {},
		"OVER": {}, "PARTITION": {}, "WINDOW": {}, "FILTER": {}, "LATERAL": {},
	}
	sqlTypeKeywords = map[string]struct{}{
		"INT": {}, "INTEGER": {}, "BIGINT": {}, "SMALLINT": {}, "TINYINT": {},
		"SERIAL": {}, "BIGSERIAL": {}, "TEXT": {}, "VARCHAR": {}, "CHAR": {},
		"CHARACTER": {}, "VARYING": {}, "NVARCHAR": {}, "BOOLEAN": {}, "BOOL": {},
		"DATE": {}, "TIME": {}, "TIMESTAMP": {}, "TIMESTAMPTZ": {}, "INTERVAL": {},
		"UUID": {}, "JSON": {}, "JSONB": {}, "XML": {}, "BYTEA": {}, "BLOB": {},
		"NUMERIC": {}, "DECIMAL": {}, "REAL": {}, "FLOAT": {}, "DOUBLE": {},
		"PRECISION": {}, "MONEY": {}, "INET": {}, "CIDR": {}, "ARRAY": {},
	}
	sqlConstKeywords = map[string]struct{}{
		"TRUE": {}, "FALSE": {}, "NULL": {}, "CURRENT_TIMESTAMP": {},
		"CURRENT_DATE": {}, "CURRENT_TIME": {}, "CURRENT_USER": {},
	}
	sqlBuiltins = map[string]struct{}{
		"COUNT": {}, "SUM": {}, "AVG": {}, "MIN": {}, "MAX": {},
		"COALESCE": {}, "NULLIF": {}, "CAST": {}, "EXTRACT": {},
		"LOWER": {}, "UPPER": {}, "TRIM": {}, "LENGTH": {}, "SUBSTRING": {},
		"CONCAT": {}, "REPLACE": {}, "NOW": {}, "DATE_TRUNC": {},
		"ROW_NUMBER": {}, "RANK": {}, "DENSE_RANK": {}, "LAG": {}, "LEAD": {},
		"JSON_BUILD_OBJECT": {}, "JSONB_BUILD_OBJECT": {}, "ARRAY_AGG": {}, "STRING_AGG": {},
	}
)

func tokenizeSQL(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "sql", limits)
	n := len(source)
	i := 0

	for i < n {
		c := source[i]

		// Whitespace
		if isASCIIWhitespace(c) {
			start := i
			for i < n && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emit(TokenWhitespace, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// SQL line comment -- ...
		if c == '-' && i+1 < n && source[i+1] == '-' {
			start := i
			i += 2
			for i < n && source[i] != '\n' {
				i++
			}
			if err := em.emit(TokenComment, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// SQL block comment /* ... */
		if c == '/' && i+1 < n && source[i+1] == '*' {
			start := i
			i += 2
			for i < n {
				if source[i] == '*' && i+1 < n && source[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			if err := em.emit(TokenComment, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Single-quoted SQL string '...' with '' doubled escape
		if c == '\'' {
			segStart := i
			i++
			for i < n {
				if source[i] == '\'' {
					if i+1 < n && source[i+1] == '\'' {
						if i > segStart {
							if err := em.emit(TokenString, segStart, i); err != nil {
								return nil, err
							}
						}
						if err := em.emit(TokenStringEscape, i, i+2); err != nil {
							return nil, err
						}
						i += 2
						segStart = i
						continue
					}
					i++
					break
				}
				i++
			}
			if i > segStart {
				if err := em.emit(TokenString, segStart, i); err != nil {
					return nil, err
				}
			}
			continue
		}

		// Quoted identifiers: "...", `...`, [...]
		if c == '"' || c == '`' || c == '[' {
			closeChar := c
			if c == '[' {
				closeChar = ']'
			}
			start := i
			i++
			for i < n && source[i] != closeChar {
				i++
			}
			if i < n {
				i++
			}
			if err := em.emit(TokenIdentifier, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Positional parameters $1 or dollar-quoted string $$...$$
		if c == '$' {
			if i+1 < n && isASCIIDigit(source[i+1]) {
				start := i
				i++
				for i < n && isASCIIDigit(source[i]) {
					i++
				}
				if err := em.emit(TokenVariable, start, i); err != nil {
					return nil, err
				}
				continue
			}
			if i+1 < n && source[i+1] == '$' {
				start := i
				i += 2
				for i < n {
					if source[i] == '$' && i+1 < n && source[i+1] == '$' {
						i += 2
						break
					}
					i++
				}
				if err := em.emit(TokenString, start, i); err != nil {
					return nil, err
				}
				continue
			}
		}

		// Named bind parameters :param or @param or ?
		if c == '?' {
			if err := em.emit(TokenVariable, i, i+1); err != nil {
				return nil, err
			}
			i++
			continue
		}
		if (c == ':' || c == '@') && i+1 < n && isIdentStartByte(source[i+1]) && (c != ':' || i == 0 || source[i-1] != ':') {
			start := i
			i++
			i = scanUnicodeIdentifier(source, i)
			if err := em.emit(TokenVariable, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Numbers
		if isASCIIDigit(c) {
			start := i
			i = scanNumberLiteral(source, i)
			if err := em.emit(TokenNumber, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Words / Keywords
		if isIdentStartByte(c) {
			start := i
			i = scanUnicodeIdentifier(source, i)
			word := source[start:i]
			upper := strings.ToUpper(word)
			kind := TokenIdentifier
			if _, ok := sqlDeclKeywords[upper]; ok {
				kind = TokenKeywordDeclaration
			} else if _, ok := sqlKeywords[upper]; ok {
				kind = TokenKeyword
			} else if _, ok := sqlTypeKeywords[upper]; ok {
				kind = TokenKeywordType
			} else if _, ok := sqlConstKeywords[upper]; ok {
				kind = TokenKeywordConstant
			} else if _, ok := sqlBuiltins[upper]; ok {
				kind = TokenBuiltin
			} else if peekNonSpaceByte(source, i) == '(' {
				kind = TokenFunction
			}
			if err := em.emit(kind, start, i); err != nil {
				return nil, err
			}
			continue
		}

		// Operators (::, !=, <>, <=, >=, ||, ->, ->>, etc.)
		if opLen := matchSQLOperator(source[i:]); opLen > 0 {
			if err := em.emit(TokenOperator, i, i+opLen); err != nil {
				return nil, err
			}
			i += opLen
			continue
		}

		// Punctuation
		if isPunctuationByte(c) {
			if err := em.emit(TokenPunctuation, i, i+1); err != nil {
				return nil, err
			}
			i++
			continue
		}

		_, width := utf8.DecodeRuneInString(source[i:])
		if width <= 0 {
			width = 1
		}
		if err := em.emit(TokenText, i, i+width); err != nil {
			return nil, err
		}
		i += width
	}

	return em.finish()
}

func matchSQLOperator(rem string) int {
	if len(rem) >= 3 {
		switch rem[:3] {
		case "->>", "#>>":
			return 3
		}
	}
	if len(rem) >= 2 {
		switch rem[:2] {
		case "::", "<>", "!=", "<=", ">=", "||", "->", "#>", "@>", "<@":
			return 2
		}
	}
	switch rem[0] {
	case '=', '<', '>', '+', '-', '*', '/', '%', '|', '&', '^', '~', '!':
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// Shared Lexical Scanning Helpers
// ---------------------------------------------------------------------------

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isIdentStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b >= 0x80
}

func isIdentContinueByte(b byte) bool {
	return isIdentStartByte(b) || isASCIIDigit(b)
}

func isPunctuationByte(b byte) bool {
	switch b {
	case '(', ')', '[', ']', '{', '}', ',', ';', ':', '.':
		return true
	default:
		return false
	}
}

func scanUnicodeIdentifier(source string, start int) int {
	return scanUnicodeIdentifierBounded(source, start, len(source))
}

func scanUnicodeIdentifierBounded(source string, start, endIdx int) int {
	i := start
	for i < endIdx {
		b := source[i]
		if b < 0x80 {
			if !isIdentContinueByte(b) {
				break
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(source[i:endIdx])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			break
		}
		i += w
	}
	return i
}

func scanJSIdentifierBounded(source string, start, endIdx int) int {
	i := start
	for i < endIdx {
		b := source[i]
		if b < 0x80 {
			if !isIdentContinueByte(b) && b != '$' {
				break
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(source[i:endIdx])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' {
			break
		}
		i += w
	}
	return i
}

func scanNumberLiteral(source string, start int) int {
	return scanNumberLiteralBounded(source, start, len(source))
}

func scanNumberLiteralBounded(source string, start, endIdx int) int {
	i := start
	if i+1 < endIdx && source[i] == '0' {
		switch source[i+1] {
		case 'x', 'X':
			i += 2
			for i < endIdx && (isHexDigit(source[i]) || source[i] == '_') {
				i++
			}
			return i
		case 'b', 'B':
			i += 2
			for i < endIdx && (source[i] == '0' || source[i] == '1' || source[i] == '_') {
				i++
			}
			return i
		case 'o', 'O':
			i += 2
			for i < endIdx && ((source[i] >= '0' && source[i] <= '7') || source[i] == '_') {
				i++
			}
			return i
		}
	}
	for i < endIdx && (isASCIIDigit(source[i]) || source[i] == '_') {
		i++
	}
	if i < endIdx && source[i] == '.' {
		// Check not '..' range operator
		if i+1 >= endIdx || source[i+1] != '.' {
			i++
			for i < endIdx && (isASCIIDigit(source[i]) || source[i] == '_') {
				i++
			}
		}
	}
	if i < endIdx && (source[i] == 'e' || source[i] == 'E') {
		i++
		if i < endIdx && (source[i] == '+' || source[i] == '-') {
			i++
		}
		for i < endIdx && (isASCIIDigit(source[i]) || source[i] == '_') {
			i++
		}
	}
	if i < endIdx && source[i] == 'i' {
		i++
	}
	return i
}

func emitQuotedLiteralWithEscapes(em *tokenEmitter, source string, start int, quote byte, allowMultiline bool) (int, error) {
	return emitQuotedLiteralWithEscapesLang(em, source, start, len(source), quote, allowMultiline, em.lang)
}

func emitQuotedLiteralWithEscapesLang(em *tokenEmitter, source string, start, endIdx int, quote byte, allowMultiline bool, lang string) (int, error) {
	segStart := start
	i := start + 1
	for i < endIdx {
		c := source[i]
		if c == '\\' && i+1 < endIdx {
			if i > segStart {
				if err := em.emitWithLang(TokenString, segStart, i, lang); err != nil {
					return 0, err
				}
			}
			escEnd := scanEscapeEnd(source, i, endIdx)
			if err := em.emitWithLang(TokenStringEscape, i, escEnd, lang); err != nil {
				return 0, err
			}
			i = escEnd
			segStart = i
			continue
		}
		if c == quote {
			i++
			if err := em.emitWithLang(TokenString, segStart, i, lang); err != nil {
				return 0, err
			}
			return i, nil
		}
		if !allowMultiline && c == '\n' {
			break
		}
		i++
	}
	if i > segStart {
		if err := em.emitWithLang(TokenString, segStart, i, lang); err != nil {
			return 0, err
		}
	}
	return i, nil
}

func scanEscapeEnd(source string, start, endIdx int) int {
	if start+1 >= endIdx {
		return endIdx
	}
	next := source[start+1]
	switch next {
	case 'x':
		end := start + 2
		for k := 0; k < 2 && end < endIdx && isHexDigit(source[end]); k++ {
			end++
		}
		return end
	case 'u':
		end := start + 2
		if end < endIdx && source[end] == '{' {
			end++
			for end < endIdx && isHexDigit(source[end]) {
				end++
			}
			if end < endIdx && source[end] == '}' {
				end++
			}
			return end
		}
		for k := 0; k < 4 && end < endIdx && isHexDigit(source[end]); k++ {
			end++
		}
		return end
	case 'U':
		end := start + 2
		for k := 0; k < 8 && end < endIdx && isHexDigit(source[end]); k++ {
			end++
		}
		return end
	case '0', '1', '2', '3', '4', '5', '6', '7':
		end := start + 2
		for k := 0; k < 2 && end < endIdx && source[end] >= '0' && source[end] <= '7'; k++ {
			end++
		}
		return end
	default:
		_, w := utf8.DecodeRuneInString(source[start+1 : endIdx])
		if w <= 0 {
			w = 1
		}
		return start + 1 + w
	}
}

func scanQuotedStringEnd(source string, start, endIdx int, quote byte) int {
	i := start + 1
	for i < endIdx {
		if source[i] == '\\' {
			i += 2
			continue
		}
		if source[i] == quote {
			return i + 1
		}
		if source[i] == '\n' {
			return i
		}
		i++
	}
	return i
}

func peekNonSpaceByte(source string, pos int) byte {
	return peekNonSpaceByteBounded(source, pos, len(source))
}

func peekNonSpaceByteBounded(source string, pos, endIdx int) byte {
	for i := pos; i < endIdx; i++ {
		if source[i] != ' ' && source[i] != '\t' {
			return source[i]
		}
	}
	return 0
}
