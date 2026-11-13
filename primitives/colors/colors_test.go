package colors_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/ericsonweah/rawgo/primitives/colors"
)

func TestColorsAndValidation(t *testing.T) {
	p := colors.DefaultProfile()

	// 1. Standard 8 and Bright 8 foreground/background SGR codes.
	// Bright colors must use 90-97 / 100-107 and NOT emit SGR 1 (Bold).
	stdFg := colors.NewStyle().Foreground(colors.Red).RenderWith(p, "std")
	if stdFg != "\x1b[31mstd\x1b[0m" {
		t.Fatalf("expected standard red \\x1b[31mstd\\x1b[0m, got %q", stdFg)
	}
	brightFg := colors.NewStyle().Foreground(colors.BrightRed).RenderWith(p, "bright")
	if brightFg != "\x1b[91mbright\x1b[0m" {
		t.Fatalf("expected bright red \\x1b[91mbright\\x1b[0m (distinct from bold), got %q", brightFg)
	}
	brightBg := colors.NewStyle().Background(colors.BrightBlue).RenderWith(p, "bg")
	if brightBg != "\x1b[104mbg\x1b[0m" {
		t.Fatalf("expected bright blue bg \\x1b[104mbg\\x1b[0m, got %q", brightBg)
	}

	// 2. Indexed 256-color and 24-bit RGB output.
	c256, err := colors.ANSI256(208)
	if err != nil {
		t.Fatalf("unexpected error for ANSI256(208): %v", err)
	}
	out256 := colors.NewStyle().Foreground(c256).Background(colors.Index256(17)).RenderWith(p, "idx")
	if out256 != "\x1b[38;5;208;48;5;17midx\x1b[0m" {
		t.Fatalf("unexpected 256-color output: %q", out256)
	}

	cRGB, err := colors.ParseHex("#1a2b3c")
	if err != nil {
		t.Fatalf("unexpected error for ParseHex(#1a2b3c): %v", err)
	}
	outRGB := colors.NewStyle().Foreground(cRGB).Background(colors.RGB(255, 128, 0)).RenderWith(p, "rgb")
	if outRGB != "\x1b[38;2;26;43;60;48;2;255;128;0mrgb\x1b[0m" {
		t.Fatalf("unexpected TrueColor output: %q", outRGB)
	}

	shortHex, err := colors.ParseHex("f0a")
	if err != nil || shortHex != colors.RGB(255, 0, 170) {
		t.Fatalf("expected #f0a -> RGB(255,0,170), got %v, err=%v", shortHex, err)
	}

	// 3. Caller validation errors for invalid indices, channels, and hex strings.
	if _, err := colors.Basic16(-1); !errors.Is(err, colors.ErrInvalidColor) {
		t.Fatalf("expected ErrInvalidColor for Basic16(-1), got %v", err)
	}
	if _, err := colors.Basic16(16); !errors.Is(err, colors.ErrInvalidColor) {
		t.Fatalf("expected ErrInvalidColor for Basic16(16), got %v", err)
	}
	if _, err := colors.ANSI256(-5); !errors.Is(err, colors.ErrInvalidColor) {
		t.Fatalf("expected ErrInvalidColor for ANSI256(-5), got %v", err)
	}
	if _, err := colors.ANSI256(256); !errors.Is(err, colors.ErrInvalidColor) {
		t.Fatalf("expected ErrInvalidColor for ANSI256(256), got %v", err)
	}
	if _, err := colors.RGBChecked(256, 0, 0); !errors.Is(err, colors.ErrInvalidColor) {
		t.Fatalf("expected ErrInvalidColor for RGBChecked(256,0,0), got %v", err)
	}
	for _, badHex := range []string{"", "#12", "#12345", "#GGGGGG", "xyz"} {
		badC, err := colors.ParseHex(badHex)
		if !errors.Is(err, colors.ErrInvalidColor) {
			t.Fatalf("expected ErrInvalidColor for ParseHex(%q), got %v", badHex, err)
		}
		if err := colors.NewStyle().Foreground(badC).Validate(); !errors.Is(err, colors.ErrInvalidStyle) {
			t.Fatalf("expected invalid style error for bad color %q, got %v", badHex, err)
		}
	}
}

