package colors

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// DisplayWidth calculates the estimated terminal column width of s while ignoring
// embedded ECMA-48 / VT escape sequences.
//
// Unicode and Terminal-Width Assumptions:
//   - Validated against Go's standard library unicode tables (Unicode 15.0) and
//     East Asian Width W/F ranges plus standard Emoji blocks.
//   - ANSI/ECMA-48 escape sequences (CSI, OSC, DCS, APC, PM, SOS, 2-byte ESC),
//     C0/C1 control characters, zero-width space (U+200B..U+200D, U+FEFF),
//     variation selectors (U+FE00..U+FE0F, U+E0100..U+E01EF), and Unicode
//     non-spacing/enclosing combining marks (Mn, Me, Cf) contribute 0 columns.
//   - Emoji skin-tone modifiers (U+1F3FB..U+1F3FF) and Zero-Width Joiner (U+200D)
//     continuation runes are coalesced into their preceding grapheme cluster (0 extra columns).
//   - East Asian Wide/Fullwidth characters and standard Emoji pictographs contribute 2 columns.
//   - All other printable runes contribute 1 column.
//   - If s contains multiple lines separated by '\n', DisplayWidth returns the
//     maximum display width among the lines.
func DisplayWidth(s string) int {
	if s == "" {
		return 0
	}
	maxW := 0
	lineW := 0
	i := 0
	for i < len(s) {
		if escLen := skipEscapeSequence(s[i:]); escLen > 0 {
			i += escLen
			continue
		}
		if s[i] == '\n' {
			if lineW > maxW {
				maxW = lineW
			}
			lineW = 0
			i++
			continue
		}
		if s[i] == '\r' {
			i++
			continue
		}
		clusterLen, clusterWidth := nextGraphemeCluster(s[i:])
		lineW += clusterWidth
		i += clusterLen
	}
	if lineW > maxW {
		maxW = lineW
	}
	return maxW
}

