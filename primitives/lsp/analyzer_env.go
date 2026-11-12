package lsp

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

type envEntry struct {
	key        string
	rawVal     string
	quote      byte // 0, '"', or '\''
	lineIdx    int  // 0-based
	lineRange  Range
	keyRange   Range
	valStart   int // byte offset in full document
	valEnd     int // byte offset in full document
	docComment string
}

type envVarRef struct {
	name      string
	hasDef    bool
	fullRange Range
	nameRange Range
}

type envParseResult struct {
	entries     []envEntry
	refs        []envVarRef
	diagnostics []Diagnostic
}

func isEnvDocument(doc Document) bool {
	switch strings.ToLower(doc.LanguageID) {
	case "dotenv", "env":
		return true
	}
	u := doc.URI
	if q := strings.IndexByte(u, '?'); q >= 0 {
		u = u[:q]
	}
	base := filepath.Base(u)
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

func isEnvExampleURI(uri DocumentURI) bool {
	u := uri
	if q := strings.IndexByte(u, '?'); q >= 0 {
		u = u[:q]
	}
	base := strings.ToLower(filepath.Base(u))
	return base == ".env.example" || base == ".env.sample" || base == ".env.template"
}

func parseEnvExampleSymbols(uri DocumentURI, text string) []EnvKeySymbol {
	parsed := parseEnvBuffer(text)
	seen := make(map[string]bool, len(parsed.entries))
	out := make([]EnvKeySymbol, 0, len(parsed.entries))

	for _, e := range parsed.entries {
		if seen[e.key] {
			continue
		}
		seen[e.key] = true
		lowerDoc := strings.ToLower(e.docComment)
		optional := strings.Contains(lowerDoc, "@optional") || strings.Contains(lowerDoc, "(optional)") || strings.HasPrefix(strings.TrimSpace(lowerDoc), "optional")
		out = append(out, EnvKeySymbol{
			Key:            e.key,
			DefaultValue:   unquoteEnvVal(e.rawVal, e.quote),
			Required:       !optional,
			Doc:            strings.TrimSpace(e.docComment),
			URI:            uri,
			Range:          e.lineRange,
			SelectionRange: e.keyRange,
			Line:           e.lineIdx + 1,
		})
	}
	return out
}

func parseEnvBuffer(text string) envParseResult {
	var res envParseResult
	var pendingComments []string
	firstSeenLine := make(map[string]int)

	lineIdx := 0
	offset := 0
	for offset <= len(text) {
		lineEnd := offset
		for lineEnd < len(text) && text[lineEnd] != '\n' && text[lineEnd] != '\r' {
			lineEnd++
		}
		rawLine := text[offset:lineEnd]
		lineRange := ByteOffsetsToRange(text, offset, lineEnd)

		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			pendingComments = nil
		} else if strings.HasPrefix(trimmed, "#") {
			commentBody := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			pendingComments = append(pendingComments, commentBody)
		} else {
			parseSingleEnvLine(text, offset, lineEnd, lineIdx, lineRange, strings.Join(pendingComments, "\n"), firstSeenLine, &res)
			pendingComments = nil
		}

		if lineEnd >= len(text) {
			break
		}
		if text[lineEnd] == '\r' && lineEnd+1 < len(text) && text[lineEnd+1] == '\n' {
			offset = lineEnd + 2
		} else {
			offset = lineEnd + 1
		}
		lineIdx++
	}

	return res
}

