package assets

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"
)

type spanReplacement struct {
	start     int
	end       int
	specifier string
	quote     byte // '"', '\'', '`', or 0 for unquoted CSS url(...)
	isCSS     bool
}

type scannedReferences struct {
	replacements []spanReplacement
	dependencies []string
	warnings     []ReferenceWarning
}

// splitSpecifierQueryFragment splits a URL/specifier into (basePath, queryAndFragment).
func splitSpecifierQueryFragment(spec string) (string, string) {
	qIdx := strings.IndexByte(spec, '?')
	hIdx := strings.IndexByte(spec, '#')
	cut := -1
	if qIdx >= 0 && hIdx >= 0 {
		if qIdx < hIdx {
			cut = qIdx
		} else {
			cut = hIdx
		}
	} else if qIdx >= 0 {
		cut = qIdx
	} else if hIdx >= 0 {
		cut = hIdx
	}
	if cut < 0 {
		return spec, ""
	}
	return spec[:cut], spec[cut:]
}

// isExternalOrSpecialSpecifier reports whether spec is an external URL, data URI, fragment-only reference,
// or bare ES module specifier that should not be resolved as a relative asset path.
func isExternalOrSpecialSpecifier(spec string, isCSS bool) bool {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "?") {
		return true
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "//") ||
		strings.HasPrefix(lower, "data:") ||
		strings.HasPrefix(lower, "blob:") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "tel:") ||
		strings.HasPrefix(lower, "about:") ||
		strings.HasPrefix(lower, "javascript:") {
		return true
	}
	if !isCSS {
		// In ES modules, only "./", "../", and "/" are path specifiers; bare specifiers like "@rawgo/reactive"
		// or "#reactive/live" are resolved via importmap and must remain untouched.
		if !strings.HasPrefix(trimmed, "./") && !strings.HasPrefix(trimmed, "../") && !strings.HasPrefix(trimmed, "/") {
			return true
		}
	}
	return false
}

// resolveSpecifierLogicalPath resolves a relative or root-relative specifier from sourceLogicalPath
// to a normalized logical asset path and returns (logicalTarget, suffix, ok, err).
func resolveSpecifierLogicalPath(sourceLogicalPath, rawSpec string, isCSS bool, urlPrefix string) (string, string, bool, error) {
	trimmed := strings.TrimSpace(rawSpec)
	if isExternalOrSpecialSpecifier(trimmed, isCSS) {
		return "", "", false, nil
	}
	baseSpec, suffix := splitSpecifierQueryFragment(trimmed)
	if baseSpec == "" {
		return "", "", false, nil
	}

	var joined string
	if strings.HasPrefix(baseSpec, "/") {
		normPrefix := NormalizeURLPrefix(urlPrefix)
		rel := baseSpec
		if normPrefix != "/" && strings.HasPrefix(baseSpec, normPrefix+"/") {
			rel = strings.TrimPrefix(baseSpec, normPrefix+"/")
		} else {
			rel = strings.TrimPrefix(baseSpec, "/")
		}
		joined = path.Clean(rel)
	} else {
		sourceDir := path.Dir(sourceLogicalPath)
		if sourceDir == "." {
			joined = path.Clean(baseSpec)
		} else {
			joined = path.Clean(sourceDir + "/" + baseSpec)
		}
	}

	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return "", "", false, fmt.Errorf("%w: %q escapes asset root from %q", ErrPathTraversal, rawSpec, sourceLogicalPath)
	}
	cleanTarget, err := CleanLogicalPath(joined)
	if err != nil {
		return "", "", false, err
	}
	return cleanTarget, suffix, true, nil
}

// formatRewrittenSpecifier computes the rewritten specifier from sourceLogicalPath to targetFingerprintedPath,
// preserving root-relative vs relative style and any ?query#fragment suffix.
func formatRewrittenSpecifier(sourceLogicalPath, originalSpec, targetFingerprintedPath, suffix string, isCSS bool, urlPrefix string) string {
	trimmed := strings.TrimSpace(originalSpec)
	if strings.HasPrefix(trimmed, "/") {
		normPrefix := NormalizeURLPrefix(urlPrefix)
		if normPrefix != "/" && strings.HasPrefix(trimmed, normPrefix+"/") {
			return normPrefix + "/" + targetFingerprintedPath + suffix
		}
		return "/" + targetFingerprintedPath + suffix
	}

	rel := computeRelativePath(path.Dir(sourceLogicalPath), targetFingerprintedPath)
	if !isCSS || strings.HasPrefix(trimmed, "./") {
		if !strings.HasPrefix(rel, "./") && !strings.HasPrefix(rel, "../") {
			rel = "./" + rel
		}
	}
	return rel + suffix
}

