package colors

import (
	"bytes"
	"io"
	"strings"
	"unicode/utf8"
)

// Trusted marks a string whose contents—including any embedded ECMA-48 / ANSI
// escape sequences—have been explicitly verified by the caller and may pass
// through rendering without terminal-control sanitization.
//
// Trust Boundary:
// Never cast untrusted external text (such as filenames, CLI arguments, HTTP
// headers, database values, or remote error strings) to Trusted. Use ordinary
// string values so Style and Renderer sanitize them automatically.
type Trusted string

// String returns the underlying raw string.
func (t Trusted) String() string {
	return string(t)
}

const (
	// maxCSIParamBytes bounds the maximum parameter+intermediate byte length of a
	// single CSI sequence before the sanitizer aborts the sequence as malformed.
	maxCSIParamBytes = 256
	// maxControlStringBytes bounds the maximum payload of an unterminated OSC, DCS,
	// APC, PM, or SOS control string before the sanitizer aborts the sequence.
	maxControlStringBytes = 4096
)

// needsSanitize performs a fast O(N) check to see if s contains only safe
// printable ASCII (0x20..0x7E), '\n' (0x0A), or '\t' (0x09).
// If needsSanitize returns false, Sanitize(s) can return s with zero allocations.
func needsSanitize(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 0x20 && b <= 0x7e {
			continue
		}
		if b == '\n' || b == '\t' {
			continue
		}
		return true
	}
	return false
}

// Sanitize removes terminal control sequences and unsafe control characters from
// untrusted external text in a single bounded O(N) pass.
//
// Sanitize guarantees that its returned string:
//   - Is valid UTF-8 (replacing malformed byte sequences with U+FFFD ” without
//     interpreting valid UTF-8 continuation bytes 0x80..0xBF as C1 controls).
//   - Contains no ESC (0x1B) bytes or CSI, OSC (window titles, OSC 8 hyperlinks,
//     OSC 52 clipboard commands), DCS, APC, PM, SOS, or 2-byte escape sequences.
//   - Contains no 8-bit C1 control characters (U+0080..U+009F, including 8-bit CSI/OSC).
//   - Contains no C0 control characters (0x00..0x1F) or DEL (0x7F), except permitted
//     whitespace: '\n' (0x0A), '\t' (0x09), and '\r\n' (0x0D 0x0A).
//   - Contains no bare carriage returns ('\r' not followed by '\n') that could
//     overwrite preceding text on the current terminal line.
//   - Contains no Unicode bidirectional override controls (U+202A..U+202E,
//     U+2066..U+2069, U+200E, U+200F, U+061C).
//   - Is idempotent: Sanitize(Sanitize(s)) == Sanitize(s) for all inputs s.
//
// Scope limits:
// Terminal-control sanitization protects terminal emulators and log readers from
// escape-sequence injection and line-overwrite spoofing. It does not prevent visual
// homoglyph spoofing and does not escape HTML, SQL, or shell metacharacters.
func Sanitize(s string) string {
	if s == "" || !needsSanitize(s) {
		return s
	}
	var buf bytes.Buffer
	buf.Grow(len(s))
	var ss streamSanitizerCore
	ss.writeString(&buf, s)
	ss.flush(&buf)
	return buf.String()
}

// SanitizeBytes sanitizes b using the same policy as Sanitize and returns a new slice.
func SanitizeBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	var buf bytes.Buffer
	buf.Grow(len(b))
	var ss streamSanitizerCore
	ss.writeBytes(&buf, b)
	ss.flush(&buf)
	return buf.Bytes()
}