func parseSingleEnvLine(
	fullText string,
	lineStart, lineEnd, lineIdx int,
	lineRange Range,
	docComment string,
	firstSeenLine map[string]int,
	res *envParseResult,
) {
	rawLine := fullText[lineStart:lineEnd]

	// Skip leading whitespace
	cur := 0
	for cur < len(rawLine) && (rawLine[cur] == ' ' || rawLine[cur] == '\t') {
		cur++
	}

	// Optional `export ` prefix
	if strings.HasPrefix(rawLine[cur:], "export") && cur+6 < len(rawLine) && (rawLine[cur+6] == ' ' || rawLine[cur+6] == '\t') {
		cur += 6
		for cur < len(rawLine) && (rawLine[cur] == ' ' || rawLine[cur] == '\t') {
			cur++
		}
	}

	eqRel := strings.IndexByte(rawLine[cur:], '=')
	if eqRel < 0 {
		res.diagnostics = append(res.diagnostics, Diagnostic{
			Range:    lineRange,
			Severity: DiagnosticSeverityError,
			Code:     "RAWGO_ENV_MALFORMED_LINE",
			Source:   "rawgo-lsp",
			Message:  "malformed `.env` assignment: expected `KEY=VALUE`",
		})
		return
	}

	keyRaw := rawLine[cur : cur+eqRel]
	keyTrimStart := cur
	for keyTrimStart < cur+eqRel && (rawLine[keyTrimStart] == ' ' || rawLine[keyTrimStart] == '\t') {
		keyTrimStart++
	}
	keyTrimEnd := cur + eqRel
	for keyTrimEnd > keyTrimStart && (rawLine[keyTrimEnd-1] == ' ' || rawLine[keyTrimEnd-1] == '\t') {
		keyTrimEnd--
	}
	key := strings.TrimSpace(keyRaw)
	keyRange := ByteOffsetsToRange(fullText, lineStart+keyTrimStart, lineStart+keyTrimEnd)

	if !isValidEnvKey(key) {
		res.diagnostics = append(res.diagnostics, Diagnostic{
			Range:    keyRange,
			Severity: DiagnosticSeverityError,
			Code:     "RAWGO_ENV_MALFORMED_KEY",
			Source:   "rawgo-lsp",
			Message:  fmt.Sprintf("invalid environment variable key %q (must match `[A-Za-z_][A-Za-z0-9_]*`)", key),
		})
		return
	}

	if prevLine, dup := firstSeenLine[key]; dup {
		res.diagnostics = append(res.diagnostics, Diagnostic{
			Range:    keyRange,
			Severity: DiagnosticSeverityWarning,
			Code:     "RAWGO_ENV_DUPLICATE_KEY",
			Source:   "rawgo-lsp",
			Message:  fmt.Sprintf("duplicate environment key %q (previously defined on line %d)", key, prevLine+1),
		})
	} else {
		firstSeenLine[key] = lineIdx
	}

	valRelStart := cur + eqRel + 1
	for valRelStart < len(rawLine) && (rawLine[valRelStart] == ' ' || rawLine[valRelStart] == '\t') {
		valRelStart++
	}

	var quote byte
	valRelEnd := len(rawLine)
	inlineCommentDoc := ""

	if valRelStart < len(rawLine) && (rawLine[valRelStart] == '"' || rawLine[valRelStart] == '\'') {
		quote = rawLine[valRelStart]
		p := valRelStart + 1
		closed := false
		for p < len(rawLine) {
			if quote == '"' && rawLine[p] == '\\' && p+1 < len(rawLine) {
				p += 2
				continue
			}
			if rawLine[p] == quote {
				closed = true
				valRelEnd = p + 1
				break
			}
			p++
		}
		if !closed {
			res.diagnostics = append(res.diagnostics, Diagnostic{
				Range:    ByteOffsetsToRange(fullText, lineStart+valRelStart, lineEnd),
				Severity: DiagnosticSeverityError,
				Code:     "RAWGO_ENV_UNCLOSED_QUOTE",
				Source:   "rawgo-lsp",
				Message:  fmt.Sprintf("unclosed %c quote in value for %q", quote, key),
			})
			return
		}
		trailing := strings.TrimSpace(rawLine[valRelEnd:])
		if trailing != "" {
			if strings.HasPrefix(trailing, "#") {
				inlineCommentDoc = strings.TrimSpace(strings.TrimPrefix(trailing, "#"))
			} else {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(fullText, lineStart+valRelEnd, lineEnd),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_ENV_MALFORMED_LINE",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("unexpected characters after closing quote for %q", key),
				})
			}
		}
	} else {
		// Unquoted value: strip optional inline `# comment` preceded by whitespace
		for p := valRelStart; p < len(rawLine); p++ {
			if rawLine[p] == '#' && (p == valRelStart || rawLine[p-1] == ' ' || rawLine[p-1] == '\t') {
				inlineCommentDoc = strings.TrimSpace(rawLine[p+1:])
				valRelEnd = p
				break
			}
		}
		for valRelEnd > valRelStart && (rawLine[valRelEnd-1] == ' ' || rawLine[valRelEnd-1] == '\t') {
			valRelEnd--
		}
	}

	if inlineCommentDoc != "" {
		if docComment != "" {
			docComment = docComment + "\n" + inlineCommentDoc
		} else {
			docComment = inlineCommentDoc
		}
	}

	absValStart := lineStart + valRelStart
	absValEnd := lineStart + valRelEnd

	res.entries = append(res.entries, envEntry{
		key:        key,
		rawVal:     fullText[absValStart:absValEnd],
		quote:      quote,
		lineIdx:    lineIdx,
		lineRange:  lineRange,
		keyRange:   keyRange,
		valStart:   absValStart,
		valEnd:     absValEnd,
		docComment: docComment,
	})

	// Scan `${VAR}` interpolations in unquoted and double-quoted values (single quotes are literal).
	if quote != '\'' && absValEnd > absValStart {
		scanStart := absValStart
		scanEnd := absValEnd
		if quote == '"' && scanEnd-scanStart >= 2 {
			scanStart++
			scanEnd--
		}
		scanEnvInterpolations(fullText, scanStart, scanEnd, res)
	}
}