func computeRelativePath(fromDir, toFile string) string {
	fromClean := path.Clean(fromDir)
	toClean := path.Clean(toFile)
	if fromClean == "." || fromClean == "" {
		return toClean
	}
	fromParts := strings.Split(fromClean, "/")
	toParts := strings.Split(toClean, "/")
	common := 0
	for common < len(fromParts) && common < len(toParts)-1 && fromParts[common] == toParts[common] {
		common++
	}
	var out []string
	for i := common; i < len(fromParts); i++ {
		out = append(out, "..")
	}
	out = append(out, toParts[common:]...)
	return strings.Join(out, "/")
}

// scanCSSReferences parses CSS source bytes using a CSS lexical state machine (handling comments,
// strings, @import, and url(...)) without naive regular expressions.
func scanCSSReferences(sourcePath string, src []byte) (scannedReferences, error) {
	var res scannedReferences
	n := len(src)
	i := 0

	skipWSAndComments := func(pos int) int {
		for pos < n {
			if src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n' || src[pos] == '\f' {
				pos++
				continue
			}
			if pos+1 < n && src[pos] == '/' && src[pos+1] == '*' {
				pos += 2
				for pos+1 < n && !(src[pos] == '*' && src[pos+1] == '/') {
					pos++
				}
				if pos+1 < n {
					pos += 2
				} else {
					pos = n
				}
				continue
			}
			break
		}
		return pos
	}

	parseQuotedString := func(pos int) (contentStart, contentEnd, nextPos int, quote byte, ok bool) {
		if pos >= n || (src[pos] != '"' && src[pos] != '\'') {
			return 0, 0, pos, 0, false
		}
		q := src[pos]
		p := pos + 1
		cStart := p
		for p < n {
			if src[p] == '\\' {
				p += 2
				continue
			}
			if src[p] == q {
				return cStart, p, p + 1, q, true
			}
			if src[p] == '\n' || src[p] == '\r' {
				return 0, 0, p, 0, false
			}
			p++
		}
		return 0, 0, n, 0, false
	}

	parseURLFunction := func(pos int) (spanReplacement, int, bool) {
		// pos is right after "url("
		p := skipWSAndComments(pos)
		if p >= n {
			return spanReplacement{}, p, false
		}
		if src[p] == '"' || src[p] == '\'' {
			cStart, cEnd, afterStr, q, ok := parseQuotedString(p)
			if !ok {
				return spanReplacement{}, afterStr, false
			}
			afterWS := skipWSAndComments(afterStr)
			if afterWS < n && src[afterWS] == ')' {
				return spanReplacement{
					start:     cStart,
					end:       cEnd,
					specifier: string(src[cStart:cEnd]),
					quote:     q,
					isCSS:     true,
				}, afterWS + 1, true
			}
			return spanReplacement{}, afterWS, false
		}
		// Unquoted url(...)
		uStart := p
		for p < n {
			ch := src[p]
			if ch == '\\' && p+1 < n {
				p += 2
				continue
			}
			if ch == ')' || ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\f' || ch == '"' || ch == '\'' || ch == '(' {
				break
			}
			p++
		}
		uEnd := p
		afterWS := skipWSAndComments(p)
		if afterWS < n && src[afterWS] == ')' && uEnd > uStart {
			return spanReplacement{
				start:     uStart,
				end:       uEnd,
				specifier: string(src[uStart:uEnd]),
				quote:     0,
				isCSS:     true,
			}, afterWS + 1, true
		}
		return spanReplacement{}, afterWS, false
	}

	for i < n {
		// 1. Skip comments
		if i+1 < n && src[i] == '/' && src[i+1] == '*' {
			i = skipWSAndComments(i)
			continue
		}
		// 2. Skip standalone quoted strings (not preceded by @import or url()
		if src[i] == '"' || src[i] == '\'' {
			_, _, nextPos, _, ok := parseQuotedString(i)
			if ok {
				i = nextPos
			} else {
				i++
			}
			continue
		}
		// 3. Check for @import
		if src[i] == '@' && i+7 <= n && strings.EqualFold(string(src[i:i+7]), "@import") {
			afterImport := i + 7
			if afterImport < n && (src[afterImport] == ' ' || src[afterImport] == '\t' || src[afterImport] == '\r' || src[afterImport] == '\n' || src[afterImport] == '"' || src[afterImport] == '\'' || src[afterImport] == '/') {
				p := skipWSAndComments(afterImport)
				if p < n && (src[p] == '"' || src[p] == '\'') {
					cStart, cEnd, nextPos, q, ok := parseQuotedString(p)
					if ok {
						res.replacements = append(res.replacements, spanReplacement{
							start:     cStart,
							end:       cEnd,
							specifier: string(src[cStart:cEnd]),
							quote:     q,
							isCSS:     true,
						})
						i = nextPos
						continue
					}
				}
			}
		}
		// 4. Check for url(
		if (src[i] == 'u' || src[i] == 'U') && i+4 <= n && strings.EqualFold(string(src[i:i+4]), "url(") {
			prevOK := i == 0 || !isCSSIdentChar(src[i-1])
			if prevOK {
				rep, nextPos, ok := parseURLFunction(i + 4)
				if ok {
					res.replacements = append(res.replacements, rep)
					i = nextPos
					continue
				}
			}
		}
		i++
	}

	return res, nil
}

func isCSSIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b >= 0x80
}

type jsTokKind int

const (
	jsTokEOF jsTokKind = iota
	jsTokIdent
	jsTokString
	jsTokTemplateNoSub
	jsTokTemplateHead
	jsTokPunct
	jsTokOther
)

type jsToken struct {
	kind         jsTokKind
	lit          string
	strVal       string
	contentStart int
	contentEnd   int
	quote        byte
}

// scanJSReferences tokenizes JavaScript / ES Module source bytes while tracking comments,
// strings, template literals, and regex literals, extracting static import/export specifiers
// and dynamic import(...) expressions accurately.
func scanJSReferences(sourcePath string, src []byte, dynPolicy DynamicImportPolicy) (scannedReferences, error) {
	var res scannedReferences
	tokens := tokenizeJS(src)
	nt := len(tokens)

	for i := 0; i < nt; i++ {
		tok := tokens[i]
		if tok.kind != jsTokIdent {
			continue
		}
		// Do not match property accesses like obj.import or obj.export
		if i > 0 && tokens[i-1].kind == jsTokPunct && (tokens[i-1].lit == "." || tokens[i-1].lit == "?.") {
			continue
		}

		if tok.lit == "import" {
			if i+1 >= nt {
				break
			}
			next := tokens[i+1]

			// Case 1: Dynamic import(...) or import.meta
			if next.kind == jsTokPunct && next.lit == "." {
				// e.g. import.meta.url — skip
				continue
			}
			if next.kind == jsTokPunct && next.lit == "(" {
				if i+3 < nt && (tokens[i+2].kind == jsTokString || tokens[i+2].kind == jsTokTemplateNoSub) &&
					tokens[i+3].kind == jsTokPunct && (tokens[i+3].lit == ")" || tokens[i+3].lit == ",") {
					strTok := tokens[i+2]
					res.replacements = append(res.replacements, spanReplacement{
						start:     strTok.contentStart,
						end:       strTok.contentEnd,
						specifier: strTok.strVal,
						quote:     strTok.quote,
						isCSS:     false,
					})
					i += 2
					continue
				}
				// Non-literal dynamic import expression
				exprPreview := extractDynamicImportPreview(tokens, i+2)
				if dynPolicy == DynamicImportReject {
					return res, &ReferenceError{
						SourcePath: sourcePath,
						TargetSpec: exprPreview,
						Reason:     "non-literal dynamic import(...) cannot be statically rewritten",
						Err:        ErrUnsupportedDynamicImport,
					}
				}
				res.warnings = append(res.warnings, ReferenceWarning{
					SourcePath: sourcePath,
					Specifier:  exprPreview,
					Kind:       "dynamic_import_expression",
					Message:    "non-literal dynamic import left intact per DynamicImportLeaveIntact policy",
				})
				continue
			}

			// Case 2: Side-effect import "specifier"
			if next.kind == jsTokString {
				res.replacements = append(res.replacements, spanReplacement{
					start:     next.contentStart,
					end:       next.contentEnd,
					specifier: next.strVal,
					quote:     next.quote,
					isCSS:     false,
				})
				i++
				continue
			}

			// Case 3: import <bindings> from "specifier"
			j := i + 1
			braceDepth := 0
			for j < nt {
				t := tokens[j]
				if t.kind == jsTokPunct {
					if t.lit == "{" {
						braceDepth++
					} else if t.lit == "}" && braceDepth > 0 {
						braceDepth--
					} else if braceDepth == 0 && (t.lit == ";" || t.lit == "(" || t.lit == "=") {
						break
					}
				}
				if braceDepth == 0 && t.kind == jsTokIdent && t.lit == "from" {
					if j+1 < nt && tokens[j+1].kind == jsTokString {
						strTok := tokens[j+1]
						res.replacements = append(res.replacements, spanReplacement{
							start:     strTok.contentStart,
							end:       strTok.contentEnd,
							specifier: strTok.strVal,
							quote:     strTok.quote,
							isCSS:     false,
						})
						i = j + 1
					}
					break
				}
				j++
			}
			continue
		}

		if tok.lit == "export" {
			if i+1 >= nt {
				break
			}
			next := tokens[i+1]
			// Only match re-exports: `export * from "..."`, `export * as ns from "..."`, `export { ... } from "..."`
			if next.kind == jsTokPunct && next.lit == "*" {
				j := i + 2
				if j+1 < nt && tokens[j].kind == jsTokIdent && tokens[j].lit == "as" {
					j += 2
				}
				if j+1 < nt && tokens[j].kind == jsTokIdent && tokens[j].lit == "from" && tokens[j+1].kind == jsTokString {
					strTok := tokens[j+1]
					res.replacements = append(res.replacements, spanReplacement{
						start:     strTok.contentStart,
						end:       strTok.contentEnd,
						specifier: strTok.strVal,
						quote:     strTok.quote,
						isCSS:     false,
					})
					i = j + 1
				}
				continue
			}
			if next.kind == jsTokPunct && next.lit == "{" {
				j := i + 2
				braceDepth := 1
				for j < nt && braceDepth > 0 {
					if tokens[j].kind == jsTokPunct {
						if tokens[j].lit == "{" {
							braceDepth++
						} else if tokens[j].lit == "}" {
							braceDepth--
						}
					}
					j++
				}
				if j+1 < nt && tokens[j].kind == jsTokIdent && tokens[j].lit == "from" && tokens[j+1].kind == jsTokString {
					strTok := tokens[j+1]
					res.replacements = append(res.replacements, spanReplacement{
						start:     strTok.contentStart,
						end:       strTok.contentEnd,
						specifier: strTok.strVal,
						quote:     strTok.quote,
						isCSS:     false,
					})
					i = j + 1
				}
			}
		}
	}

	return res, nil
}