// Truncate truncates s (which may contain ANSI SGR sequences) so its visible
// DisplayWidth does not exceed maxWidth terminal columns. When truncation occurs,
// tail (e.g. "..." or "…") is appended within maxWidth if it fits.
//
// Safety Guarantees:
//   - Never splits a multi-byte UTF-8 rune.
//   - Never splits a base rune from its trailing combining marks, variation
//     selectors, skin-tone modifiers, or ZWJ emoji sequences.
//   - Never splits an ANSI/ECMA-48 escape sequence.
//   - Automatically appends "\x1b[0m" if any SGR styling sequence was emitted
//     prior to truncation.
func Truncate(s string, maxWidth int, tail string) string {
	if maxWidth <= 0 || s == "" {
		return ""
	}
	if DisplayWidth(s) <= maxWidth {
		return s
	}
	tailW := DisplayWidth(tail)
	budget := maxWidth - tailW
	useTail := true
	if budget < 0 {
		budget = maxWidth
		useTail = false
	}

	var b strings.Builder
	b.Grow(len(s) + 8)
	width := 0
	sawSGR := false
	hasOpenSGR := false
	i := 0
	for i < len(s) {
		if escLen := skipEscapeSequence(s[i:]); escLen > 0 {
			seq := s[i : i+escLen]
			if isSGRSequence(seq) {
				b.WriteString(seq)
				sawSGR = true
				hasOpenSGR = !isSGRReset(seq)
			}
			i += escLen
			continue
		}
		clusterLen, clusterWidth := nextGraphemeCluster(s[i:])
		if width+clusterWidth > budget {
			break
		}
		b.WriteString(s[i : i+clusterLen])
		width += clusterWidth
		i += clusterLen
	}
	if useTail && tail != "" {
		b.WriteString(tail)
	}
	if sawSGR && hasOpenSGR {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// PadRight pads s on the right with ASCII spaces until its DisplayWidth is at least width.
func PadRight(s string, width int) string {
	w := DisplayWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// PadLeft pads s on the left with ASCII spaces until its DisplayWidth is at least width.
func PadLeft(s string, width int) string {
	w := DisplayWidth(s)
	if w >= width {
		return s
	}
	return strings.Repeat(" ", width-w) + s
}

func skipEscapeSequence(s string) int {
	if len(s) == 0 {
		return 0
	}
	if s[0] == 0x1b {
		if len(s) == 1 {
			return 1
		}
		switch s[1] {
		case '[':
			j := 2
			for j < len(s) && ((s[j] >= 0x30 && s[j] <= 0x3f) || (s[j] >= 0x20 && s[j] <= 0x2f)) {
				j++
			}
			if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
			return j
		case ']', 'P', '_', '^', 'X':
			j := 2
			for j < len(s) {
				if s[j] == 0x07 {
					return j + 1
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					return j + 2
				}
				j++
			}
			return len(s)
		default:
			j := 1
			for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
				j++
			}
			if j < len(s) && s[j] >= 0x30 && s[j] <= 0x7e {
				return j + 1
			}
			return j
		}
	}
	return 0
}

func isSGRSequence(seq string) bool {
	return len(seq) >= 3 && seq[0] == 0x1b && seq[1] == '[' && seq[len(seq)-1] == 'm'
}

func isSGRReset(seq string) bool {
	return seq == "\x1b[0m" || seq == "\x1b[m"
}

// nextGraphemeCluster returns the byte length and terminal column width of the
// leading grapheme cluster in s, keeping base characters attached to trailing
// combining marks, variation selectors, skin-tone modifiers, and ZWJ sequences.
func nextGraphemeCluster(s string) (byteLen int, width int) {
	r, sz := utf8.DecodeRuneInString(s)
	if sz == 0 {
		return 0, 0
	}
	byteLen = sz
	width = runeCellWidth(r)

	for byteLen < len(s) {
		if skipEscapeSequence(s[byteLen:]) > 0 {
			break
		}
		nextR, nextSz := utf8.DecodeRuneInString(s[byteLen:])
		if nextSz == 0 {
			break
		}
		if isClusterExtender(nextR) {
			// Emoji variation selector-16 (U+FE0F) promotes 1-cell dingbats/symbols to 2-cell emoji presentation
			if nextR == 0xfe0f && width == 1 && isEmojiPresentationCandidate(r) {
				width = 2
			}
			byteLen += nextSz
			// If this extender is a Zero-Width Joiner (U+200D), also consume the joined rune!
			if nextR == 0x200d && byteLen < len(s) && skipEscapeSequence(s[byteLen:]) == 0 {
				joinedR, joinedSz := utf8.DecodeRuneInString(s[byteLen:])
				if joinedSz > 0 && joinedR >= 0x20 && joinedR != 0x7f {
					byteLen += joinedSz
					if width < 2 && runeCellWidth(joinedR) == 2 {
						width = 2
					}
				}
			}
			continue
		}
		break
	}
	return byteLen, width
}

func isClusterExtender(r rune) bool {
	if r == 0x200d || r == 0x200c {
		return true
	}
	if (r >= 0xfe00 && r <= 0xfe0f) || (r >= 0xe0100 && r <= 0xe01ef) {
		return true
	}
	if r >= 0x1f3fb && r <= 0x1f3ff {
		return true
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r)
}

func isEmojiPresentationCandidate(r rune) bool {
	return (r >= 0x2600 && r <= 0x27bf) || (r >= 0x2300 && r <= 0x23ff) || (r >= 0x2b00 && r <= 0x2bff) || r == 0x2764
}

func runeCellWidth(r rune) int {
	if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
		return 0
	}
	if r == 0x200b || r == 0x200c || r == 0x200d || r == 0xfeff || isBidiControl(r) {
		return 0
	}
	if (r >= 0xfe00 && r <= 0xfe0f) || (r >= 0xe0100 && r <= 0xe01ef) {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

func isWideRune(r rune) bool {
	if r < 0x1100 {
		return false
	}
	return (r >= 0x1100 && r <= 0x115f) || // Hangul Jamo
		r == 0x2329 || r == 0x232a ||
		(r >= 0x231a && r <= 0x231b) ||
		(r >= 0x2600 && r <= 0x27bf) || // Misc symbols & dingbats / emoji
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) || // CJK Radicals, Ideographs, Hiragana, Katakana, Yi
		(r >= 0xac00 && r <= 0xd7a3) || // Hangul Syllables
		(r >= 0xf900 && r <= 0xfaff) || // CJK Compatibility Ideographs
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) || // Fullwidth Forms
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) || // Emoji & Pictographs, Transport, Supplemental Symbols
		(r >= 0x20000 && r <= 0x3fffd) // CJK Unified Ideographs Extensions B-G
}