func scanEnvInterpolations(fullText string, start, end int, res *envParseResult) {
	i := start
	for i < end {
		if fullText[i] == '\\' && i+1 < end {
			i += 2
			continue
		}
		if i+1 < end && fullText[i] == '$' && fullText[i+1] == '{' {
			closeRel := strings.IndexByte(fullText[i+2:end], '}')
			if closeRel < 0 {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(fullText, i, end),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_ENV_MALFORMED_INTERPOLATION",
					Source:   "rawgo-lsp",
					Message:  "unclosed `${` variable interpolation in `.env` value",
				})
				return
			}
			exprStart := i + 2
			exprEnd := exprStart + closeRel
			fullEnd := exprEnd + 1
			inner := fullText[exprStart:exprEnd]

			varName := inner
			hasDefault := false
			if sep := strings.Index(inner, ":-"); sep >= 0 {
				varName = inner[:sep]
				hasDefault = true
			} else if sep := strings.IndexByte(inner, '-'); sep > 0 {
				varName = inner[:sep]
				hasDefault = true
			}
			nameEnd := exprStart + len(varName)

			if !isValidEnvKey(varName) {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(fullText, i, fullEnd),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_ENV_MALFORMED_INTERPOLATION",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("invalid variable reference `${%s}`", inner),
				})
			} else {
				res.refs = append(res.refs, envVarRef{
					name:      varName,
					hasDef:    hasDefault,
					fullRange: ByteOffsetsToRange(fullText, i, fullEnd),
					nameRange: ByteOffsetsToRange(fullText, exprStart, nameEnd),
				})
			}
			i = fullEnd
			continue
		}
		i++
	}
}

func isValidEnvKey(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}

func unquoteEnvVal(raw string, quote byte) string {
	if quote != 0 && len(raw) >= 2 && raw[0] == quote && raw[len(raw)-1] == quote {
		return raw[1 : len(raw)-1]
	}
	return raw
}

func resolveEffectiveEnvSchema(ac AnalysisContext) []EnvKeySymbol {
	// Prefer live open `.env.example` buffer if open in DocumentStore
	if ac.Store != nil {
		for _, openDoc := range ac.Store.All() {
			if isEnvExampleURI(openDoc.URI) {
				return parseEnvExampleSymbols(openDoc.URI, openDoc.Text)
			}
		}
	}
	if ac.Index != nil {
		return ac.Index.EnvExampleKeys()
	}
	return nil
}

func analyzeEnvDocument(ac AnalysisContext) []Diagnostic {
	parsed := parseEnvBuffer(ac.Document.Text)
	diags := append([]Diagnostic(nil), parsed.diagnostics...)

	defined := make(map[string]bool, len(parsed.entries))
	for _, e := range parsed.entries {
		defined[e.key] = true
	}

	// Check unresolved `${VAR}` references
	for _, ref := range parsed.refs {
		if ref.hasDef {
			continue
		}
		if !defined[ref.name] {
			diags = append(diags, Diagnostic{
				Range:    ref.fullRange,
				Severity: DiagnosticSeverityError,
				Code:     "RAWGO_ENV_UNRESOLVED_REF",
				Source:   "rawgo-lsp",
				Message:  fmt.Sprintf("unresolved environment variable reference `${%s}`", ref.name),
			})
		}
	}

	// Compare against `.env.example` required keys (skip when editing `.env.example` itself)
	if !isEnvExampleURI(ac.Document.URI) {
		schema := resolveEffectiveEnvSchema(ac)
		topEnd := 0
		for topEnd < len(ac.Document.Text) && ac.Document.Text[topEnd] != '\n' && ac.Document.Text[topEnd] != '\r' {
			topEnd++
		}
		headerRng := ByteOffsetsToRange(ac.Document.Text, 0, topEnd)

		for _, req := range schema {
			if !req.Required {
				continue
			}
			if !defined[req.Key] {
				diags = append(diags, Diagnostic{
					Range:    headerRng,
					Severity: DiagnosticSeverityWarning,
					Code:     "RAWGO_ENV_MISSING_REQUIRED",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("missing required environment key %q declared in `.env.example`", req.Key),
				})
			}
		}
	}

	return diags
}