// SanitizeSingleLine sanitizes s via Sanitize and replaces all line breaks ('\r\n', '\n')
// and tabs ('\t') with single ASCII spaces for single-line diagnostic fields.
func SanitizeSingleLine(s string) string {
	clean := Sanitize(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	var b strings.Builder
	b.Grow(len(clean))
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if c == '\r' {
			if i+1 < len(clean) && clean[i+1] == '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		if c == '\n' || c == '\t' {
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// StripSGR removes only ECMA-48 Select Graphic Rendition (SGR) escape sequences
// ("\x1b[...m" where parameters consist of '0'-'9', ';', or ':') from s.
//
// Warning: StripSGR is intended for measuring or comparing known styled output.
// It does NOT strip cursor movement, OSC commands, C0/C1 controls, or bare '\r'.
// Always use Sanitize for untrusted external text.
func StripSGR(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == ';' || s[j] == ':') {
				j++
			}
			if j < len(s) && s[j] == 'm' {
				i = j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// StripANSI removes ANSI/ECMA-48 escape sequences (CSI, OSC, DCS, APC, PM, SOS,
// 2-byte ESC sequences, and 8-bit C1 CSI/OSC sequences) from s while preserving
// C0 characters (such as '\r', '\b', '\n', '\t') and valid UTF-8 text.
//
// Warning: StripANSI does not strip C0 control characters (like bare '\r' or '\x08')
// or replace invalid UTF-8. Use Sanitize for untrusted external input.
func StripANSI(s string) string {
	if s == "" {
		return ""
	}
	hasEsc := false
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b || s[i] >= 0x80 {
			hasEsc = true
			break
		}
	}
	if !hasEsc {
		return s
	}
	var buf bytes.Buffer
	buf.Grow(len(s))
	var ss streamSanitizerCore
	ss.keepC0 = true
	ss.writeString(&buf, s)
	ss.flush(&buf)
	return buf.String()
}

type sanState uint8

const (
	sanStateNormal sanState = iota
	sanStateEsc
	sanStateEscInter
	sanStateCSI
	sanStateOSC
	sanStateOSCEsc
	sanStateCtrlString
	sanStateCtrlStringEsc
)

// streamSanitizerCore implements the bounded O(1)-memory streaming state machine.
type streamSanitizerCore struct {
	state     sanState
	seqBytes  int
	utf8Buf   [4]byte
	utf8Len   int
	pendingCR bool
	keepC0    bool
}

func (s *streamSanitizerCore) writeString(dst *bytes.Buffer, str string) {
	for i := 0; i < len(str); i++ {
		s.feedByte(dst, str[i])
	}
}

func (s *streamSanitizerCore) writeBytes(dst *bytes.Buffer, p []byte) {
	for i := 0; i < len(p); i++ {
		s.feedByte(dst, p[i])
	}
}

func (s *streamSanitizerCore) feedByte(dst *bytes.Buffer, b byte) {
	if s.utf8Len == 0 {
		if b < 0x80 {
			s.feedRune(dst, rune(b), true)
			return
		}
		// Must be a valid UTF-8 starter byte (0xC2..0xF4).
		if b < 0xc2 || b > 0xf4 {
			s.emitInvalidUTF8(dst)
			return
		}
		s.utf8Buf[0] = b
		s.utf8Len = 1
		return
	}

	// Currently accumulating a multi-byte UTF-8 rune.
	// Check if b is a valid continuation byte (0x80..0xBF).
	if b < 0x80 || b > 0xbf {
		// Incomplete multi-byte sequence was interrupted by a non-continuation byte.
		s.utf8Len = 0
		s.emitInvalidUTF8(dst)
		// Re-process b as a fresh byte so an injected 0x1B (ESC) is never swallowed!
		s.feedByte(dst, b)
		return
	}

	s.utf8Buf[s.utf8Len] = b
	s.utf8Len++
	if utf8.FullRune(s.utf8Buf[:s.utf8Len]) {
		r, width := utf8.DecodeRune(s.utf8Buf[:s.utf8Len])
		if r == utf8.RuneError && width == 1 {
			// Invalid prefix; flush replacement and re-feed remaining continuation bytes
			s.utf8Len = 0
			s.emitInvalidUTF8(dst)
			return
		}
		s.utf8Len = 0
		s.feedRune(dst, r, true)
		return
	}
	if s.utf8Len >= 4 {
		s.utf8Len = 0
		s.emitInvalidUTF8(dst)
	}
}

func (s *streamSanitizerCore) emitInvalidUTF8(dst *bytes.Buffer) {
	if s.state == sanStateNormal {
		if s.pendingCR {
			if s.keepC0 {
				dst.WriteByte('\r')
			}
			s.pendingCR = false
		}
		dst.WriteRune(utf8.RuneError)
	}
}

func (s *streamSanitizerCore) feedRune(dst *bytes.Buffer, r rune, validUTF8 bool) {
	for {
		switch s.state {
		case sanStateNormal:
			if s.pendingCR {
				s.pendingCR = false
				if r == '\n' {
					dst.WriteString("\r\n")
					return
				}
				if s.keepC0 {
					dst.WriteByte('\r')
				}
			}
			if r == '\r' {
				s.pendingCR = true
				return
			}
			if r == 0x1b {
				s.state = sanStateEsc
				s.seqBytes = 0
				return
			}
			// 8-bit C1 control initiators
			if r == 0x9b {
				s.state = sanStateCSI
				s.seqBytes = 0
				return
			}
			if r == 0x9d {
				s.state = sanStateOSC
				s.seqBytes = 0
				return
			}
			if r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f {
				s.state = sanStateCtrlString
				s.seqBytes = 0
				return
			}
			if r == '\n' || r == '\t' {
				dst.WriteByte(byte(r))
				return
			}
			if s.keepC0 {
				if r >= 0x80 && r <= 0x9f {
					return
				}
				if !validUTF8 {
					dst.WriteRune(utf8.RuneError)
					return
				}
				dst.WriteRune(r)
				return
			}
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) || isBidiControl(r) {
				return
			}
			if !validUTF8 {
				dst.WriteRune(utf8.RuneError)
				return
			}
			dst.WriteRune(r)
			return

		case sanStateEsc:
			switch {
			case r == '[':
				s.state = sanStateCSI
				s.seqBytes = 0
				return
			case r == ']':
				s.state = sanStateOSC
				s.seqBytes = 0
				return
			case r == 'P' || r == '_' || r == '^' || r == 'X':
				s.state = sanStateCtrlString
				s.seqBytes = 0
				return
			case r == 0x1b:
				s.seqBytes = 0
				return
			case r >= 0x20 && r <= 0x2f:
				s.state = sanStateEscInter
				s.seqBytes = 1
				return
			case r >= 0x30 && r <= 0x7e:
				// 2-byte ESC sequence finished (e.g., ESC c, ESC 7, ESC 8)
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			default:
				// Unrecognized byte after bare ESC: drop ESC and re-evaluate r in normal state.
				s.state = sanStateNormal
				s.seqBytes = 0
				continue
			}

		case sanStateEscInter:
			if r >= 0x20 && r <= 0x2f && s.seqBytes < 4 {
				s.seqBytes++
				return
			}
			if r >= 0x30 && r <= 0x7e {
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			}
			s.state = sanStateNormal
			s.seqBytes = 0
			continue

		case sanStateCSI:
			if (r >= 0x30 && r <= 0x3f) || (r >= 0x20 && r <= 0x2f) {
				s.seqBytes++
				if s.seqBytes >= maxCSIParamBytes {
					s.state = sanStateNormal
					s.seqBytes = 0
				}
				return
			}
			if r >= 0x40 && r <= 0x7e {
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			}
			// Interrupted CSI sequence (e.g. newline or another ESC): abort CSI and re-evaluate r.
			s.state = sanStateNormal
			s.seqBytes = 0
			continue

		case sanStateOSC:
			if r == 0x07 || r == 0x9c {
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			}
			if r == 0x1b {
				s.state = sanStateOSCEsc
				return
			}
			if r == '\n' {
				s.state = sanStateNormal
				s.seqBytes = 0
				continue
			}
			s.seqBytes++
			if s.seqBytes >= maxControlStringBytes {
				s.state = sanStateNormal
				s.seqBytes = 0
			}
			return

		case sanStateOSCEsc:
			if r == '\\' {
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			}
			s.state = sanStateEsc
			s.seqBytes = 0
			continue

		case sanStateCtrlString:
			if r == 0x07 || r == 0x9c {
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			}
			if r == 0x1b {
				s.state = sanStateCtrlStringEsc
				return
			}
			if r == '\n' {
				s.state = sanStateNormal
				s.seqBytes = 0
				continue
			}
			s.seqBytes++
			if s.seqBytes >= maxControlStringBytes {
				s.state = sanStateNormal
				s.seqBytes = 0
			}
			return

		case sanStateCtrlStringEsc:
			if r == '\\' {
				s.state = sanStateNormal
				s.seqBytes = 0
				return
			}
			s.state = sanStateEsc
			s.seqBytes = 0
			continue
		}
	}
}

func (s *streamSanitizerCore) flush(dst *bytes.Buffer) {
	if s.utf8Len > 0 {
		s.utf8Len = 0
		s.emitInvalidUTF8(dst)
	}
	if s.pendingCR {
		if s.keepC0 {
			dst.WriteByte('\r')
		}
		s.pendingCR = false
	}
	s.state = sanStateNormal
	s.seqBytes = 0
}

func isBidiControl(r rune) bool {
	if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
		return true
	}
	return r == 0x200e || r == 0x200f || r == 0x061c
}

// SanitizingWriter wraps an io.Writer and sanitizes all bytes written through it
// using a bounded O(1)-state streaming state machine.
//
// It handles multi-byte UTF-8 sequences, '\r\n' pairs, and ANSI/ECMA-48 escape
// sequences split across arbitrary Write boundaries. Call Flush at end-of-stream
// to resolve any trailing incomplete UTF-8 sequence or pending carriage return.
// SanitizingWriter never closes the underlying io.Writer.
type SanitizingWriter struct {
	dst  io.Writer
	core streamSanitizerCore
	buf  bytes.Buffer
}

// NewSanitizingWriter constructs a streaming SanitizingWriter forwarding sanitized
// output to dst.
func NewSanitizingWriter(dst io.Writer) *SanitizingWriter {
	if dst == nil {
		dst = io.Discard
	}
	return &SanitizingWriter{dst: dst}
}

// Write processes p through the streaming sanitizer and writes the sanitized bytes
// to the underlying io.Writer. It returns len(p) on success, or propagates any
// underlying write error or io.ErrShortWrite.
func (w *SanitizingWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.buf.Reset()
	w.core.writeBytes(&w.buf, p)
	out := w.buf.Bytes()
	if len(out) > 0 {
		n, err := w.dst.Write(out)
		if err != nil {
			return n, err
		}
		if n < len(out) {
			return n, io.ErrShortWrite
		}
	}
	return len(p), nil
}

// Flush completes any pending end-of-stream state (such as a trailing incomplete
// UTF-8 sequence) and writes any remaining bytes to the underlying io.Writer.
func (w *SanitizingWriter) Flush() error {
	w.buf.Reset()
	w.core.flush(&w.buf)
	out := w.buf.Bytes()
	if len(out) > 0 {
		n, err := w.dst.Write(out)
		if err != nil {
			return err
		}
		if n < len(out) {
			return io.ErrShortWrite
		}
	}
	return nil
}
