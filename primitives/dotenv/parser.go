package dotenv

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ParseMode governs how syntax, encoding, escape, and line-structure anomalies
// are handled during parsing.
type ParseMode uint8

const (
	// ModeStrict (default) enforces valid UTF-8, valid key syntax, balanced quotes,
	// known escape sequences, and absence of shell command substitution.
	ModeStrict ParseMode = iota
	// ModePermissive recovers from malformed lines, unknown escapes, and invalid
	// UTF-8 sequences while recording structured Diagnostics. Shell execution is
	// still never performed in ModePermissive.
	ModePermissive
)

// DuplicatePolicy defines how repeated declarations of the same key within a
// single file or stream are resolved.
type DuplicatePolicy uint8

const (
	// DuplicateLastWins (default) allows later declarations in the same file to
	// supersede earlier ones while recording a DiagDuplicateKey diagnostic.
	DuplicateLastWins DuplicatePolicy = iota
	// DuplicateFirstWins retains the first declaration in a file and ignores
	// subsequent declarations while recording a DiagDuplicateKey diagnostic.
	DuplicateFirstWins
	// DuplicateError fails parsing immediately with *ParseError (ErrDuplicateKey).
	DuplicateError
)

// UnresolvedPolicy defines how references to undefined variables (${MISSING} or
// $MISSING without :- / - fallback operators) are handled during interpolation.
type UnresolvedPolicy uint8

const (
	// UnresolvedError (default) fails variable resolution with *ResolutionError
	// (ErrUnresolvedVariable) so missing configuration is never silently masked.
	// Explicit fallbacks (${VAR:-default} or ${VAR:-}) remain valid and supported.
	UnresolvedError UnresolvedPolicy = iota
	// UnresolvedEmpty substitutes "" for undefined variables and records a
	// DiagUnresolvedDefaulted warning.
	UnresolvedEmpty
	// UnresolvedKeepLiteral leaves the raw expression (e.g. "${MISSING}") intact.
	UnresolvedKeepLiteral
)

type quoteKind uint8

const (
	quoteUnquoted quoteKind = iota
	quoteSingle
	quoteDouble
	quoteBacktick
)

type parsedEntry struct {
	key         string
	val         string
	file        string
	line        int
	col         int
	quote       quoteKind
	exported    bool
	needsExpand bool
}

type parseConfig struct {
	file                      string
	mode                      ParseMode
	dupPolicy                 DuplicatePolicy
	disableExpand             bool
	allowUnbracedVars         bool
	allowDotsInKeys           bool
	allowHyphensInKeys        bool
	allowLeadingDigitsInKeys  bool
	uppercaseKeys             bool
	allowBacktickQuotes       bool
	allowLiteralCommandSyntax bool
	preserveCRLF              bool
	directMap                 map[string]string
	maxValueBytes             int
}

type parseResult struct {
	entries        []parsedEntry
	diagnostics    []Diagnostic
	hasUTF8BOM     bool
	anyNeedsExpand bool
}