func TestAttributesAndConflictingPrecedence(t *testing.T) {
	p := colors.DefaultProfile()

	all := colors.NewStyle().
		Bold().
		Dim().
		Italic().
		Underline().
		Inverse().
		Strikethrough()
	if err := all.Validate(); err != nil {
		t.Fatalf("unexpected Validate error: %v", err)
	}
	got := all.RenderWith(p, "attr")
	if got != "\x1b[1;2;3;4;7;9mattr\x1b[0m" {
		t.Fatalf("expected all attributes \\x1b[1;2;3;4;7;9mattr\\x1b[0m, got %q", got)
	}

	// Conflicting builder calls: later call wins.
	override := all.NoBold().NoUnderline().NoStrikethrough()
	gotOverride := override.RenderWith(p, "attr")
	if gotOverride != "\x1b[2;3;7mattr\x1b[0m" {
		t.Fatalf("expected overridden attributes \\x1b[2;3;7mattr\\x1b[0m, got %q", gotOverride)
	}

	// NormalIntensity clears both Bold and Dim.
	norm := all.NormalIntensity()
	if norm.RenderWith(p, "x") != "\x1b[3;4;7;9mx\x1b[0m" {
		t.Fatalf("expected NormalIntensity to clear Bold and Dim, got %q", norm.RenderWith(p, "x"))
	}

	// Merge precedence: child overrides parent fg/bg and cleared attributes.
	parent := colors.NewStyle().Foreground(colors.Red).Background(colors.White).Bold().Underline()
	child := colors.NewStyle().Foreground(colors.Green).NoBold().Italic()
	merged := parent.Merge(child)
	if merged.RenderWith(p, "m") != "\x1b[3;4;32;47mm\x1b[0m" {
		t.Fatalf("unexpected merged style output: %q", merged.RenderWith(p, "m"))
	}
}

func TestNestedCompositionAndBoldDimRestoration(t *testing.T) {
	p := colors.DefaultProfile()

	// 1. Outer Bold+Red, Inner Dim+Underline+Blue.
	// When Inner ends, SGR 22 (normal intensity) resets BOTH Bold and Dim, so the
	// renderer must emit 22, 24 (no underline), 1 (re-enable Bold!), and 31 (restore Red).
	outer := colors.NewStyle().Foreground(colors.Red).Bold()
	inner := colors.NewStyle().Foreground(colors.Blue).Dim().Underline()

	composed := outer.SprintWith(p, "A ", inner.Span("B"), " C")
	want := "\x1b[1;31mA \x1b[2;4;34mB\x1b[22;24;1;31m C\x1b[0m"
	if composed != want {
		t.Fatalf("nested Bold+Dim restoration mismatch:\ngot:  %q\nwant: %q", composed, want)
	}

	// 2. Outer Dim+Cyan, Inner Bold+NoDim+Yellow.
	// Entering Inner clears Dim (22) and sets Bold (1) + Yellow (33).
	// Exiting Inner clears Bold (22) and re-enables outer Dim (2) + Cyan (36).
	outerDim := colors.NewStyle().Foreground(colors.Cyan).Dim()
	innerBold := colors.NewStyle().Foreground(colors.Yellow).NoDim().Bold()
	composed2 := outerDim.SprintWith(p, "start:", innerBold.Span("mid"), ":end")
	want2 := "\x1b[2;36mstart:\x1b[22;1;33mmid\x1b[22;2;36m:end\x1b[0m"
	if composed2 != want2 {
		t.Fatalf("nested Dim+Bold restoration mismatch:\ngot:  %q\nwant: %q", composed2, want2)
	}

	// 3. Explicit DefaultForeground (39) and DefaultBackground (49) inside colored outer span.
	outerBg := colors.NewStyle().Foreground(colors.Green).Background(colors.Blue)
	innerDefault := colors.NewStyle().DefaultForeground().DefaultBackground()
	composed3 := outerBg.SprintWith(p, "[", innerDefault.Span("reset-colors"), "]")
	want3 := "\x1b[32;44m[\x1b[39;49mreset-colors\x1b[32;44m]\x1b[0m"
	if composed3 != want3 {
		t.Fatalf("nested DefaultColor restoration mismatch:\ngot:  %q\nwant: %q", composed3, want3)
	}

	// 4. Adjacent spans transition directly without redundant intermediate \x1b[0m.
	adj := colors.RenderSpansWith(p,
		colors.NewStyle().Foreground(colors.Red).Span("left"),
		colors.NewStyle().Foreground(colors.Green).Span("right"),
	)
	if adj != "\x1b[31mleft\x1b[32mright\x1b[0m" {
		t.Fatalf("adjacent spans mismatch: got %q", adj)
	}

	// 5. Empty text emits zero escape sequences.
	if got := outer.RenderWith(p, ""); got != "" {
		t.Fatalf("expected empty string for empty input, got %q", got)
	}
	if got := outer.SprintWith(p, "", inner.Span("")); got != "" {
		t.Fatalf("expected empty string for empty spans, got %q", got)
	}

	// 6. Literal percent signs remain literal in Render and Sprint.
	lit := outer.RenderWith(p, "100%s %d %%")
	if lit != "\x1b[1;31m100%s %d %%\x1b[0m" {
		t.Fatalf("literal percent signs corrupted in Render: got %q", lit)
	}
	litSprint := outer.SprintWith(p, "cpu=99.5%s")
	if litSprint != "\x1b[1;31mcpu=99.5%s\x1b[0m" {
		t.Fatalf("literal percent signs corrupted in Sprint: got %q", litSprint)
	}

	// 7. Multiline '\n' and '\r\n' reset before line break and re-open on next non-empty line.
	multi := colors.NewStyle().Background(colors.Red).RenderWith(p, "line1\nline2\r\n\nline3\n")
	wantMulti := "\x1b[41mline1\x1b[0m\n\x1b[41mline2\x1b[0m\r\n\n\x1b[41mline3\x1b[0m\n"
	if multi != wantMulti {
		t.Fatalf("multiline reset mismatch:\ngot:  %q\nwant: %q", multi, wantMulti)
	}

	// 8. Sprintf with both untrusted string args (sanitized) and nested Span args (styled).
	formatted := outer.SprintfWith(p, "user=%s role=%s (100%%)", "alice\x1b[2J", inner.Span("admin"))
	wantFmt := "\x1b[1;31muser=alice role=\x1b[2;4;34madmin\x1b[22;24;1;31m (100%)\x1b[0m"
	if formatted != wantFmt {
		t.Fatalf("Sprintf nested+sanitized mismatch:\ngot:  %q\nwant: %q", formatted, wantFmt)
	}
}