func extractDynamicImportPreview(tokens []jsToken, startIdx int) string {
	var parts []string
	depth := 1
	for i := startIdx; i < len(tokens) && len(parts) < 8; i++ {
		t := tokens[i]
		if t.kind == jsTokPunct {
			if t.lit == "(" {
				depth++
			} else if t.lit == ")" {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		parts = append(parts, t.lit)
	}
	return strings.Join(parts, "")
}

func tokenizeJS(src []byte) []jsToken {
	var tokens []jsToken
	n := len(src)
	i := 0
	canBeRegex := true

	for i < n {
		ch := src[i]
		// Whitespace
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\f' {
			i++
			continue
		}
		// Line comment
		if ch == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' && src[i] != '\r' {
				i++
			}
			continue
		}
		// Block comment
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			continue
		}
		// Quoted string literal
		if ch == '"' || ch == '\'' {
			q := ch
			i++
			cStart := i
			var sb strings.Builder
			for i < n {
				if src[i] == '\\' && i+1 < n {
					sb.WriteByte(src[i+1])
					i += 2
					continue
				}
				if src[i] == q {
					break
				}
				if src[i] == '\n' || src[i] == '\r' {
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			cEnd := i
			if i < n && src[i] == q {
				i++
			}
			tokens = append(tokens, jsToken{
				kind:         jsTokString,
				lit:          string(src[cStart-1 : i]),
				strVal:       sb.String(),
				contentStart: cStart,
				contentEnd:   cEnd,
				quote:        q,
			})
			canBeRegex = false
			continue
		}
		// Template literal
		if ch == '`' {
			i++
			cStart := i
			hasSub := false
			var sb strings.Builder
			for i < n {
				if src[i] == '\\' && i+1 < n {
					sb.WriteByte(src[i+1])
					i += 2
					continue
				}
				if src[i] == '$' && i+1 < n && src[i+1] == '{' {
					hasSub = true
					i += 2
					braceDepth := 1
					for i < n && braceDepth > 0 {
						if src[i] == '\\' && i+1 < n {
							i += 2
							continue
						}
						if src[i] == '\'' || src[i] == '"' || src[i] == '`' {
							q := src[i]
							i++
							for i < n && src[i] != q {
								if src[i] == '\\' && i+1 < n {
									i += 2
									continue
								}
								i++
							}
							if i < n {
								i++
							}
							continue
						}
						if src[i] == '{' {
							braceDepth++
						} else if src[i] == '}' {
							braceDepth--
						}
						i++
					}
					continue
				}
				if src[i] == '`' {
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			cEnd := i
			if i < n && src[i] == '`' {
				i++
			}
			kind := jsTokTemplateNoSub
			if hasSub {
				kind = jsTokTemplateHead
			}
			tokens = append(tokens, jsToken{
				kind:         kind,
				lit:          string(src[cStart-1 : i]),
				strVal:       sb.String(),
				contentStart: cStart,
				contentEnd:   cEnd,
				quote:        '`',
			})
			canBeRegex = false
			continue
		}
		// Regex literal
		if ch == '/' && canBeRegex {
			i++
			inClass := false
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '[' {
					inClass = true
				} else if src[i] == ']' {
					inClass = false
				} else if src[i] == '/' && !inClass {
					i++
					for i < n && isJSIdentPart(src[i]) {
						i++
					}
					break
				} else if src[i] == '\n' || src[i] == '\r' {
					break
				}
				i++
			}
			tokens = append(tokens, jsToken{kind: jsTokOther, lit: "/regex/"})
			canBeRegex = false
			continue
		}
		// Identifier or keyword
		if isJSIdentStart(ch) {
			start := i
			i++
			for i < n && isJSIdentPart(src[i]) {
				i++
			}
			lit := string(src[start:i])
			tokens = append(tokens, jsToken{
				kind: jsTokIdent,
				lit:  lit,
			})
			switch lit {
			case "return", "case", "throw", "in", "of", "typeof", "void", "delete", "instanceof", "new", "yield", "await":
				canBeRegex = true
			default:
				canBeRegex = false
			}
			continue
		}
		// Punctuation
		if ch == '?' && i+1 < n && src[i+1] == '.' {
			tokens = append(tokens, jsToken{kind: jsTokPunct, lit: "?."})
			i += 2
			canBeRegex = false
			continue
		}
		if strings.IndexByte("{}()[];,.:=+-*!&|<>?~^%", ch) >= 0 {
			lit := string(ch)
			tokens = append(tokens, jsToken{kind: jsTokPunct, lit: lit})
			switch ch {
			case ')', ']', '}':
				canBeRegex = false
			default:
				canBeRegex = true
			}
			i++
			continue
		}
		// Numbers or other characters
		start := i
		i++
		for i < n && isJSIdentPart(src[i]) {
			i++
		}
		tokens = append(tokens, jsToken{kind: jsTokOther, lit: string(src[start:i])})
		canBeRegex = false
	}
	return tokens
}

func isJSIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$' || b >= 0x80
}