func parseSource(src string, cfg parseConfig) (parseResult, error) {
	var res parseResult

	// 1. Inspect leading Byte-Order Marks (BOM) before validation.
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		res.hasUTF8BOM = true
		src = src[3:]
	} else if len(src) >= 2 {
		if (src[0] == 0xFE && src[1] == 0xFF) || (src[0] == 0xFF && src[1] == 0xFE) {
			return res, &ParseError{
				File:   cfg.file,
				Line:   1,
				Column: 1,
				Code:   ErrInvalidEncoding,
				Reason: "UTF-16 byte-order mark detected; environment files must be UTF-8 encoded",
			}
		}
	}

	// 2. Validate UTF-8 and NUL-byte freedom in linear time (fast ASCII scan).
	cleaned, encDiags, err := validateEncoding(src, cfg.file, cfg.mode)
	if err != nil {
		return res, err
	}
	src = cleaned
	if len(encDiags) > 0 {
		res.diagnostics = append(res.diagnostics, encDiags...)
	}

	// Estimate entry slice capacity in O(1) without an extra scan over src.
	estLines := len(src)/48 + 4
	if estLines > 2048 {
		estLines = 2048
	}
	var seenIndex map[string]int
	if cfg.directMap == nil {
		res.entries = make([]parsedEntry, 0, estLines)
		seenIndex = make(map[string]int, estLines)
	}

	n := len(src)
	pos := 0
	line := 1
	lineStart := 0
	var retainedBytes int

	colAt := func(ls, p int) int {
		if p <= ls {
			return 1
		}
		return utf8.RuneCountInString(src[ls:p]) + 1
	}

	skipToNextLine := func() {
		for pos < n && src[pos] != '\n' {
			pos++
		}
		if pos < n && src[pos] == '\n' {
			pos++
			line++
			lineStart = pos
		}
	}

	for pos < n {
		// Skip leading horizontal spaces/tabs
		for pos < n && (src[pos] == ' ' || src[pos] == '\t') {
			pos++
		}
		if pos >= n {
			break
		}

		c := src[pos]
		// Blank line (LF or CRLF)
		if c == '\n' {
			pos++
			line++
			lineStart = pos
			continue
		}
		if c == '\r' {
			if pos+1 < n && src[pos+1] == '\n' {
				pos += 2
				line++
				lineStart = pos
				continue
			}
			// Standalone CR treated as whitespace in permissive mode, syntax error in strict mode
			if cfg.mode == ModeStrict {
				return res, &ParseError{
					File:   cfg.file,
					Line:   line,
					Column: colAt(lineStart, pos),
					Code:   ErrSyntax,
					Reason: "standalone carriage return '\\r' without '\\n'",
				}
			}
			pos++
			continue
		}
		// Full-line comment
		if c == '#' {
			skipToNextLine()
			continue
		}

		stmtLine := line
		stmtLineStart := lineStart
		stmtPos := pos
		exported := false

		// Optional 'export' keyword followed by horizontal whitespace
		if pos+6 < n && src[pos:pos+6] == "export" && (src[pos+6] == ' ' || src[pos+6] == '\t') {
			exported = true
			pos += 6
			for pos < n && (src[pos] == ' ' || src[pos] == '\t') {
				pos++
			}
		}

		// Scan key token up to '=', whitespace, or line end
		keyStart := pos
		for pos < n {
			ch := src[pos]
			if ch == '=' || ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				break
			}
			pos++
		}
		rawKey := src[keyStart:pos]

		// Skip horizontal whitespace between key and '='
		for pos < n && (src[pos] == ' ' || src[pos] == '\t') {
			pos++
		}

		// Require '=' assignment separator
		if pos >= n || src[pos] != '=' {
			if cfg.mode == ModePermissive {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Severity: SeverityWarning,
					Code:     DiagSkippedMalformedLine,
					File:     cfg.file,
					Line:     stmtLine,
					Column:   colAt(stmtLineStart, stmtPos),
					Message:  "skipped line missing '=' assignment operator",
				})
				skipToNextLine()
				continue
			}
			// Never echo raw line contents when '=' is missing in case a secret was pasted onto a bare line.
			return res, &ParseError{
				File:   cfg.file,
				Line:   stmtLine,
				Column: colAt(stmtLineStart, stmtPos),
				Code:   ErrSyntax,
				Reason: "missing '=' in variable assignment",
			}
		}

		// Validate key identifier syntax
		if rawKey == "" {
			if cfg.mode == ModePermissive {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Severity: SeverityWarning,
					Code:     DiagSkippedMalformedLine,
					File:     cfg.file,
					Line:     stmtLine,
					Column:   colAt(stmtLineStart, keyStart),
					Message:  "skipped assignment with empty variable key",
				})
				skipToNextLine()
				continue
			}
			return res, &ParseError{
				File:   cfg.file,
				Line:   stmtLine,
				Column: colAt(stmtLineStart, keyStart),
				Code:   ErrInvalidKey,
				Reason: "variable key cannot be empty",
			}
		}

		if badIdx := validateKey(rawKey, cfg); badIdx >= 0 {
			if cfg.mode == ModePermissive {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Severity: SeverityWarning,
					Code:     DiagSkippedMalformedLine,
					File:     cfg.file,
					Line:     stmtLine,
					Column:   colAt(stmtLineStart, keyStart+badIdx),
					Message:  "skipped assignment with invalid variable key syntax",
				})
				skipToNextLine()
				continue
			}
			return res, &ParseError{
				File:   cfg.file,
				Line:   stmtLine,
				Column: colAt(stmtLineStart, keyStart+badIdx),
				Code:   ErrInvalidKey,
				Reason: fmt.Sprintf("invalid character %q in variable key", rawKey[badIdx]),
			}
		}

		key := rawKey
		if cfg.uppercaseKeys {
			key = asciiUpper(key)
		}
		keyCol := colAt(stmtLineStart, keyStart)

		// Consume '='
		pos++

		// Skip horizontal whitespace immediately after '='
		hadSpaceAfterEq := false
		for pos < n && (src[pos] == ' ' || src[pos] == '\t') {
			hadSpaceAfterEq = true
			pos++
		}

		var (
			val         string
			qKind       quoteKind
			needsExpand bool
		)

		if pos >= n || src[pos] == '\n' || (src[pos] == '\r' && pos+1 < n && src[pos+1] == '\n') {
			// Empty value at EOL/EOF (e.g., KEY=)
			val = ""
			qKind = quoteUnquoted
			if pos < n {
				if src[pos] == '\r' {
					pos += 2
				} else {
					pos++
				}
				line++
				lineStart = pos
			}
		} else if src[pos] == '#' && hadSpaceAfterEq {
			// Empty value followed by inline comment (e.g., KEY= # comment)
			val = ""
			qKind = quoteUnquoted
			skipToNextLine()
		} else {
			ch := src[pos]
			switch ch {
			case '\'':
				qKind = quoteSingle
				var pErr *ParseError
				val, pos, line, lineStart, pErr = parseSingleOrBacktickQuoted(src, pos, line, lineStart, '\'', cfg, colAt)
				if pErr != nil {
					pErr.Key = key
					if cfg.mode == ModePermissive {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Severity: SeverityWarning,
							Code:     DiagSkippedMalformedLine,
							File:     cfg.file,
							Line:     pErr.Line,
							Column:   pErr.Column,
							Key:      key,
							Message:  pErr.Reason,
						})
						skipToNextLine()
						continue
					}
					return res, pErr
				}
			case '`':
				if !cfg.allowBacktickQuotes && cfg.mode == ModeStrict {
					return res, &ParseError{
						File:   cfg.file,
						Line:   line,
						Column: colAt(lineStart, pos),
						Key:    key,
						Code:   ErrCommandSubstitution,
						Reason: "backtick quotes are forbidden in strict mode (shell execution is never performed); set AllowBacktickQuotes for literal raw strings",
					}
				}
				qKind = quoteBacktick
				var pErr *ParseError
				val, pos, line, lineStart, pErr = parseSingleOrBacktickQuoted(src, pos, line, lineStart, '`', cfg, colAt)
				if pErr != nil {
					pErr.Key = key
					if cfg.mode == ModePermissive {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Severity: SeverityWarning,
							Code:     DiagSkippedMalformedLine,
							File:     cfg.file,
							Line:     pErr.Line,
							Column:   pErr.Column,
							Key:      key,
							Message:  pErr.Reason,
						})
						skipToNextLine()
						continue
					}
					return res, pErr
				}
			case '"':
				qKind = quoteDouble
				var (
					escDiags []Diagnostic
					pErr     *ParseError
				)
				val, needsExpand, pos, line, lineStart, escDiags, pErr = parseDoubleQuoted(src, pos, line, lineStart, key, cfg, colAt)
				if len(escDiags) > 0 {
					res.diagnostics = append(res.diagnostics, escDiags...)
				}
				if pErr != nil {
					pErr.Key = key
					if cfg.mode == ModePermissive && pErr.Code != ErrCommandSubstitution {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Severity: SeverityWarning,
							Code:     DiagSkippedMalformedLine,
							File:     cfg.file,
							Line:     pErr.Line,
							Column:   pErr.Column,
							Key:      key,
							Message:  pErr.Reason,
						})
						skipToNextLine()
						continue
					}
					return res, pErr
				}
			default:
				qKind = quoteUnquoted
				var pErr *ParseError
				val, needsExpand, pos, line, lineStart, pErr = parseUnquoted(src, pos, line, lineStart, key, cfg, colAt)
				if pErr != nil {
					pErr.Key = key
					return res, pErr
				}
			}
		}

		if cfg.directMap != nil {
			if cfg.maxValueBytes > 0 && len(val) > cfg.maxValueBytes {
				return res, &ResolutionError{
					File:   cfg.file,
					Line:   stmtLine,
					Key:    key,
					Code:   ErrInputTooLarge,
					Reason: fmt.Sprintf("value length %d exceeds maximum %d bytes", len(val), cfg.maxValueBytes),
				}
			}
			retainedBytes += len(key) + len(val)
			cfg.directMap[key] = val
			continue
		}

		entry := parsedEntry{
			key:         key,
			val:         val,
			file:        cfg.file,
			line:        stmtLine,
			col:         keyCol,
			quote:       qKind,
			exported:    exported,
			needsExpand: needsExpand,
		}
		if needsExpand {
			res.anyNeedsExpand = true
		}

		if prevIdx, dup := seenIndex[key]; dup {
			prevLine := res.entries[prevIdx].line
			switch cfg.dupPolicy {
			case DuplicateError:
				return res, &ParseError{
					File:   cfg.file,
					Line:   stmtLine,
					Column: keyCol,
					Key:    key,
					Code:   ErrDuplicateKey,
					Reason: fmt.Sprintf("duplicate key declaration (previously declared at line %d)", prevLine),
				}
			case DuplicateFirstWins:
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Severity: SeverityWarning,
					Code:     DiagDuplicateKey,
					File:     cfg.file,
					Line:     stmtLine,
					Column:   keyCol,
					Key:      key,
					Message:  fmt.Sprintf("duplicate key ignored under first-wins policy (kept line %d)", prevLine),
				})
				continue
			default: // DuplicateLastWins
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Severity: SeverityWarning,
					Code:     DiagDuplicateKey,
					File:     cfg.file,
					Line:     stmtLine,
					Column:   keyCol,
					Key:      key,
					Message:  fmt.Sprintf("duplicate key overrides earlier declaration at line %d", prevLine),
				})
				retainedBytes += len(val) - len(res.entries[prevIdx].val)
				res.entries[prevIdx] = entry
				continue
			}
		}

		seenIndex[key] = len(res.entries)
		retainedBytes += len(key) + len(val)
		res.entries = append(res.entries, entry)
	}

	// Avoid pinning a large mostly-comment backing buffer on the heap.
	if len(src) > 64*1024 && retainedBytes*4 < len(src) {
		if cfg.directMap != nil {
			cloned := make(map[string]string, len(cfg.directMap))
			for k, v := range cfg.directMap {
				cloned[strings.Clone(k)] = strings.Clone(v)
			}
			clear(cfg.directMap)
			for k, v := range cloned {
				cfg.directMap[k] = v
			}
		} else {
			for i := range res.entries {
				res.entries[i].key = strings.Clone(res.entries[i].key)
				res.entries[i].val = strings.Clone(res.entries[i].val)
			}
		}
	}

	return res, nil
}