func TestOutputPolicyPrecedenceMatrix(t *testing.T) {
	ttyTrueColor := &colors.Capability{
		IsTerminal:         true,
		Depth:              colors.DepthTrueColor,
		SupportsAttributes: true,
		Source:             "test-tty",
	}
	nonTTY := &colors.Capability{
		IsTerminal:         false,
		Depth:              colors.DepthNone,
		SupportsAttributes: false,
		Source:             "test-pipe",
	}

	cases := []struct {
		name      string
		cfg       colors.ProfileConfig
		wantDepth colors.ColorDepth
		wantAttrs bool
	}{
		{
			name: "PolicyPlain overrides everything including TrueColor TTY and FORCE_COLOR",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyPlain,
				Attributes: colors.AttrPolicyAlways,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"FORCE_COLOR": "3", "TERM": "xterm-256color"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: false,
		},
		{
			name: "PolicyNever disables color even on TTY with FORCE_COLOR",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyNever,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"FORCE_COLOR": "3"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: false,
		},
		{
			name: "PolicyNever with AttrPolicyAlways permits attributes without color",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyNever,
				Attributes: colors.AttrPolicyAlways,
				Capability: nonTTY,
			},
			wantDepth: colors.DepthNone,
			wantAttrs: true,
		},
		{
			name: "PolicyAlways overrides NO_COLOR and non-TTY destination",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAlways,
				Capability: nonTTY,
				Env:        colors.MapEnv(map[string]string{"NO_COLOR": "1"}),
			},
			wantDepth: colors.DepthTrueColor,
			wantAttrs: true,
		},
		{
			name: "NO_COLOR non-empty disables automatic color but keeps attributes on capable TTY",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"NO_COLOR": "1", "FORCE_COLOR": "3", "TERM": "xterm-256color"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: true,
		},
		{
			name: "NO_COLOR empty string does NOT disable color on capable TTY",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"NO_COLOR": "", "TERM": "xterm-256color"}),
			},
			wantDepth: colors.DepthTrueColor,
			wantAttrs: true,
		},
		{
			name: "FORCE_COLOR=2 forces 256-color on non-TTY pipe when NO_COLOR is unset",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: nonTTY,
				Env:        colors.MapEnv(map[string]string{"FORCE_COLOR": "2"}),
			},
			wantDepth: colors.DepthANSI256,
			wantAttrs: true,
		},
		{
			name: "FORCE_COLOR=0 disables color on capable TTY",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"FORCE_COLOR": "0", "TERM": "xterm-256color"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: true,
		},
		{
			name: "CLICOLOR=0 disables automatic color on TTY",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"CLICOLOR": "0", "TERM": "xterm-256color"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: true,
		},
		{
			name: "CLICOLOR_FORCE=1 forces color on non-TTY",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: nonTTY,
				Env:        colors.MapEnv(map[string]string{"CLICOLOR_FORCE": "1", "TERM": "xterm-256color"}),
			},
			wantDepth: colors.DepthANSI256,
			wantAttrs: true,
		},
		{
			name: "TERM=dumb disables unforced color and attributes",
			cfg: colors.ProfileConfig{
				Policy:     colors.PolicyAuto,
				Capability: ttyTrueColor,
				Env:        colors.MapEnv(map[string]string{"TERM": "dumb"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: false,
		},
		{
			name: "CI=true and TERM=xterm-256color on non-TTY buffer never infer support",
			cfg: colors.ProfileConfig{
				Policy: colors.PolicyAuto,
				Writer: &bytes.Buffer{},
				Env:    colors.MapEnv(map[string]string{"CI": "true", "TERM": "xterm-256color", "COLORTERM": "truecolor"}),
			},
			wantDepth: colors.DepthNone,
			wantAttrs: false,
		},
	}

	style := colors.NewStyle().Foreground(colors.RGB(10, 200, 100)).Bold()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prof := colors.ResolveProfile(tc.cfg)
			if prof.ColorDepth() != tc.wantDepth {
				t.Fatalf("got ColorDepth=%v, want %v (reason=%s)", prof.ColorDepth(), tc.wantDepth, prof.Reason())
			}
			if prof.AllowAttributes() != tc.wantAttrs {
				t.Fatalf("got AllowAttributes=%v, want %v (reason=%s)", prof.AllowAttributes(), tc.wantAttrs, prof.Reason())
			}
			out := style.RenderWith(prof, "msg")
			if tc.wantDepth == colors.DepthNone && !tc.wantAttrs {
				if out != "msg" {
					t.Fatalf("expected plain 'msg', got %q", out)
				}
			}
			if tc.wantDepth == colors.DepthNone && tc.wantAttrs {
				if out != "\x1b[1mmsg\x1b[0m" {
					t.Fatalf("expected attribute-only '\\x1b[1mmsg\\x1b[0m', got %q", out)
				}
			}
		})
	}

	// Verify /dev/null (an os.ModeCharDevice on Unix) is excluded by HeuristicStdioDetector
	if devNull, err := os.Open(os.DevNull); err == nil {
		defer devNull.Close()
		prof := colors.ResolveProfile(colors.ProfileConfig{
			Policy: colors.PolicyAuto,
			Writer: devNull,
			Env:    colors.MapEnv(map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}),
		})
		if prof.StylingEnabled() {
			t.Fatalf("expected /dev/null to be rejected by terminal detector, got reason=%s", prof.Reason())
		}
	}
}

