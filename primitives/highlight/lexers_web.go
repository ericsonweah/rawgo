package highlight

import (
	"context"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// 1. CSS Tokenizer
// ---------------------------------------------------------------------------

var (
	cssValueKeywords = map[string]struct{}{
		"none": {}, "auto": {}, "inherit": {}, "initial": {}, "unset": {}, "revert": {},
		"solid": {}, "dashed": {}, "dotted": {}, "double": {}, "hidden": {}, "visible": {},
		"block": {}, "inline": {}, "inline-block": {}, "flex": {}, "inline-flex": {},
		"grid": {}, "inline-grid": {}, "contents": {}, "table": {}, "flow-root": {},
		"relative": {}, "absolute": {}, "fixed": {}, "sticky": {}, "static": {},
		"row": {}, "column": {}, "wrap": {}, "nowrap": {}, "center": {}, "start": {},
		"end": {}, "flex-start": {}, "flex-end": {}, "space-between": {}, "space-around": {},
		"stretch": {}, "baseline": {}, "normal": {}, "bold": {}, "italic": {},
		"underline": {}, "uppercase": {}, "lowercase": {}, "capitalize": {},
		"pointer": {}, "default": {}, "not-allowed": {}, "text": {}, "grab": {},
		"transparent": {}, "currentcolor": {}, "white": {}, "black": {},
		"light": {}, "dark": {}, "thin": {}, "medium": {}, "thick": {},
		" smooth": {}, " crisp-edges": {}, "break-word": {}, "pre": {}, "pre-wrap": {},
		"scroll": {}, "clip": {}, "both": {}, "infinite": {}, "ease": {}, "linear": {},
		"ease-in": {}, "ease-out": {}, "ease-in-out": {}, "border-box": {}, "content-box": {},
		" active": {}, "high": {}, "low": {}, "canvas": {}, "canvastext": {},
		"highlight": {}, "highlighttext": {}, "linktext": {}, "graytext": {}, "buttontext": {},
	}
	cssAtRuleBodyHasRules = map[string]struct{}{
		"@media": {}, "@supports": {}, "@layer": {}, "@container": {},
		"@ scope": {}, "@keyframes": {}, "@-webkit-keyframes": {}, "@starting-style": {},
	}
)

func tokenizeCSS(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "css", limits)
	if err := scanCSSRange(em, source, 0, len(source)); err != nil {
		return nil, err
	}
	return em.finish()
}