func validateEncoding(src, file string, mode ParseMode) (string, []Diagnostic, error) {
	// Fast word/SIMD check via Go stdlib when input is valid UTF-8 with no NUL bytes.
	if strings.IndexByte(src, 0) < 0 && utf8.ValidString(src) {
		return src, nil, nil
	}
	line := 1
	lineStart := 0
	for i := 0; i < len(src); {
		b := src[i]
		if b == 0 {
			col := utf8.RuneCountInString(src[lineStart:i]) + 1
			return "", nil, &ParseError{
				File:   file,
				Line:   line,
				Column: col,
				Code:   ErrInvalidEncoding,
				Reason: "NUL byte (0x00) is not permitted in environment files",
			}
		}
		if b < 0x80 {
			if b == '\n' {
				line++
				lineStart = i + 1
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(src[i:])
		if r == utf8.RuneError && size == 1 {
			col := utf8.RuneCountInString(src[lineStart:i]) + 1
			if mode == ModeStrict {
				return "", nil, &ParseError{
					File:   file,
					Line:   line,
					Column: col,
					Code:   ErrInvalidEncoding,
					Reason: "invalid UTF-8 byte sequence",
				}
			}
			// Permissive mode: sanitize remaining string in one pass
			return sanitizeInvalidUTF8(src, file)
		}
		i += size
	}
	return src, nil, nil
}

func sanitizeInvalidUTF8(src, file string) (string, []Diagnostic, error) {
	var b strings.Builder
	b.Grow(len(src))
	var diags []Diagnostic
	line := 1
	lineStart := 0
	for i := 0; i < len(src); {
		c := src[i]
		if c == 0 {
			col := utf8.RuneCountInString(src[lineStart:i]) + 1
			return "", nil, &ParseError{
				File:   file,
				Line:   line,
				Column: col,
				Code:   ErrInvalidEncoding,
				Reason: "NUL byte (0x00) is not permitted in environment files",
			}
		}
		if c < 0x80 {
			b.WriteByte(c)
			if c == '\n' {
				line++
				lineStart = i + 1
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(src[i:])
		if r == utf8.RuneError && size == 1 {
			col := utf8.RuneCountInString(src[lineStart:i]) + 1
			diags = append(diags, Diagnostic{
				Severity: SeverityWarning,
				Code:     DiagInvalidUTF8Replaced,
				File:     file,
				Line:     line,
				Column:   col,
				Message:  "invalid UTF-8 byte replaced with U+FFFD",
			})
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.WriteString(src[i : i+size])
		i += size
	}
	return b.String(), diags, nil
}

func validateKey(key string, cfg parseConfig) int {
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' {
			continue
		}
		if c >= '0' && c <= '9' {
			if i == 0 && !cfg.allowLeadingDigitsInKeys {
				return 0
			}
			continue
		}
		if i > 0 && c == '.' && cfg.allowDotsInKeys {
			continue
		}
		if i > 0 && c == '-' && cfg.allowHyphensInKeys {
			continue
		}
		return i
	}
	return -1
}

func parseSingleOrBacktickQuoted(
	src string,
	pos, line, lineStart int,
	delim byte,
	cfg parseConfig,
	colAt func(ls, p int) int,
) (string, int, int, int, *ParseError) {
	openLine := line
	openCol := colAt(lineStart, pos)
	pos++ // skip opening delimiter
	contentStart := pos
	hasCRLF := false
	n := len(src)

	for pos < n && src[pos] != delim {
		if src[pos] == '\r' && pos+1 < n && src[pos+1] == '\n' {
			hasCRLF = true
			pos += 2
			line++
			lineStart = pos
			continue
		}
		if src[pos] == '\n' {
			pos++
			line++
			lineStart = pos
			continue
		}
		pos++
	}

	if pos >= n {
		kindName := "single-quoted"
		if delim == '`' {
			kindName = "backtick-quoted"
		}
		return "", pos, line, lineStart, &ParseError{
			File:   cfg.file,
			Line:   openLine,
			Column: openCol,
			Code:   ErrSyntax,
			Reason: "unterminated " + kindName + " value",
		}
	}

	raw := src[contentStart:pos]
	pos++ // skip closing delimiter

	// Validate remainder of line after closing quote (only horizontal spaces or '# comment' allowed)
	pos, line, lineStart, trailErr := consumeTrailingAfterQuote(src, pos, line, lineStart, cfg, colAt)
	if trailErr != nil {
		return "", pos, line, lineStart, trailErr
	}

	if hasCRLF && !cfg.preserveCRLF {
		raw = strings.ReplaceAll(raw, "\r\n", "\n")
	}
	return raw, pos, line, lineStart, nil
}

func parseDoubleQuoted(
	src string,
	pos, line, lineStart int,
	key string,
	cfg parseConfig,
	colAt func(ls, p int) int,
) (string, bool, int, int, int, []Diagnostic, *ParseError) {
	openLine := line
	openCol := colAt(lineStart, pos)
	pos++ // skip opening '"'
	contentStart := pos

	hasEscape := false
	hasCRLF := false
	hasExpandableDollar := false
	var diags []Diagnostic
	n := len(src)

	// Pass 1a: scan to closing '"', validating escapes, command substitution, and line/col offsets.
	scanPos := pos
	scanLine := line
	scanLineStart := lineStart

	for scanPos < n && src[scanPos] != '"' {
		ch := src[scanPos]
		if ch == '\\' {
			hasEscape = true
			escCol := colAt(scanLineStart, scanPos)
			scanPos++
			if scanPos >= n {
				return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
					File:   cfg.file,
					Line:   openLine,
					Column: openCol,
					Code:   ErrSyntax,
					Reason: "unterminated double-quoted value ending in escape '\\'",
				}
			}
			esc := src[scanPos]
			switch esc {
			case 'n', 'r', 't', '"', '\\', '$', 'a', 'b', 'f', 'v', '\'':
				scanPos++
			case '\n':
				scanPos++
				scanLine++
				scanLineStart = scanPos
			case '\r':
				if scanPos+1 < n && src[scanPos+1] == '\n' {
					scanPos += 2
					scanLine++
					scanLineStart = scanPos
				} else {
					scanPos++
				}
			case 'u':
				if scanPos+4 >= n || !isHexLen(src[scanPos+1:scanPos+5]) {
					if cfg.mode == ModeStrict {
						return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
							File:   cfg.file,
							Line:   scanLine,
							Column: escCol,
							Code:   ErrSyntax,
							Reason: "invalid \\uXXXX Unicode escape sequence (expected 4 hex digits)",
						}
					}
					diags = append(diags, Diagnostic{
						Severity: SeverityWarning,
						Code:     DiagPermissiveEscape,
						File:     cfg.file,
						Line:     scanLine,
						Column:   escCol,
						Key:      key,
						Message:  "invalid \\u escape treated literally in permissive mode",
					})
					scanPos++
				} else {
					v, _ := strconv.ParseUint(src[scanPos+1:scanPos+5], 16, 32)
					if !utf8.ValidRune(rune(v)) && cfg.mode == ModeStrict {
						return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
							File:   cfg.file,
							Line:   scanLine,
							Column: escCol,
							Code:   ErrSyntax,
							Reason: "Unicode escape encodes invalid UTF-16 surrogate half",
						}
					}
					scanPos += 5
				}
			case 'U':
				if scanPos+8 >= n || !isHexLen(src[scanPos+1:scanPos+9]) {
					if cfg.mode == ModeStrict {
						return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
							File:   cfg.file,
							Line:   scanLine,
							Column: escCol,
							Code:   ErrSyntax,
							Reason: "invalid \\UXXXXXXXX Unicode escape sequence (expected 8 hex digits)",
						}
					}
					diags = append(diags, Diagnostic{
						Severity: SeverityWarning,
						Code:     DiagPermissiveEscape,
						File:     cfg.file,
						Line:     scanLine,
						Column:   escCol,
						Key:      key,
						Message:  "invalid \\U escape treated literally in permissive mode",
					})
					scanPos++
				} else {
					v, _ := strconv.ParseUint(src[scanPos+1:scanPos+9], 16, 32)
					if !utf8.ValidRune(rune(v)) && cfg.mode == ModeStrict {
						return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
							File:   cfg.file,
							Line:   scanLine,
							Column: escCol,
							Code:   ErrSyntax,
							Reason: "Unicode escape exceeds valid Unicode scalar range",
						}
					}
					scanPos += 9
				}
			default:
				if cfg.mode == ModeStrict {
					return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
						File:   cfg.file,
						Line:   scanLine,
						Column: escCol,
						Code:   ErrSyntax,
						Reason: fmt.Sprintf("unknown escape sequence '\\%c'", esc),
					}
				}
				diags = append(diags, Diagnostic{
					Severity: SeverityWarning,
					Code:     DiagPermissiveEscape,
					File:     cfg.file,
					Line:     scanLine,
					Column:   escCol,
					Key:      key,
					Message:  fmt.Sprintf("unknown escape '\\%c' preserved in permissive mode", esc),
				})
				scanPos++
			}
			continue
		}

		if ch == '$' {
			if scanPos+1 < n && src[scanPos+1] == '(' {
				if !cfg.allowLiteralCommandSyntax && cfg.mode == ModeStrict {
					return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
						File:   cfg.file,
						Line:   scanLine,
						Column: colAt(scanLineStart, scanPos),
						Code:   ErrCommandSubstitution,
						Reason: "command substitution '$(...)' is forbidden and never executed; use single quotes or '\\$(' for literal text",
					}
				}
			} else if !cfg.disableExpand {
				hasExpandableDollar = true
			}
			scanPos++
			continue
		}

		if ch == '\r' && scanPos+1 < n && src[scanPos+1] == '\n' {
			hasCRLF = true
			scanPos += 2
			scanLine++
			scanLineStart = scanPos
			continue
		}
		if ch == '\n' {
			scanPos++
			scanLine++
			scanLineStart = scanPos
			continue
		}
		scanPos++
	}

	if scanPos >= n {
		return "", false, scanPos, scanLine, scanLineStart, diags, &ParseError{
			File:   cfg.file,
			Line:   openLine,
			Column: openCol,
			Code:   ErrSyntax,
			Reason: "unterminated double-quoted value",
		}
	}

	rawInner := src[contentStart:scanPos]
	scanPos++ // consume closing '"'

	scanPos, scanLine, scanLineStart, trailErr := consumeTrailingAfterQuote(src, scanPos, scanLine, scanLineStart, cfg, colAt)
	if trailErr != nil {
		return "", false, scanPos, scanLine, scanLineStart, diags, trailErr
	}

	// If variable expansion will run on this value, keep rawInner intact so
	// escaped '\$' remains distinguishable from unescaped '$VAR' / '${VAR}'!
	if hasExpandableDollar {
		return rawInner, true, scanPos, scanLine, scanLineStart, diags, nil
	}

	// Zero-allocation fast path when no escapes or CRLF exist!
	if !hasEscape && (!hasCRLF || cfg.preserveCRLF) {
		return rawInner, false, scanPos, scanLine, scanLineStart, diags, nil
	}

	unescaped := unescapeDoubleQuotedLiteral(rawInner, cfg.preserveCRLF)
	return unescaped, false, scanPos, scanLine, scanLineStart, diags, nil
}