func TestColorDowngradeDeterminism(t *testing.T) {
	orange := colors.RGB(255, 135, 0) // exact xterm cube index 208 (255, 135, 0)

	// TrueColor -> TrueColor
	pTrue := colors.NewProfile(colors.DepthTrueColor, true)
	if got := colors.NewStyle().Foreground(orange).RenderWith(pTrue, "x"); got != "\x1b[38;2;255;135;0mx\x1b[0m" {
		t.Fatalf("TrueColor mismatch: %q", got)
	}

	// TrueColor -> ANSI256
	p256 := colors.NewProfile(colors.DepthANSI256, true)
	if got := colors.NewStyle().Foreground(orange).RenderWith(p256, "x"); got != "\x1b[38;5;208mx\x1b[0m" {
		t.Fatalf("ANSI256 downgrade mismatch: got %q, want \\x1b[38;5;208mx\\x1b[0m", got)
	}

	// Grayscale RGB(128, 128, 128) -> ANSI256 grayscale ramp (index 244 -> level 128)
	grayRGB := colors.RGB(128, 128, 128)
	if d256 := grayRGB.Downgrade(colors.DepthANSI256); d256 != colors.Index256(244) {
		t.Fatalf("expected RGB(128,128,128) -> Index256(244), got %+v", d256)
	}

	// TrueColor -> Basic16
	p16 := colors.NewProfile(colors.DepthBasic16, true)
	pureRed := colors.RGB(250, 5, 5)
	if got := colors.NewStyle().Foreground(pureRed).RenderWith(p16, "x"); got != "\x1b[91mx\x1b[0m" {
		t.Fatalf("Basic16 downgrade mismatch for pureRed: got %q, want \\x1b[91mx\\x1b[0m", got)
	}

	// Any color -> DepthNone
	pNone := colors.NewProfile(colors.DepthNone, false)
	if got := colors.NewStyle().Foreground(pureRed).Background(orange).Bold().RenderWith(pNone, "x"); got != "x" {
		t.Fatalf("DepthNone downgrade mismatch: got %q, want 'x'", got)
	}
}

