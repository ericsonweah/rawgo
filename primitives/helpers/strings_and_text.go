package helpers

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Version is the semantic version of rawgo-helpers (primitives/helpers).
const Version = "v0.2.0"

// ErrUnclosedQuote is returned by TokenizeQuoted when a quoted string is not terminated.
var ErrUnclosedQuote = errors.New("helpers: unclosed quote in tokenized string")

// Words splits a string into words while preserving acronym boundaries
// (e.g., "HTTPGatewayV2" -> ["HTTP", "Gateway", "V2"]).
func Words(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	isASCII := true
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			isASCII = false
			break
		}
	}
	if isASCII {
		out := make([]string, 0, 8)
		start := -1
		for i := 0; i < len(s); i++ {
			c := s[i]
			isLower := c >= 'a' && c <= 'z'
			isUpper := c >= 'A' && c <= 'Z'
			isDigit := c >= '0' && c <= '9'
			if !isLower && !isUpper && !isDigit {
				if start >= 0 && i > start {
					out = append(out, s[start:i])
				}
				start = -1
				continue
			}
			if start < 0 {
				start = i
				continue
			}
			prev := s[i-1]
			prevLower := prev >= 'a' && prev <= 'z'
			prevUpper := prev >= 'A' && prev <= 'Z'
			prevDigit := prev >= '0' && prev <= '9'
			if (prevLower && isUpper) || (prevDigit && isUpper) {
				out = append(out, s[start:i])
				start = i
				continue
			}
			if prevUpper && isUpper && i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z' {
				out = append(out, s[start:i])
				start = i
				continue
			}
		}
		if start >= 0 && len(s) > start {
			out = append(out, s[start:])
		}
		return out
	}

	runes := []rune(s)
	var out []string
	start := -1

	flush := func(end int) {
		if start >= 0 && end > start {
			out = append(out, string(runes[start:end]))
		}
		start = -1
	}

	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush(i)
			continue
		}
		if start < 0 {
			start = i
			continue
		}
		prev := runes[i-1]
		if unicode.IsLower(prev) && unicode.IsUpper(r) {
			flush(i)
			start = i
			continue
		}
		if unicode.IsDigit(prev) && unicode.IsUpper(r) {
			flush(i)
			start = i
			continue
		}
		if unicode.IsUpper(prev) && unicode.IsUpper(r) && i+1 < len(runes) && unicode.IsLower(runes[i+1]) {
			flush(i)
			start = i
			continue
		}
	}
	flush(len(runes))
	return out
}

// ToSnake converts a string to lower_snake_case.
func ToSnake(s string) string {
	words := Words(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + len(words))
	for i, w := range words {
		if i > 0 {
			b.WriteByte('_')
		}
		b.WriteString(strings.ToLower(w))
	}
	return b.String()
}

// ToKebab converts a string to lower-kebab-case.
func ToKebab(s string) string {
	words := Words(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + len(words))
	for i, w := range words {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(strings.ToLower(w))
	}
	return b.String()
}