func completeEnvDocument(ac AnalysisContext, params CompletionParams) []CompletionItem {
	text := ac.Document.Text
	offset, err := PositionToByteOffset(text, params.Position)
	if err != nil {
		return nil
	}

	lineStart := offset
	for lineStart > 0 && text[lineStart-1] != '\n' && text[lineStart-1] != '\r' {
		lineStart--
	}
	before := text[lineStart:offset]

	parsed := parseEnvBuffer(text)
	defined := make(map[string]envEntry, len(parsed.entries))
	for _, e := range parsed.entries {
		defined[e.key] = e
	}
	schema := resolveEffectiveEnvSchema(ac)

	// Case 1: Inside `${...` interpolation on the right side of `=`
	if dollarBrace := strings.LastIndex(before, "${"); dollarBrace >= 0 && !strings.Contains(before[dollarBrace:], "}") {
		prefix := before[dollarBrace+2:]
		var items []CompletionItem
		seen := make(map[string]bool)
		for _, e := range parsed.entries {
			if seen[e.key] || !strings.HasPrefix(e.key, prefix) {
				continue
			}
			seen[e.key] = true
			items = append(items, CompletionItem{
				Label:      e.key,
				Kind:       CompletionItemKindVariable,
				Detail:     unquoteEnvVal(e.rawVal, e.quote),
				InsertText: e.key,
			})
		}
		for _, sk := range schema {
			if seen[sk.Key] || !strings.HasPrefix(sk.Key, prefix) {
				continue
			}
			seen[sk.Key] = true
			items = append(items, CompletionItem{
				Label:      sk.Key,
				Kind:       CompletionItemKindConstant,
				Detail:     fmt.Sprintf(".env.example (%s)", sk.DefaultValue),
				InsertText: sk.Key,
			})
		}
		return items
	}

	// Case 2: Left of `=` (key completion from `.env.example`)
	if strings.Contains(before, "=") || strings.HasPrefix(strings.TrimSpace(before), "#") {
		return nil
	}
	prefix := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(before), "export"))
	lineEnd := offset
	for lineEnd < len(text) && text[lineEnd] != '\n' && text[lineEnd] != '\r' {
		lineEnd++
	}
	restOfLine := text[offset:lineEnd]
	hasEqualsAhead := strings.Contains(restOfLine, "=")

	var items []CompletionItem
	for _, sk := range schema {
		if !strings.HasPrefix(sk.Key, prefix) {
			continue
		}
		_, alreadySet := defined[sk.Key]
		sortPrefix := "0_"
		status := "missing required"
		if !sk.Required {
			status = "optional"
		}
		if alreadySet {
			sortPrefix = "1_"
			status = "already set"
		}
		insert := sk.Key
		if !hasEqualsAhead {
			insert = sk.Key + "=" + sk.DefaultValue
		}
		var docBuilder strings.Builder
		fmt.Fprintf(&docBuilder, "**Environment Key** `%s` (%s)\n\n", sk.Key, status)
		if sk.DefaultValue != "" {
			fmt.Fprintf(&docBuilder, "- **Example Value**: `%s`\n", sk.DefaultValue)
		}
		if sk.Doc != "" {
			fmt.Fprintf(&docBuilder, "\n%s", sk.Doc)
		}
		items = append(items, CompletionItem{
			Label:      sk.Key,
			Kind:       CompletionItemKindProperty,
			Detail:     fmt.Sprintf("%s (example: %q)", status, sk.DefaultValue),
			SortText:   sortPrefix + sk.Key,
			InsertText: insert,
			Documentation: &MarkupContent{
				Kind:  MarkupKindMarkdown,
				Value: strings.TrimSpace(docBuilder.String()),
			},
		})
	}
	return items
}