func TestSanitizeAndTerminalControlSafety(t *testing.T) {
	attacks := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "CSI cursor movement and screen clear",
			input: "normal\x1b[2J\x1b[H\x1b[999Atext",
			want:  "normaltext",
		},
		{
			name:  "OSC window title with BEL and ST terminators",
			input: "file\x1b]0;pwned-title\x07_\x1b]2;other-title\x1b\\name.go",
			want:  "file_name.go",
		},
		{
			name:  "OSC 8 hyperlink and OSC 52 clipboard injection",
			input: "\x1b]8;;https://evil.example\x1b\\click-me\x1b]8;;\x1b\\\x1b]52;c;cHduZWQ=\x07",
			want:  "click-me",
		},
		{
			name:  "DCS, APC, PM, SOS, and 2-byte ESC c reset",
			input: "a\x1bP1$r0m\x1b\\b\x1b_apc\x1b\\c\x1b^pm\x1b\\d\x1bXsos\x1b\\e\x1bcf",
			want:  "abcdef",
		},
		{
			name:  "8-bit C1 CSI and OSC controls",
			input: "hello\u009b31m\u009d0;title\u009cworld",
			want:  "helloworld",
		},
		{
			name:  "bare CR overwrite stripped while CRLF and LF and TAB preserved",
			input: "trusted-prefix\roverwrite\r\nsecond-line\tcol2\nthird-line\r",
			want:  "trusted-prefixoverwrite\r\nsecond-line\tcol2\nthird-line",
		},
		{
			name:  "truncated UTF-8 starter immediately before ESC does not swallow ESC sequence",
			input: "pre\xc2\x1b[2Jpost",
			want:  "pre\uFFFDpost",
		},
		{
			name:  "valid multi-byte UTF-8 continuation bytes preserved without C1 false positives",
			input: "日本語 — café — 🚀 — परिवार",
			want:  "日本語 — café — 🚀 — परिवार",
		},
		{
			name:  "Unicode bidirectional Trojan-Source overrides stripped",
			input: "access\u202etxt.exe\u202cgranted",
			want:  "accesstxt.exegranted",
		},
	}

	p := colors.DefaultProfile()
	red := colors.NewStyle().Foreground(colors.Red)

	for _, tc := range attacks {
		t.Run(tc.name, func(t *testing.T) {
			got := colors.Sanitize(tc.input)
			if got != tc.want {
				t.Fatalf("Sanitize(%q):\ngot:  %q\nwant: %q", tc.input, got, tc.want)
			}
			// Idempotence check
			if twice := colors.Sanitize(got); twice != got {
				t.Fatalf("Sanitize not idempotent: %q != %q", twice, got)
			}
			// High-level Style.Render must sanitize by default
			styled := red.RenderWith(p, tc.input)
			stripped := colors.StripSGR(styled)
			if stripped != tc.want {
				t.Fatalf("Style.Render did not sanitize untrusted input:\ngot stripped: %q\nwant:         %q", stripped, tc.want)
			}
		})
	}

	// Verify distinction between StripSGR, StripANSI, and Sanitize:
	sample := "\x1b[31mred\x1b[0m\x1b[2J\r\x07"
	if got := colors.StripSGR(sample); got != "red\x1b[2J\r\x07" {
		t.Fatalf("StripSGR should remove only SGR codes, got %q", got)
	}
	if got := colors.StripANSI(sample); got != "red\r\x07" {
		t.Fatalf("StripANSI should remove ANSI escapes but leave C0 bytes, got %q", got)
	}
	if got := colors.Sanitize(sample); got != "red" {
		t.Fatalf("Sanitize should remove all escapes and unsafe C0 bytes, got %q", got)
	}

	// Verify explicit Trusted pass-through:
	trustedOut := colors.NewStyle().Bold().RenderTrustedWith(p, colors.Trusted("\x1b[32mtrusted-green\x1b[0m-after"))
	if trustedOut != "\x1b[1m\x1b[32mtrusted-green\x1b[0m\x1b[1m-after\x1b[0m" {
		t.Fatalf("unexpected RenderTrusted output: %q", trustedOut)
	}
}