// ToCamel converts a string to lowerCamelCase.
func ToCamel(s string) string {
	words := Words(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i, w := range words {
		lower := strings.ToLower(w)
		if i == 0 {
			b.WriteString(lower)
			continue
		}
		r, width := utf8.DecodeRuneInString(lower)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(lower[width:])
	}
	return b.String()
}

// ToPascal converts a string to UpperPascalCase.
func ToPascal(s string) string {
	words := Words(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, w := range words {
		lower := strings.ToLower(w)
		r, width := utf8.DecodeRuneInString(lower)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(lower[width:])
	}
	return b.String()
}

// ToSlug converts a string into a URL-safe ASCII slug with Latin diacritic folding.
func ToSlug(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevHyphen := false
	for _, r := range strings.ToLower(s) {
		mapped := foldDiacriticRune(r)
		if (mapped >= 'a' && mapped <= 'z') || (mapped >= '0' && mapped <= '9') {
			b.WriteRune(mapped)
			prevHyphen = false
		} else if b.Len() > 0 && !prevHyphen {
			b.WriteByte('-')
			prevHyphen = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

func foldDiacriticRune(r rune) rune {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā':
		return 'a'
	case 'ç', 'ć', 'č':
		return 'c'
	case 'è', 'é', 'ê', 'ë', 'ē':
		return 'e'
	case 'ì', 'í', 'î', 'ï', 'ī':
		return 'i'
	case 'ñ', 'ń':
		return 'n'
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'ō':
		return 'o'
	case 'ù', 'ú', 'û', 'ü', 'ū':
		return 'u'
	case 'ý', 'ÿ':
		return 'y'
	case 'ž', 'ź', 'ż':
		return 'z'
	case 'ł':
		return 'l'
	default:
		return r
	}
}

// PadLeft pads s on the left with padRune up to targetRuneWidth runes.
func PadLeft(s string, targetRuneWidth int, padRune rune) string {
	if padRune == 0 {
		padRune = ' '
	}
	n := utf8.RuneCountInString(s)
	if n >= targetRuneWidth {
		return s
	}
	padCount := targetRuneWidth - n
	return strings.Repeat(string(padRune), padCount) + s
}

// PadRight pads s on the right with padRune up to targetRuneWidth runes.
func PadRight(s string, targetRuneWidth int, padRune rune) string {
	if padRune == 0 {
		padRune = ' '
	}
	n := utf8.RuneCountInString(s)
	if n >= targetRuneWidth {
		return s
	}
	padCount := targetRuneWidth - n
	return s + strings.Repeat(string(padRune), padCount)
}

// PadCenter centers s within targetRuneWidth runes using padRune.
func PadCenter(s string, targetRuneWidth int, padRune rune) string {
	if padRune == 0 {
		padRune = ' '
	}
	n := utf8.RuneCountInString(s)
	if n >= targetRuneWidth {
		return s
	}
	total := targetRuneWidth - n
	left := total / 2
	right := total - left
	padStr := string(padRune)
	return strings.Repeat(padStr, left) + s + strings.Repeat(padStr, right)
}

// TruncateMiddle truncates s to maxRunes by preserving the beginning and end and inserting placeholder in the middle.
func TruncateMiddle(s string, maxRunes int, placeholder string) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	phRunes := []rune(placeholder)
	if len(phRunes) >= maxRunes {
		return string(phRunes[:maxRunes])
	}
	remain := maxRunes - len(phRunes)
	head := (remain + 1) / 2
	tail := remain - head
	return string(runes[:head]) + placeholder + string(runes[len(runes)-tail:])
}

// TruncateWords truncates s after maxWords whitespace-separated words and appends suffix if truncated.
func TruncateWords(s string, maxWords int, suffix string) string {
	if maxWords <= 0 {
		return ""
	}
	fields := strings.Fields(s)
	if len(fields) <= maxWords {
		return strings.Join(fields, " ")
	}
	return strings.Join(fields[:maxWords], " ") + suffix
}

// WordWrap wraps text at whitespace boundaries so lines do not exceed maxWidth runes where possible.
func WordWrap(s string, maxWidth int) string {
	if maxWidth <= 0 || s == "" {
		return s
	}
	var out strings.Builder
	out.Grow(len(s) + 8)
	paragraphs := strings.Split(s, "\n")
	for pIdx, para := range paragraphs {
		if pIdx > 0 {
			out.WriteByte('\n')
		}
		words := strings.Fields(para)
		if len(words) == 0 {
			continue
		}
		lineLen := 0
		for wIdx, w := range words {
			wLen := utf8.RuneCountInString(w)
			if wIdx == 0 {
				out.WriteString(w)
				lineLen = wLen
				continue
			}
			if lineLen+1+wLen <= maxWidth {
				out.WriteByte(' ')
				out.WriteString(w)
				lineLen += 1 + wLen
			} else {
				out.WriteByte('\n')
				out.WriteString(w)
				lineLen = wLen
			}
		}
	}
	return out.String()
}

// IndentLines prefixes every non-empty line in s with prefix.
func IndentLines(s, prefix string) string {
	if s == "" || prefix == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}

// Dedent removes any common leading whitespace shared across all non-empty lines in s.
func Dedent(s string) string {
	lines := strings.Split(s, "\n")
	minIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
			indent++
		}
		if minIndent == -1 || indent < minIndent {
			minIndent = indent
		}
	}
	if minIndent <= 0 {
		return s
	}
	for i, line := range lines {
		if len(line) >= minIndent {
			lines[i] = line[minIndent:]
		} else if strings.TrimSpace(line) == "" {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// Between extracts the substring strictly between the first occurrence of start and the subsequent occurrence of end.
func Between(s, start, end string) (string, bool) {
	i := strings.Index(s, start)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

// Before returns the substring before the first occurrence of sep, or s if sep is not present.
func Before(s, sep string) string {
	if sep == "" {
		return s
	}
	if idx := strings.Index(s, sep); idx >= 0 {
		return s[:idx]
	}
	return s
}

// After returns the substring after the first occurrence of sep, or "" if sep is not present.
func After(s, sep string) string {
	if sep == "" {
		return s
	}
	if idx := strings.Index(s, sep); idx >= 0 {
		return s[idx+len(sep):]
	}
	return ""
}

// EnsurePrefix returns s with prefix prepended if it does not already start with prefix.
func EnsurePrefix(s, prefix string) string {
	if strings.HasPrefix(s, prefix) {
		return s
	}
	return prefix + s
}

// EnsureSuffix returns s with suffix appended if it does not already end with suffix.
func EnsureSuffix(s, suffix string) string {
	if strings.HasSuffix(s, suffix) {
		return s
	}
	return s + suffix
}

// CollapseSpaces trims leading/trailing whitespace and collapses internal runs of whitespace into a single space.
func CollapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// StripControlChars removes non-printable ASCII/Unicode control characters except '\n', '\r', and '\t'.
func StripControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// TokenizeQuoted splits a command-like or query string into tokens while respecting
// single quotes ('...'), double quotes ("..."), and backslash escapes (\).
func TokenizeQuoted(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false

	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			inToken = true
			continue
		}
		if unicode.IsSpace(r) {
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}

	if escaped || quote != 0 {
		return nil, ErrUnclosedQuote
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// TemplateInterpolate replaces {{key}} placeholders in templateStr with values from vars in a single pass.
// Missing keys are replaced with empty strings.
func TemplateInterpolate(templateStr string, vars map[string]string) string {
	if !strings.Contains(templateStr, "{{") {
		return templateStr
	}
	var b strings.Builder
	b.Grow(len(templateStr))
	rem := templateStr
	for {
		start := strings.Index(rem, "{{")
		if start < 0 {
			b.WriteString(rem)
			break
		}
		b.WriteString(rem[:start])
		afterOpen := rem[start+2:]
		end := strings.Index(afterOpen, "}}")
		if end < 0 {
			b.WriteString(rem[start:])
			break
		}
		key := strings.TrimSpace(afterOpen[:end])
		if vars != nil {
			b.WriteString(vars[key])
		}
		rem = afterOpen[end+2:]
	}
	return b.String()
}