func unescapeDoubleQuotedLiteral(raw string, preserveCRLF bool) string {
	var b strings.Builder
	b.Grow(len(raw))
	n := len(raw)
	for i := 0; i < n; {
		ch := raw[i]
		if ch == '\r' && !preserveCRLF && i+1 < n && raw[i+1] == '\n' {
			b.WriteByte('\n')
			i += 2
			continue
		}
		if ch != '\\' {
			b.WriteByte(ch)
			i++
			continue
		}
		i++
		if i >= n {
			b.WriteByte('\\')
			break
		}
		esc := raw[i]
		switch esc {
		case 'n':
			b.WriteByte('\n')
			i++
		case 'r':
			b.WriteByte('\r')
			i++
		case 't':
			b.WriteByte('\t')
			i++
		case '"':
			b.WriteByte('"')
			i++
		case '\'':
			b.WriteByte('\'')
			i++
		case '\\':
			b.WriteByte('\\')
			i++
		case '$':
			b.WriteByte('$')
			i++
		case 'a':
			b.WriteByte('\a')
			i++
		case 'b':
			b.WriteByte('\b')
			i++
		case 'f':
			b.WriteByte('\f')
			i++
		case 'v':
			b.WriteByte('\v')
			i++
		case '\n':
			// Line continuation: swallow backslash + LF
			i++
		case '\r':
			if i+1 < n && raw[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
		case 'u':
			if i+4 < n && isHexLen(raw[i+1:i+5]) {
				v, _ := strconv.ParseUint(raw[i+1:i+5], 16, 32)
				r := rune(v)
				if !utf8.ValidRune(r) {
					r = utf8.RuneError
				}
				b.WriteRune(r)
				i += 5
			} else {
				b.WriteByte('u')
				i++
			}
		case 'U':
			if i+8 < n && isHexLen(raw[i+1:i+9]) {
				v, _ := strconv.ParseUint(raw[i+1:i+9], 16, 32)
				r := rune(v)
				if !utf8.ValidRune(r) {
					r = utf8.RuneError
				}
				b.WriteRune(r)
				i += 9
			} else {
				b.WriteByte('U')
				i++
			}
		default:
			b.WriteByte(esc)
			i++
		}
	}
	return b.String()
}

func parseUnquoted(
	src string,
	pos, line, lineStart int,
	key string,
	cfg parseConfig,
	colAt func(ls, p int) int,
) (string, bool, int, int, int, *ParseError) {
	start := pos
	end := pos // last non-trailing-whitespace index (inclusive of escaped space)
	hasSpecialEscape := false
	hasExpandableDollar := false
	n := len(src)

	for pos < n {
		ch := src[pos]
		if ch == '\n' {
			pos++
			line++
			lineStart = pos
			break
		}
		if ch == '\r' {
			if pos+1 < n && src[pos+1] == '\n' {
				pos += 2
				line++
				lineStart = pos
				break
			}
			if cfg.mode == ModeStrict {
				return "", false, pos, line, lineStart, &ParseError{
					File:   cfg.file,
					Line:   line,
					Column: colAt(lineStart, pos),
					Key:    key,
					Code:   ErrSyntax,
					Reason: "standalone carriage return '\\r' in unquoted value",
				}
			}
			pos++
			continue
		}
		// Inline comment begins at '#' when preceded by horizontal whitespace
		if ch == '#' && pos > start && (src[pos-1] == ' ' || src[pos-1] == '\t') {
			// Skip rest of comment line
			for pos < n && src[pos] != '\n' {
				pos++
			}
			if pos < n && src[pos] == '\n' {
				pos++
				line++
				lineStart = pos
			}
			break
		}
		// Unquoted escape sequences: \#, \$, \<space>, \<tab>
		if ch == '\\' && pos+1 < n {
			next := src[pos+1]
			if next == '#' || next == '$' || next == ' ' || next == '\t' {
				hasSpecialEscape = true
				pos += 2
				end = pos
				continue
			}
		}
		if ch == '$' {
			if pos+1 < n && src[pos+1] == '(' {
				if !cfg.allowLiteralCommandSyntax && cfg.mode == ModeStrict {
					return "", false, pos, line, lineStart, &ParseError{
						File:   cfg.file,
						Line:   line,
						Column: colAt(lineStart, pos),
						Key:    key,
						Code:   ErrCommandSubstitution,
						Reason: "command substitution '$(...)' is forbidden and never executed; use single quotes or '\\$' for literal text",
					}
				}
			} else if !cfg.disableExpand {
				hasExpandableDollar = true
			}
		}
		pos++
		if ch != ' ' && ch != '\t' {
			end = pos
		}
	}

	raw := src[start:end]
	if hasExpandableDollar {
		return raw, true, pos, line, lineStart, nil
	}
	if !hasSpecialEscape {
		return raw, false, pos, line, lineStart, nil
	}

	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			next := raw[i+1]
			if next == '#' || next == '$' || next == ' ' || next == '\t' {
				b.WriteByte(next)
				i++
				continue
			}
		}
		b.WriteByte(raw[i])
	}
	return b.String(), false, pos, line, lineStart, nil
}