func TestStreamingSanitizerEveryByteBoundary(t *testing.T) {
	corpus := "header\r\n" +
		"utf8: 日本語 🚀 café\n" +
		"csi: \x1b[38;2;255;0;128mcolored\x1b[0m\x1b[2J\n" +
		"osc8: \x1b]8;;https://rawgo.dev\x1b\\link\x1b]8;;\x1b\\\n" +
		"osc52: \x1b]52;c;dGVzdA==\x07\n" +
		"dcs: \x1bP1$r\x1b\\done\n" +
		"c1: \u009b31mred\u009d0;title\u009c\n" +
		"bad-utf8-before-esc: \xc2\x1b[31mhidden\x1b[0m\xff\xfe\n" +
		"bare-cr: left\rright\r"

	want := colors.Sanitize(corpus)
	raw := []byte(corpus)

	// 1. Split at every single 2-piece boundary i in 0..len(raw)
	for i := 0; i <= len(raw); i++ {
		var dst bytes.Buffer
		sw := colors.NewSanitizingWriter(&dst)
		if _, err := sw.Write(raw[:i]); err != nil {
			t.Fatalf("split %d part 1 write error: %v", i, err)
		}
		if _, err := sw.Write(raw[i:]); err != nil {
			t.Fatalf("split %d part 2 write error: %v", i, err)
		}
		if err := sw.Flush(); err != nil {
			t.Fatalf("split %d flush error: %v", i, err)
		}
		if dst.String() != want {
			t.Fatalf("2-piece split at byte %d mismatch:\ngot:  %q\nwant: %q", i, dst.String(), want)
		}
	}

	// 2. Stream in fixed chunk sizes of 1, 2, 3, 4, 5, 7 bytes
	for _, step := range []int{1, 2, 3, 4, 5, 7} {
		var dst bytes.Buffer
		sw := colors.NewSanitizingWriter(&dst)
		for i := 0; i < len(raw); i += step {
			end := i + step
			if end > len(raw) {
				end = len(raw)
			}
			if _, err := sw.Write(raw[i:end]); err != nil {
				t.Fatalf("step %d write error: %v", step, err)
			}
		}
		if err := sw.Flush(); err != nil {
			t.Fatalf("step %d flush error: %v", step, err)
		}
		if dst.String() != want {
			t.Fatalf("chunk step %d mismatch:\ngot:  %q\nwant: %q", step, dst.String(), want)
		}
	}
}

type failingWriter struct {
	limit   int
	written int
	err     error
	closed  bool
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.written+len(p) <= f.limit {
		f.written += len(p)
		return len(p), nil
	}
	allowed := f.limit - f.written
	if allowed < 0 {
		allowed = 0
	}
	f.written += allowed
	return allowed, f.err
}

func (f *failingWriter) Close() error {
	f.closed = true
	return nil
}

func TestWritersShortWriteErrorPropagationAndConcurrency(t *testing.T) {
	p := colors.DefaultProfile()
	style := colors.NewStyle().Foreground(colors.Green).Bold()

	// 1. Short write without error returns io.ErrShortWrite and never closes destination.
	shortDst := &failingWriter{limit: 3, err: nil}
	w := colors.NewWriter(shortDst, p, style)
	if _, err := w.Write([]byte("hello")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("expected io.ErrShortWrite, got %v", err)
	}
	if shortDst.closed {
		t.Fatalf("Writer must never close caller-owned resource")
	}

	// 2. Explicit underlying write error is propagated unchanged.
	diskFull := errors.New("enospc: disk full")
	errDst := &failingWriter{limit: 2, err: diskFull}
	wErr := colors.NewWriter(errDst, p, style)
	if _, err := wErr.Println(style, "hello"); !errors.Is(err, diskFull) {
		t.Fatalf("expected underlying error %v, got %v", diskFull, err)
	}

	// 3. Concurrent SyncWriter test (verified under -race).
	var buf bytes.Buffer
	sw := colors.NewSyncWriter(&buf, p, colors.NewStyle())
	const workers = 16
	const iters = 25
	var wg sync.WaitGroup
	wg.Add(workers)
	for g := 0; g < workers; g++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				_, _ = sw.Printf(style, "worker=%d iter=%d\n", id, i)
			}
		}(g)
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != workers*iters {
		t.Fatalf("expected %d complete lines from SyncWriter, got %d", workers*iters, len(lines))
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, "\x1b[1;32mworker=") || !strings.HasSuffix(line, "\x1b[0m") {
			t.Fatalf("line %d corrupted or interleaved: %q", i, line)
		}
	}
}