func hoverEnvDocument(ac AnalysisContext, params HoverParams) *Hover {
	parsed := parseEnvBuffer(ac.Document.Text)
	schema := resolveEffectiveEnvSchema(ac)
	schemaByKey := make(map[string]EnvKeySymbol, len(schema))
	for _, s := range schema {
		schemaByKey[s.Key] = s
	}
	entryByKey := make(map[string]envEntry, len(parsed.entries))
	for _, e := range parsed.entries {
		entryByKey[e.key] = e
	}

	pos := params.Position
	for _, e := range parsed.entries {
		if e.keyRange.Contains(pos) {
			var b strings.Builder
			fmt.Fprintf(&b, "**Environment Variable** `%s`\n\n", e.key)
			fmt.Fprintf(&b, "- **Current Value**: `%s`\n", unquoteEnvVal(e.rawVal, e.quote))
			if sk, ok := schemaByKey[e.key]; ok {
				reqLabel := "required"
				if !sk.Required {
					reqLabel = "optional"
				}
				fmt.Fprintf(&b, "- **Schema (`.env.example`)**: %s (default `%s`)\n", reqLabel, sk.DefaultValue)
				if sk.Doc != "" {
					fmt.Fprintf(&b, "\n%s", sk.Doc)
				}
			} else if e.docComment != "" {
				fmt.Fprintf(&b, "\n%s", e.docComment)
			}
			rng := e.keyRange
			return &Hover{
				Contents: MarkupContent{Kind: MarkupKindMarkdown, Value: strings.TrimSpace(b.String())},
				Range:    &rng,
			}
		}
	}

	for _, ref := range parsed.refs {
		if ref.fullRange.Contains(pos) {
			if e, ok := entryByKey[ref.name]; ok {
				rng := ref.fullRange
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: fmt.Sprintf("**Variable Reference** `${%s}`\n\nResolves to `%s` (line %d)", ref.name, unquoteEnvVal(e.rawVal, e.quote), e.lineIdx+1),
					},
					Range: &rng,
				}
			}
		}
	}
	return nil
}

func definitionEnvDocument(ac AnalysisContext, params DefinitionParams) []Location {
	parsed := parseEnvBuffer(ac.Document.Text)
	schema := resolveEffectiveEnvSchema(ac)
	schemaByKey := make(map[string]EnvKeySymbol, len(schema))
	for _, s := range schema {
		schemaByKey[s.Key] = s
	}
	entryByKey := make(map[string]envEntry, len(parsed.entries))
	for _, e := range parsed.entries {
		if _, exists := entryByKey[e.key]; !exists {
			entryByKey[e.key] = e
		}
	}

	pos := params.Position
	// Jump from `${VAR}` to `VAR=...` in current `.env` (or `.env.example`)
	for _, ref := range parsed.refs {
		if ref.fullRange.Contains(pos) {
			if e, ok := entryByKey[ref.name]; ok {
				return []Location{{URI: ac.Document.URI, Range: e.keyRange}}
			}
			if sk, ok := schemaByKey[ref.name]; ok && sk.URI != "" {
				return []Location{{URI: sk.URI, Range: sk.SelectionRange}}
			}
		}
	}
	// Jump from `KEY=...` in `.env` to `.env.example` schema declaration
	if !isEnvExampleURI(ac.Document.URI) {
		for _, e := range parsed.entries {
			if e.keyRange.Contains(pos) {
				if sk, ok := schemaByKey[e.key]; ok && sk.URI != "" {
					return []Location{{URI: sk.URI, Range: sk.SelectionRange}}
				}
			}
		}
	}
	return nil
}

func envDocumentSymbols(doc Document) []DocumentSymbol {
	parsed := parseEnvBuffer(doc.Text)
	syms := make([]DocumentSymbol, 0, len(parsed.entries))
	for _, e := range parsed.entries {
		val := unquoteEnvVal(e.rawVal, e.quote)
		if len(val) > 32 {
			val = val[:29] + "..."
		}
		// Redact secret-looking keys in symbol detail display
		upperKey := strings.ToUpper(e.key)
		if strings.Contains(upperKey, "SECRET") || strings.Contains(upperKey, "PASSWORD") || strings.Contains(upperKey, "TOKEN") || strings.Contains(upperKey, "KEY") {
			if !isEnvExampleURI(doc.URI) && val != "" && !unicode.IsSpace(rune(val[0])) {
				val = "***"
			}
		}
		syms = append(syms, DocumentSymbol{
			Name:           e.key,
			Detail:         val,
			Kind:           SymbolKindConstant,
			Range:          e.lineRange,
			SelectionRange: e.keyRange,
		})
	}
	return syms
}
