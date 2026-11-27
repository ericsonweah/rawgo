package colors_test

import (
	"bytes"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/colors"
)

func ExampleStyle_nestedComposition() {
	// PlainProfile is used here so runnable Output comments are deterministic
	// without raw ESC bytes, while we also inspect the exact SGR sequence below.
	trueColor := colors.DefaultProfile()

	outer := colors.NewStyle().Foreground(colors.Red).Bold()
	inner := colors.NewStyle().Foreground(colors.Cyan).Dim().Underline()

	sgr := outer.SprintWith(trueColor, "deploy: ", inner.Span("production"), " ready")
	fmt.Printf("plain=%q has_restore=%v\n",
		colors.StripSGR(sgr),
		sgr == "\x1b[1;31mdeploy: \x1b[2;4;36mproduction\x1b[22;24;1;31m ready\x1b[0m",
	)
	// Output:
	// plain="deploy: production ready" has_restore=true
}

func ExampleResolveProfile_precedenceAndDestinations() {
	// Separate stdout (piped to JSON consumer) and stderr (attached to 256-color terminal)
	stdoutProf := colors.ResolveProfile(colors.ProfileConfig{
		Policy: colors.PolicyAuto,
		Writer: &bytes.Buffer{},
		Env:    colors.MapEnv(map[string]string{"TERM": "xterm-256color"}),
	})
	stderrProf := colors.ResolveProfile(colors.ProfileConfig{
		Policy: colors.PolicyAuto,
		Capability: &colors.Capability{
			IsTerminal:         true,
			Depth:              colors.DepthANSI256,
			SupportsAttributes: true,
		},
		Env: colors.MapEnv(map[string]string{"TERM": "xterm-256color"}),
	})

	fmt.Printf("stdout_color=%v stderr_depth=%s\n", stdoutProf.ColorEnabled(), stderrProf.ColorDepth())
	// Output:
	// stdout_color=false stderr_depth=ansi256
}

func ExampleSanitize() {
	untrusted := "report\x1b[2J\x1b]0;pwned\x07\r_2026.csv"
	clean := colors.Sanitize(untrusted)
	fmt.Println(clean)
	// Output:
	// report_2026.csv
}
