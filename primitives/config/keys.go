package config

import "strings"

// EnvKeyMapper maps a canonical hierarchical dot-path (e.g. "database.primary.host")
// to a flat environment-style lookup key (e.g. "DATABASE_PRIMARY_HOST"), or maps an
// incoming environment variable name (after prefix stripping) to a canonical path.
type EnvKeyMapper func(key string) string

func trimBoundsASCII(s string) (int, int) {
	start := 0
	end := len(s)
	for start < end && isASCIISpace(s[start]) {
		start++
	}
	for end > start && isASCIISpace(s[end-1]) {
		end--
	}
	return start, end
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

// isCanonicalFlatKey reports whether s is already trimmed and contains only
// uppercase ASCII, digits, or '_' (with no '.', '\\', or lowercase letters).
func isCanonicalFlatKey(s string) bool {
	if len(s) == 0 {
		return false
	}
	if isASCIISpace(s[0]) || isASCIISpace(s[len(s)-1]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// formatFlatKeyStack writes the flat canonical key for key into buf if it fits
// and returns (length, true). Unescaped '.' becomes '_', '\.' becomes '.', and
// ASCII lowercase becomes uppercase. Returns (0, false) if key exceeds len(buf)
// or contains non-ASCII whitespace requiring unicode handling.
func formatFlatKeyStack(key string, buf *[128]byte) (int, bool) {
	start, end := trimBoundsASCII(key)
	if start >= end {
		return 0, true
	}
	if end-start > len(buf) {
		return 0, false
	}
	n := 0
	for i := start; i < end; i++ {
		c := key[i]
		if c >= 0x80 {
			return 0, false
		}
		if c == '\\' && i+1 < end && key[i+1] == '.' {
			buf[n] = '.'
			n++
			i++
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		} else if c == '.' {
			c = '_'
		}
		buf[n] = c
		n++
	}
	return n, true
}

// normalizeFlatKey produces the heap-allocated flat canonical key (e.g. "DATABASE_PRIMARY_HOST").
func normalizeFlatKey(key string) string {
	if isCanonicalFlatKey(key) {
		return key
	}
	var buf [128]byte
	if n, ok := formatFlatKeyStack(key, &buf); ok {
		if n == 0 {
			return ""
		}
		return string(buf[:n])
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == '\\' && i+1 < len(trimmed) && trimmed[i+1] == '.' {
			b.WriteByte('.')
			i++
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		} else if c == '.' {
			c = '_'
		}
		b.WriteByte(c)
	}
	return strings.ToUpper(b.String())
}

// splitPathSegments splits a hierarchical configuration path on unescaped '.'
// delimiters, unescaping '\.' to literal '.' within segment names and lowercasing
// ASCII letters for deterministic case-insensitive hierarchical resolution.
func splitPathSegments(path string) []string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil
	}
	// Fast scan if there are no backslashes
	if strings.IndexByte(trimmed, '\\') < 0 {
		rawParts := strings.Split(trimmed, ".")
		out := make([]string, 0, len(rawParts))
		for _, p := range rawParts {
			seg := strings.ToLower(strings.TrimSpace(p))
			if seg != "" {
				out = append(out, seg)
			}
		}
		return out
	}

	var out []string
	var cur strings.Builder
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == '\\' && i+1 < len(trimmed) && (trimmed[i+1] == '.' || trimmed[i+1] == '\\') {
			i++
			nc := trimmed[i]
			if nc >= 'A' && nc <= 'Z' {
				nc += 'a' - 'A'
			}
			cur.WriteByte(nc)
			continue
		}
		if c == '.' {
			seg := strings.TrimSpace(cur.String())
			if seg != "" {
				out = append(out, strings.ToLower(seg))
			}
			cur.Reset()
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		cur.WriteByte(c)
	}
	if last := strings.TrimSpace(cur.String()); last != "" {
		out = append(out, strings.ToLower(last))
	}
	return out
}

// EscapePathSegment escapes literal '.' and '\' characters in a single key segment
// so it can be safely joined into a dot-delimited hierarchical path.
func EscapePathSegment(seg string) string {
	if !strings.ContainsAny(seg, `.\`) {
		return strings.ToLower(strings.TrimSpace(seg))
	}
	s := strings.ToLower(strings.TrimSpace(seg))
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		if s[i] == '.' || s[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// joinCanonicalPath joins lowercase unescaped segments into a canonical dot-path,
// escaping any literal '.' inside individual segments as '\.'.
func joinCanonicalPath(segments []string) string {
	if len(segments) == 0 {
		return ""
	}
	if len(segments) == 1 {
		return EscapePathSegment(segments[0])
	}
	var b strings.Builder
	for i, seg := range segments {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(EscapePathSegment(seg))
	}
	return b.String()
}

// segmentsToFlatKey converts hierarchical segments (e.g. ["database", "primary", "host"])
// to the canonical flat key (e.g. "DATABASE_PRIMARY_HOST").
func segmentsToFlatKey(segments []string) string {
	if len(segments) == 0 {
		return ""
	}
	var b strings.Builder
	for i, seg := range segments {
		if i > 0 {
			b.WriteByte('_')
		}
		for j := 0; j < len(seg); j++ {
			c := seg[j]
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			b.WriteByte(c)
		}
	}
	return b.String()
}

// hasEscapedDot reports whether key contains an escaped dot sequence '\.'.
func hasEscapedDot(key string) bool {
	for i := 0; i+1 < len(key); i++ {
		if key[i] == '\\' && key[i+1] == '.' {
			return true
		}
	}
	return false
}