func isJSIdentPart(b byte) bool {
	return isJSIdentStart(b) || (b >= '0' && b <= '9')
}

// applySpanReplacements replaces non-overlapping byte spans in src with their mapped values.
func applySpanReplacements(src []byte, replacements []spanReplacement, rewriteFn func(rep spanReplacement) (string, bool)) []byte {
	if len(replacements) == 0 {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	sorted := make([]spanReplacement, len(replacements))
	copy(sorted, replacements)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].start < sorted[j].start
	})

	var buf bytes.Buffer
	buf.Grow(len(src) + 64*len(sorted))
	cursor := 0
	for _, rep := range sorted {
		if rep.start < cursor || rep.end < rep.start || rep.end > len(src) {
			continue
		}
		rewritten, ok := rewriteFn(rep)
		if !ok {
			continue
		}
		buf.Write(src[cursor:rep.start])
		buf.WriteString(rewritten)
		cursor = rep.end
	}
	buf.Write(src[cursor:])
	return buf.Bytes()
}

// computeTarjanSCC computes Strongly Connected Components in reverse topological order (leaves first).
func computeTarjanSCC(nodes []string, edges map[string][]string) [][]string {
	index := 0
	indices := make(map[string]int, len(nodes))
	lowlink := make(map[string]int, len(nodes))
	onStack := make(map[string]bool, len(nodes))
	var stack []string
	var sccs [][]string

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indices[v] = index
		lowlink[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true

		deps := edges[v]
		for _, w := range deps {
			if _, visited := indices[w]; !visited {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			sort.Strings(comp)
			sccs = append(sccs, comp)
		}
	}

	sortedNodes := make([]string, len(nodes))
	copy(sortedNodes, nodes)
	sort.Strings(sortedNodes)
	for _, node := range sortedNodes {
		if _, visited := indices[node]; !visited {
			strongConnect(node)
		}
	}
	return sccs
}
