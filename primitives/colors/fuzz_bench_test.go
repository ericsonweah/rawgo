package colors_test

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ericsonweah/rawgo/primitives/colors"
)

func FuzzSanitize(f *testing.F) {
	seeds := [][]byte{
		[]byte("plain ascii message\n"),
		[]byte("bad\x1b[31mred\x1b[0m\x1b[2J\x1b]0;title\x07\r\x00"),
		[]byte("\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\"),
		[]byte("\x1bP1$r0m\x1b\\\x1b_apc\x1b\\\x1b^pm\x1b\\\x1bXsos\x1b\\"),
		[]byte("utf8: 日本語 🚀 café \xc2\x1b[2J\xff\xfe"),
		[]byte("c1: \u009b31m\u009d0;title\u009ccrlf:\r\nbarecr:\rend"),
		[]byte("bidi: \u202eevil\u202c"),
	}
	for _, s := range seeds {
		f.Add(s, uint8(3))
	}

	f.Fuzz(func(t *testing.T, raw []byte, chunkStep uint8) {
		out := colors.Sanitize(string(raw))
		if !utf8.ValidString(out) {
			t.Fatalf("Sanitize returned invalid UTF-8 for input %x", raw)
		}
		// Idempotence
		if twice := colors.Sanitize(out); twice != out {
			t.Fatalf("Sanitize not idempotent:\nonce:  %q\ntwice: %q", out, twice)
		}
		// Absence of forbidden control characters and bare '\r'
		for i := 0; i < len(out); i++ {
			b := out[i]
			if b == 0x1b || b == 0x7f {
				t.Fatalf("Sanitize left forbidden byte 0x%02x in %q", b, out)
			}
			if b == '\r' {
				if i+1 >= len(out) || out[i+1] != '\n' {
					t.Fatalf("Sanitize left bare CR at index %d in %q", i, out)
				}
				continue
			}
			if b < 0x20 && b != '\n' && b != '\t' {
				t.Fatalf("Sanitize left C0 control 0x%02x in %q", b, out)
			}
		}
		for _, r := range out {
			if r >= 0x80 && r <= 0x9f {
				t.Fatalf("Sanitize left C1 control rune U+%04X in %q", r, out)
			}
		}

		// Streaming equivalence check
		step := int(chunkStep%16) + 1
		var streamBuf bytes.Buffer
		sw := colors.NewSanitizingWriter(&streamBuf)
		for i := 0; i < len(raw); i += step {
			end := i + step
			if end > len(raw) {
				end = len(raw)
			}
			if _, err := sw.Write(raw[i:end]); err != nil {
				t.Fatalf("SanitizingWriter.Write failed: %v", err)
			}
		}
		if err := sw.Flush(); err != nil {
			t.Fatalf("SanitizingWriter.Flush failed: %v", err)
		}
		if streamBuf.String() != out {
			t.Fatalf("streaming sanitizer mismatch (step=%d):\ngot:  %q\nwant: %q", step, streamBuf.String(), out)
		}
	})
}

func FuzzStyleNestedRender(f *testing.F) {
	f.Add("outer-prefix ", "inner-body", " outer-suffix", uint8(240), uint8(100), uint8(50), uint8(3))
	f.Add("line1\nline2\r\n", "\x1b[2Jevil\r", "100%s", uint8(0), uint8(255), uint8(128), uint8(1))

	f.Fuzz(func(t *testing.T, a, b, c string, r, g, bl, depthRaw uint8) {
		depth := colors.ColorDepth(depthRaw % 4)
		prof := colors.NewProfile(depth, depthRaw%2 == 0)

		outer := colors.NewStyle().Foreground(colors.RGB(r, g, bl)).Bold()
		inner := colors.NewStyle().Foreground(colors.Index256(r)).Dim().Underline()

		rendered := outer.SprintWith(prof, a, inner.Span(b), c)
		if !utf8.ValidString(rendered) {
			t.Fatalf("nested render produced invalid UTF-8")
		}
		stripped := colors.StripSGR(rendered)
		wantPlain := colors.Sanitize(a) + colors.Sanitize(b) + colors.Sanitize(c)
		if stripped != wantPlain {
			t.Fatalf("stripped nested output mismatch:\ngot:  %q\nwant: %q", stripped, wantPlain)
		}
		if depth == colors.DepthNone && !prof.AllowAttributes() && rendered != wantPlain {
			t.Fatalf("expected zero escape sequences when styling disabled, got %q", rendered)
		}
	})
}

func BenchmarkShortCLIMessage(b *testing.B) {
	prof := colors.DefaultProfile()
	style := colors.NewStyle().Foreground(colors.Green).Bold()
	msg := "[OK] service worker listening on 127.0.0.1:8080 (ready in 12ms)"
	b.SetBytes(int64(len(msg)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = style.RenderWith(prof, msg)
	}
}

func BenchmarkLongText4KiB(b *testing.B) {
	prof := colors.DefaultProfile()
	style := colors.NewStyle().Foreground(colors.Cyan)
	line := "2026-11-06T12:00:00Z INFO request completed status=200 latency=1.42ms path=/api/v1/health\n"
	longText := strings.Repeat(line, 46) // ~4,140 bytes
	b.SetBytes(int64(len(longText)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = style.RenderWith(prof, longText)
	}
}

func BenchmarkNestedStyles3Levels(b *testing.B) {
	prof := colors.DefaultProfile()
	s1 := colors.NewStyle().Foreground(colors.Red).Bold()
	s2 := colors.NewStyle().Foreground(colors.Blue).Dim().Underline()
	s3 := colors.NewStyle().Foreground(colors.RGB(0, 220, 130)).Italic()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = s1.SprintWith(prof, "outer [", s2.Span("mid (", s3.Span("inner"), ") end-mid"), "] end-outer")
	}
}

func BenchmarkDisabledStylingPlain(b *testing.B) {
	prof := colors.PlainProfile()
	style := colors.NewStyle().Foreground(colors.RGB(255, 80, 40)).Bold().Underline()
	msg := "[OK] service worker listening on 127.0.0.1:8080 (ready in 12ms)"
	b.SetBytes(int64(len(msg)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = style.RenderWith(prof, msg)
	}
}

func BenchmarkRGBDowngradeTo256AndBasic16(b *testing.B) {
	c := colors.RGB(214, 93, 14)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = c.Downgrade(colors.DepthANSI256)
		_ = c.Downgrade(colors.DepthBasic16)
	}
}

func BenchmarkSanitizeCleanASCII(b *testing.B) {
	clean := "2026-11-06T12:00:00Z [INFO] worker=4 job=reconcile_invoices duration=4.2ms status=completed\n"
	b.SetBytes(int64(len(clean)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = colors.Sanitize(clean)
	}
}

func BenchmarkSanitizeAdversarial1KiB(b *testing.B) {
	chunk := "user=\x1b[31madmin\x1b]0;pwn\x07\x1b]8;;http://evil\x1b\\click\x1b]8;;\x1b\\\roverwrite\xc2\x1b[2J日本語\n"
	payload := strings.Repeat(chunk, 12) // ~1,044 bytes
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = colors.Sanitize(payload)
	}
}

func BenchmarkWriterOutputDiscard(b *testing.B) {
	prof := colors.DefaultProfile()
	style := colors.NewStyle().Foreground(colors.Green).Bold()
	w := colors.NewWriter(io.Discard, prof, style)
	msg := []byte("[OK] checkpoint persisted in 1.1ms\n")
	b.SetBytes(int64(len(msg)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = w.Write(msg)
	}
}