func scanCSSRange(em *tokenEmitter, source string, startIdx, endIdx int) error {
	i := startIdx
	inValue := false
	parenDepth := 0

	for i < endIdx {
		c := source[i]

		// Whitespace
		if isASCIIWhitespace(c) {
			start := i
			for i < endIdx && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emitWithLang(TokenWhitespace, start, i, "css"); err != nil {
				return err
			}
			continue
		}

		// Block comment /* ... */
		if c == '/' && i+1 < endIdx && source[i+1] == '*' {
			start := i
			i += 2
			for i < endIdx {
				if source[i] == '*' && i+1 < endIdx && source[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			if err := em.emitWithLang(TokenComment, start, i, "css"); err != nil {
				return err
			}
			continue
		}

		// Quoted string "..." or '...'
		if c == '"' || c == '\'' {
			nextI, err := emitQuotedLiteralWithEscapesLang(em, source, i, endIdx, c, false, "css")
			if err != nil {
				return err
			}
			i = nextI
			continue
		}

		// At-rule @media, @supports, @layer, @keyframes, etc.
		if c == '@' {
			start := i
			i++
			for i < endIdx && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			if err := em.emitWithLang(TokenDirective, start, i, "css"); err != nil {
				return err
			}
			inValue = false
			continue
		}

		// !important modifier
		if c == '!' {
			start := i
			i++
			for i < endIdx && (source[i] == ' ' || source[i] == '\t') {
				i++
			}
			wordStart := i
			for i < endIdx && isIdentContinueByte(source[i]) {
				i++
			}
			if strings.EqualFold(source[wordStart:i], "important") {
				if err := em.emitWithLang(TokenKeyword, start, i, "css"); err != nil {
					return err
				}
				continue
			}
			if err := em.emitWithLang(TokenOperator, start, start+1, "css"); err != nil {
				return err
			}
			i = start + 1
			continue
		}

		// Custom property --var-name
		if c == '-' && i+1 < endIdx && source[i+1] == '-' {
			start := i
			i += 2
			for i < endIdx && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			if err := em.emitWithLang(TokenVariable, start, i, "css"); err != nil {
				return err
			}
			continue
		}

		// Hex color vs ID selector (#...)
		if c == '#' {
			start := i
			i++
			for i < endIdx && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			tokenStr := source[start+1 : i]
			kind := TokenSelector
			if inValue && isAllHex(tokenStr) && (len(tokenStr) == 3 || len(tokenStr) == 4 || len(tokenStr) == 6 || len(tokenStr) == 8) {
				kind = TokenNumber
			}
			if err := em.emitWithLang(kind, start, i, "css"); err != nil {
				return err
			}
			continue
		}

		// Numeric value with optional CSS unit (e.g., 24px, 1.5rem, 100%, -4px)
		if isASCIIDigit(c) || ((c == '.' || c == '-' || c == '+') && i+1 < endIdx && isASCIIDigit(source[i+1]) && inValue) {
			start := i
			if c == '-' || c == '+' {
				i++
			}
			for i < endIdx && isASCIIDigit(source[i]) {
				i++
			}
			if i < endIdx && source[i] == '.' && i+1 < endIdx && isASCIIDigit(source[i+1]) {
				i++
				for i < endIdx && isASCIIDigit(source[i]) {
					i++
				}
			}
			// Optional unit (% or letters like px, rem, em, vh, vw, dvh, s, ms, deg, fr)
			if i < endIdx && source[i] == '%' {
				i++
			} else {
				for i < endIdx && ((source[i] >= 'a' && source[i] <= 'z') || (source[i] >= 'A' && source[i] <= 'Z')) {
					i++
				}
			}
			if err := em.emitWithLang(TokenNumber, start, i, "css"); err != nil {
				return err
			}
			continue
		}

		// Class selector .class-name or pseudo-selector :hover / ::before
		if !inValue && (c == '.' || c == ':') {
			start := i
			i++
			if c == ':' && i < endIdx && source[i] == ':' {
				i++
			}
			for i < endIdx && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			if i > start+1 || c == '.' {
				if err := em.emitWithLang(TokenSelector, start, i, "css"); err != nil {
					return err
				}
				continue
			}
			// Bare ':' after property name transitions into property value mode
			if err := em.emitWithLang(TokenPunctuation, start, i, "css"); err != nil {
				return err
			}
			inValue = true
			continue
		}

		// Punctuation and block transitions
		switch c {
		case '{':
			inValue = false
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case '}':
			inValue = false
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case ';':
			if parenDepth == 0 {
				inValue = false
			}
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case ':':
			if parenDepth == 0 {
				inValue = true
			}
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case '(':
			parenDepth++
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case ',', '[', ']':
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		case '>', '+', '~', '*', '=', '/', '|':
			if err := em.emitWithLang(TokenOperator, i, i+1, "css"); err != nil {
				return err
			}
			i++
			continue
		}

		// CSS Identifiers (property names, functions, selectors, or value keywords)
		if isIdentStartByte(c) || c == '-' {
			start := i
			for i < endIdx && (isIdentContinueByte(source[i]) || source[i] == '-') {
				i++
			}
			word := source[start:i]
			lowerWord := strings.ToLower(word)
			nextNonSpace := peekNonSpaceByteBounded(source, i, endIdx)

			var kind TokenKind
			switch {
			case i < endIdx && source[i] == '(':
				kind = TokenFunction
			case !inValue && nextNonSpace == ':' && !isCSSSelectorFollowedByBrace(source, i, endIdx):
				kind = TokenProperty
			case inValue:
				if _, ok := cssValueKeywords[lowerWord]; ok {
					kind = TokenKeywordConstant
				} else {
					kind = TokenIdentifier
				}
			default:
				kind = TokenSelector
			}
			if err := em.emitWithLang(kind, start, i, "css"); err != nil {
				return err
			}
			continue
		}

		_, width := utf8.DecodeRuneInString(source[i:endIdx])
		if width <= 0 {
			width = 1
		}
		if err := em.emitWithLang(TokenText, i, i+width, "css"); err != nil {
			return err
		}
		i += width
	}

	return nil
}

func isAllHex(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isHexDigit(s[i]) {
			return false
		}
	}
	return true
}

// isCSSSelectorFollowedByBrace distinguishes `a:hover { color: red; }` (where `a` is followed by `:hover {`)
// from `color: red;` (where `color` is followed by `: red;`).
func isCSSSelectorFollowedByBrace(source string, pos, endIdx int) bool {
	// Find the ':'
	i := pos
	for i < endIdx && (source[i] == ' ' || source[i] == '\t') {
		i++
	}
	if i >= endIdx || source[i] != ':' {
		return false
	}
	// If there is no space after ':' and it's followed by a pseudo-class and then '{' before ';', it's a selector!
	if i+1 < endIdx && (source[i+1] == ':' || isIdentStartByte(source[i+1])) {
		for j := i + 1; j < endIdx; j++ {
			if source[j] == ';' || source[j] == '}' {
				return false
			}
			if source[j] == '{' {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 2. HTML (+ Embedded <script> JS, <style> CSS, and RawGo Blade) Tokenizer
// ---------------------------------------------------------------------------

var bladeDirectives = map[string]struct{}{
	"@if": {}, "@elseif": {}, "@else": {}, "@endif": {},
	"@unless": {}, "@endunless": {}, "@isset": {}, "@endisset": {},
	"@empty": {}, "@endempty": {}, "@auth": {}, "@endauth": {},
	"@guest": {}, "@endguest": {}, "@switch": {}, "@case": {},
	"@break": {}, "@default": {}, "@endswitch": {},
	"@for": {}, "@endfor": {}, "@foreach": {}, "@endforeach": {},
	"@forelse": {}, "@endforelse": {}, "@while": {}, "@endwhile": {},
	"@continue": {}, "@include": {}, "@extends": {}, "@section": {},
	"@endsection": {}, "@yield": {}, "@parent": {}, "@show": {},
	"@component": {}, "@endcomponent": {}, "@slot": {}, "@endslot": {},
	"@push": {}, "@endpush": {}, "@stack": {}, "@prepend": {}, "@endprepend": {},
	"@csrf": {}, "@method": {}, "@error": {}, "@enderror": {},
	"@verbatim": {}, "@endverbatim": {}, "@live": {}, "@props": {},
}

func tokenizeHTML(ctx context.Context, source string, limits Limits) ([]Token, error) {
	em := newTokenEmitter(ctx, source, "html", limits)
	n := len(source)
	i := 0

	for i < n {
		c := source[i]

		// Whitespace outside tags
		if isASCIIWhitespace(c) {
			start := i
			for i < n && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emitWithLang(TokenWhitespace, start, i, "html"); err != nil {
				return nil, err
			}
			continue
		}

		// RawGo Blade comment {{-- ... --}}
		if strings.HasPrefix(source[i:], "{{--") {
			start := i
			endRel := strings.Index(source[i+4:], "--}}")
			if endRel >= 0 {
				i += 4 + endRel + 4
			} else {
				i = n
			}
			if err := em.emitWithLang(TokenComment, start, i, "html"); err != nil {
				return nil, err
			}
			continue
		}

		// RawGo Blade raw interpolation {!! ... !!}
		if strings.HasPrefix(source[i:], "{!!") {
			nextI, err := scanBladeExpression(em, source, i, n, "{!!", "!!}")
			if err != nil {
				return nil, err
			}
			i = nextI
			continue
		}

		// RawGo Blade escaped interpolation {{ ... }}
		if strings.HasPrefix(source[i:], "{{") {
			nextI, err := scanBladeExpression(em, source, i, n, "{{", "}}")
			if err != nil {
				return nil, err
			}
			i = nextI
			continue
		}

		// RawGo Blade @directive
		if c == '@' && i+1 < n && isIdentStartByte(source[i+1]) {
			start := i
			j := i + 1
			for j < n && isIdentContinueByte(source[j]) {
				j++
			}
			dirWord := strings.ToLower(source[start:j])
			if _, ok := bladeDirectives[dirWord]; ok {
				if err := em.emitWithLang(TokenDirective, start, j, "html"); err != nil {
					return nil, err
				}
				i = j
				// If immediately followed by '(...)', tokenize the parenthesized expression
				if i < n && source[i] == '(' {
					closeParen := findMatchingParen(source, i, n)
					if err := em.emitWithLang(TokenPunctuation, i, i+1, "html"); err != nil {
						return nil, err
					}
					if closeParen > i+1 {
						if err := scanJavaScriptRange(em, source, i+1, closeParen, 1); err != nil {
							return nil, err
						}
					}
					if closeParen < n && source[closeParen] == ')' {
						if err := em.emitWithLang(TokenPunctuation, closeParen, closeParen+1, "html"); err != nil {
							return nil, err
						}
						i = closeParen + 1
					} else {
						i = closeParen
					}
				}
				continue
			}
		}

		// HTML comment <!-- ... -->
		if strings.HasPrefix(source[i:], "<!--") {
			start := i
			endRel := strings.Index(source[i+4:], "-->")
			if endRel >= 0 {
				i += 4 + endRel + 3
			} else {
				i = n
			}
			if err := em.emitWithLang(TokenComment, start, i, "html"); err != nil {
				return nil, err
			}
			continue
		}

		// DOCTYPE or CDATA <!DOCTYPE ...> / <![CDATA[...]]>
		if strings.HasPrefix(source[i:], "<!") || strings.HasPrefix(source[i:], "<?") {
			start := i
			if strings.HasPrefix(source[i:], "<![CDATA[") {
				endRel := strings.Index(source[i+9:], "]]>")
				if endRel >= 0 {
					i += 9 + endRel + 3
				} else {
					i = n
				}
			} else {
				for i < n && source[i] != '>' {
					i++
				}
				if i < n {
					i++
				}
			}
			if err := em.emitWithLang(TokenDirective, start, i, "html"); err != nil {
				return nil, err
			}
			continue
		}

		// HTML Tag <tag ...> or </tag>
		if c == '<' && i+1 < n && (source[i+1] == '/' || isIdentStartByte(source[i+1])) {
			nextI, tagName, isClosing, isSelfClosing, scriptType, err := scanHTMLTag(em, source, i, n)
			if err != nil {
				return nil, err
			}
			i = nextI

			// Check embedded <script> or <style> body
			if !isClosing && !isSelfClosing {
				lowerTag := strings.ToLower(tagName)
				if lowerTag == "script" {
					bodyEnd := findClosingHTMLTag(source, i, n, "script")
					if bodyEnd > i {
						lowerType := strings.ToLower(strings.TrimSpace(scriptType))
						if strings.Contains(lowerType, "json") || lowerType == "importmap" {
							if err := scanEmbeddedJSON(em, source, i, bodyEnd); err != nil {
								return nil, err
							}
						} else {
							if err := scanJavaScriptRange(em, source, i, bodyEnd, 1); err != nil {
								return nil, err
							}
						}
						i = bodyEnd
					}
				} else if lowerTag == "style" {
					bodyEnd := findClosingHTMLTag(source, i, n, "style")
					if bodyEnd > i {
						if err := scanCSSRange(em, source, i, bodyEnd); err != nil {
							return nil, err
						}
						i = bodyEnd
					}
				}
			}
			continue
		}

		// HTML character entity &amp; / &#123; / &#x1F;
		if c == '&' {
			if entEnd := scanHTMLEntity(source, i, n); entEnd > i {
				if err := em.emitWithLang(TokenStringEscape, i, entEnd, "html"); err != nil {
					return nil, err
				}
				i = entEnd
				continue
			}
		}

		// Ordinary text node up to next markup or template boundary
		start := i
		_, width := utf8.DecodeRuneInString(source[i:])
		if width <= 0 {
			width = 1
		}
		i += width
		for i < n {
			b := source[i]
			if b == '<' || b == '&' || b == '{' || b == '@' || isASCIIWhitespace(b) {
				break
			}
			_, w := utf8.DecodeRuneInString(source[i:])
			if w <= 0 {
				w = 1
			}
			i += w
		}
		if err := em.emitWithLang(TokenText, start, i, "html"); err != nil {
			return nil, err
		}
	}

	return em.finish()
}

func scanHTMLTag(em *tokenEmitter, source string, start, n int) (nextIdx int, tagName string, isClosing, isSelfClosing bool, scriptType string, err error) {
	i := start
	if i+1 < n && source[i+1] == '/' {
		isClosing = true
		if err := em.emitWithLang(TokenPunctuation, i, i+2, "html"); err != nil {
			return 0, "", false, false, "", err
		}
		i += 2
	} else {
		if err := em.emitWithLang(TokenPunctuation, i, i+1, "html"); err != nil {
			return 0, "", false, false, "", err
		}
		i++
	}

	// Scan tag name
	nameStart := i
	for i < n && (isIdentContinueByte(source[i]) || source[i] == '-' || source[i] == ':' || source[i] == '.') {
		i++
	}
	tagName = source[nameStart:i]
	if i > nameStart {
		if err := em.emitWithLang(TokenTag, nameStart, i, "html"); err != nil {
			return 0, "", false, false, "", err
		}
	}

	// Scan attributes until '>' or '/>'
	for i < n {
		if isASCIIWhitespace(source[i]) {
			wsStart := i
			for i < n && isASCIIWhitespace(source[i]) {
				i++
			}
			if err := em.emitWithLang(TokenWhitespace, wsStart, i, "html"); err != nil {
				return 0, "", false, false, "", err
			}
			continue
		}

		if source[i] == '>' {
			if err := em.emitWithLang(TokenPunctuation, i, i+1, "html"); err != nil {
				return 0, "", false, false, "", err
			}
			i++
			return i, tagName, isClosing, isSelfClosing, scriptType, nil
		}

		if source[i] == '/' && i+1 < n && source[i+1] == '>' {
			isSelfClosing = true
			if err := em.emitWithLang(TokenPunctuation, i, i+2, "html"); err != nil {
				return 0, "", false, false, "", err
			}
			i += 2
			return i, tagName, isClosing, isSelfClosing, scriptType, nil
		}

		// Blade expression inside tag attributes e.g. <div {{ $attrs }}>
		if strings.HasPrefix(source[i:], "{{") {
			nextI, err := scanBladeExpression(em, source, i, n, "{{", "}}")
			if err != nil {
				return 0, "", false, false, "", err
			}
			i = nextI
			continue
		}

		// Attribute name (including data-*, aria-*, @click, :bind, x-*)
		attrStart := i
		for i < n && !isASCIIWhitespace(source[i]) && source[i] != '=' && source[i] != '>' && source[i] != '/' && source[i] != '"' && source[i] != '\'' {
			i++
		}
		attrName := ""
		if i > attrStart {
			attrName = strings.ToLower(source[attrStart:i])
			if err := em.emitWithLang(TokenAttribute, attrStart, i, "html"); err != nil {
				return 0, "", false, false, "", err
			}
		}

		// Optional whitespace before '='
		wsStart := i
		for i < n && isASCIIWhitespace(source[i]) {
			i++
		}
		if i > wsStart {
			if err := em.emitWithLang(TokenWhitespace, wsStart, i, "html"); err != nil {
				return 0, "", false, false, "", err
			}
		}

		if i < n && source[i] == '=' {
			if err := em.emitWithLang(TokenOperator, i, i+1, "html"); err != nil {
				return 0, "", false, false, "", err
			}
			i++

			wsStart = i
			for i < n && isASCIIWhitespace(source[i]) {
				i++
			}
			if i > wsStart {
				if err := em.emitWithLang(TokenWhitespace, wsStart, i, "html"); err != nil {
					return 0, "", false, false, "", err
				}
			}

			if i < n && (source[i] == '"' || source[i] == '\'') {
				q := source[i]
				valStart := i
				i++
				for i < n && source[i] != q {
					i++
				}
				rawVal := source[valStart+1 : i]
				if i < n && source[i] == q {
					i++
				}
				if attrName == "type" {
					scriptType = rawVal
				}
				if err := em.emitWithLang(TokenString, valStart, i, "html"); err != nil {
					return 0, "", false, false, "", err
				}
			} else if i < n && source[i] != '>' {
				valStart := i
				for i < n && !isASCIIWhitespace(source[i]) && source[i] != '>' && !(source[i] == '/' && i+1 < n && source[i+1] == '>') {
					i++
				}
				if attrName == "type" {
					scriptType = source[valStart:i]
				}
				if err := em.emitWithLang(TokenString, valStart, i, "html"); err != nil {
					return 0, "", false, false, "", err
				}
			}
			continue
		}

		// If neither attribute nor '>' progressed, consume 1 byte safely
		if i == attrStart {
			if err := em.emitWithLang(TokenText, i, i+1, "html"); err != nil {
				return 0, "", false, false, "", err
			}
			i++
		}
	}

	return i, tagName, isClosing, isSelfClosing, scriptType, nil
}

func findClosingHTMLTag(source string, start, n int, tagName string) int {
	i := start
	targetLen := len(tagName)
	for i < n {
		if source[i] == '<' && i+2+targetLen <= n && source[i+1] == '/' {
			candidate := source[i+2 : i+2+targetLen]
			if strings.EqualFold(candidate, tagName) {
				after := i + 2 + targetLen
				if after == n || source[after] == '>' || isASCIIWhitespace(source[after]) {
					return i
				}
			}
		}
		i++
	}
	return n
}

func scanEmbeddedJSON(em *tokenEmitter, source string, start, endIdx int) error {
	subTokens, err := tokenizeJSON(em.ctx, source[start:endIdx], em.limits)
	if err != nil {
		return err
	}
	for _, tok := range subTokens {
		if err := em.emitWithLang(tok.Kind, start+tok.StartByte, start+tok.EndByte, "json"); err != nil {
			return err
		}
	}
	return nil
}

func scanBladeExpression(em *tokenEmitter, source string, start, n int, openDelim, closeDelim string) (int, error) {
	openLen := len(openDelim)
	closeLen := len(closeDelim)
	if err := em.emitWithLang(TokenTemplate, start, start+openLen, "html"); err != nil {
		return 0, err
	}
	i := start + openLen
	relClose := strings.Index(source[i:n], closeDelim)
	var exprEnd int
	hasClose := false
	if relClose >= 0 {
		exprEnd = i + relClose
		hasClose = true
	} else {
		exprEnd = n
	}
	if exprEnd > i {
		if err := scanJavaScriptRange(em, source, i, exprEnd, 1); err != nil {
			return 0, err
		}
	}
	i = exprEnd
	if hasClose {
		if err := em.emitWithLang(TokenTemplate, i, i+closeLen, "html"); err != nil {
			return 0, err
		}
		i += closeLen
	}
	return i, nil
}

func findMatchingParen(source string, openIdx, n int) int {
	depth := 0
	for i := openIdx; i < n; i++ {
		c := source[i]
		if c == '"' || c == '\'' {
			q := c
			i++
			for i < n && source[i] != q {
				if source[i] == '\\' {
					i++
				}
				i++
			}
			continue
		}
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return n
}

func scanHTMLEntity(source string, start, n int) int {
	if start+2 >= n || source[start] != '&' {
		return 0
	}
	i := start + 1
	if source[i] == '#' {
		i++
		if i < n && (source[i] == 'x' || source[i] == 'X') {
			i++
			digits := 0
			for i < n && isHexDigit(source[i]) && digits < 8 {
				i++
				digits++
			}
			if digits > 0 && i < n && source[i] == ';' {
				return i + 1
			}
			return 0
		}
		digits := 0
		for i < n && isASCIIDigit(source[i]) && digits < 8 {
			i++
			digits++
		}
		if digits > 0 && i < n && source[i] == ';' {
			return i + 1
		}
		return 0
	}
	letters := 0
	for i < n && ((source[i] >= 'a' && source[i] <= 'z') || (source[i] >= 'A' && source[i] <= 'Z') || isASCIIDigit(source[i])) && letters < 32 {
		i++
		letters++
	}
	if letters > 0 && i < n && source[i] == ';' {
		return i + 1
	}
	return 0
}