func TestSemanticThemesAndDisplayWidth(t *testing.T) {
	// 1. Status badges preserve non-color labels when color is disabled.
	plainRenderer := colors.NewRenderer(colors.PlainProfile())
	if got := plainRenderer.SuccessLine("migrated 4 tables"); got != "[OK] migrated 4 tables" {
		t.Fatalf("expected '[OK] migrated 4 tables' in plain mode, got %q", got)
	}
	if got := plainRenderer.WarningLine("cache miss"); got != "[WARN] cache miss" {
		t.Fatalf("expected '[WARN] cache miss' in plain mode, got %q", got)
	}
	if got := plainRenderer.ErrorLine("connection refused"); got != "[ERR] connection refused" {
		t.Fatalf("expected '[ERR] connection refused' in plain mode, got %q", got)
	}

	// 2. DisplayWidth across ASCII, combining marks, CJK wide runes, Emoji ZWJ, and SGR sequences.
	styledCJK := colors.NewStyle().Foreground(colors.Cyan).Bold().Render("日本語")
	if w := colors.DisplayWidth(styledCJK); w != 6 {
		t.Fatalf("expected DisplayWidth(日本語)=6, got %d", w)
	}
	combining := "e\u0301cole" // 'é' as 'e' + U+0301 combining acute accent = 5 columns
	if w := colors.DisplayWidth(combining); w != 5 {
		t.Fatalf("expected DisplayWidth(e\\u0301cole)=5, got %d", w)
	}
	zwjEmoji := "👨‍👩‍👧‍👦" // family ZWJ sequence = 1 grapheme cluster of width 2
	if w := colors.DisplayWidth(zwjEmoji); w != 2 {
		t.Fatalf("expected DisplayWidth(family ZWJ emoji)=2, got %d", w)
	}
	skinTone := "👍🏽" // thumbs up + medium skin tone = width 2
	if w := colors.DisplayWidth(skinTone); w != 2 {
		t.Fatalf("expected DisplayWidth(👍🏽)=2, got %d", w)
	}

	// 3. Truncate never splits UTF-8, combining marks, or escape sequences, and appends \x1b[0m.
	truncCJK := colors.Truncate(styledCJK, 5, "…")
	if !utf8.ValidString(truncCJK) {
		t.Fatalf("Truncate produced invalid UTF-8: %q", truncCJK)
	}
	if colors.DisplayWidth(truncCJK) > 5 {
		t.Fatalf("Truncate exceeded maxWidth 5: width=%d (%q)", colors.DisplayWidth(truncCJK), truncCJK)
	}
	if !strings.HasSuffix(truncCJK, "\x1b[0m") {
		t.Fatalf("Truncate on styled string must close SGR with \\x1b[0m: got %q", truncCJK)
	}
	if colors.StripSGR(truncCJK) != "日本…" {
		t.Fatalf("expected truncated plain text '日本…', got %q", colors.StripSGR(truncCJK))
	}

	// 4. PadRight and PadLeft use visible DisplayWidth.
	padded := colors.PadRight(styledCJK, 10)
	if colors.DisplayWidth(padded) != 10 {
		t.Fatalf("expected PadRight DisplayWidth 10, got %d", colors.DisplayWidth(padded))
	}
	paddedLeft := colors.PadLeft(styledCJK, 10)
	if colors.DisplayWidth(paddedLeft) != 10 {
		t.Fatalf("expected PadLeft DisplayWidth 10, got %d", colors.DisplayWidth(paddedLeft))
	}
}