func consumeTrailingAfterQuote(
	src string,
	pos, line, lineStart int,
	cfg parseConfig,
	colAt func(ls, p int) int,
) (int, int, int, *ParseError) {
	n := len(src)
	for pos < n && (src[pos] == ' ' || src[pos] == '\t') {
		pos++
	}
	if pos >= n {
		return pos, line, lineStart, nil
	}
	if src[pos] == '\n' {
		pos++
		line++
		lineStart = pos
		return pos, line, lineStart, nil
	}
	if src[pos] == '\r' && pos+1 < n && src[pos+1] == '\n' {
		pos += 2
		line++
		lineStart = pos
		return pos, line, lineStart, nil
	}
	if src[pos] == '#' {
		for pos < n && src[pos] != '\n' {
			pos++
		}
		if pos < n && src[pos] == '\n' {
			pos++
			line++
			lineStart = pos
		}
		return pos, line, lineStart, nil
	}

	errCol := colAt(lineStart, pos)
	if cfg.mode == ModeStrict {
		return pos, line, lineStart, &ParseError{
			File:   cfg.file,
			Line:   line,
			Column: errCol,
			Code:   ErrSyntax,
			Reason: "unexpected characters after closing quote (expected end of line or '# comment')",
		}
	}
	// Permissive mode: skip rest of line
	for pos < n && src[pos] != '\n' {
		pos++
	}
	if pos < n && src[pos] == '\n' {
		pos++
		line++
		lineStart = pos
	}
	return pos, line, lineStart, nil
}

func isHexLen(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}
