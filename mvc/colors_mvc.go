package mvc

import (
	"context"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/colors"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/highlight"
	rawlogger "github.com/ericsonweah/rawgo/primitives/logger"
)

// configureColorsIntegration initializes app.Colors using github.com/ericsonweah/rawgo/primitives/colors
// and registers MVC operations that compose rawgo-colors with rawgo-console,
// rawgo-logger, and rawgo-code-highlighter without introducing sibling imports
// inside any primitive.
func (app *App) configureColorsIntegration() {
	envLookup := func(key string) (string, bool) {
		if app.DotEnv != nil {
			if v, ok := app.DotEnv.Get(key); ok {
				return v, true
			}
		}
		return "", false
	}
	prof := colors.ResolveProfile(colors.ProfileConfig{
		Policy: colors.PolicyAuto,
		Env:    envLookup,
	})
	app.Colors = colors.NewRenderer(prof)

	app.RegisterOperation("colors.status", func(_ context.Context, a *App, input map[string]any) (any, error) {
		levelStr, _ := input["level"].(string)
		label, _ := input["label"].(string)
		msg, _ := input["message"].(string)
		plain, _ := input["plain"].(bool)

		r := a.Colors
		if plain || r == nil {
			r = colors.NewRenderer(colors.PlainProfile())
		} else if forceColor, _ := input["force_color"].(bool); forceColor {
			r = colors.NewRenderer(colors.DefaultProfile())
		}

		lvl := colors.StatusInfo
		switch strings.ToLower(strings.TrimSpace(levelStr)) {
		case "ok", "success":
			lvl = colors.StatusSuccess
		case "warn", "warning":
			lvl = colors.StatusWarning
		case "err", "error":
			lvl = colors.StatusError
		case "dbg", "debug":
			lvl = colors.StatusDebug
		}
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_colors_renders_total").Inc()
		}
		return r.Status(lvl, label, msg), nil
	})

	app.RegisterOperation("colors.highlight_terminal", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		src, _ := input["source"].(string)
		lang, _ := input["language"].(string)
		plain, _ := input["plain"].(bool)

		var r *colors.Renderer
		if plain {
			r = colors.NewRenderer(colors.PlainProfile())
		} else {
			r = colors.NewRenderer(colors.DefaultProfile())
		}
		return a.HighlightCodeTerminal(ctx, src, highlight.Options{Language: lang}, r)
	})
}

// ConsoleColorRenderer bridges a console.CommandContext to a colors.Renderer
// using both primitives' public APIs:
//   - If c.Format() != console.FormatText (i.e. FormatJSON or FormatNDJSON), it
//     returns a strict PlainProfile renderer so machine-readable CLI output never
//     contains terminal escape codes.
//   - Otherwise it honors c.ColorEnabled() to return a TrueColor or plain renderer.
func (app *App) ConsoleColorRenderer(c *console.CommandContext) *colors.Renderer {
	if c == nil || c.Format() != console.FormatText {
		return colors.NewRenderer(colors.PlainProfile())
	}
	if c.ColorEnabled() {
		return colors.NewRenderer(colors.DefaultProfile())
	}
	return colors.NewRenderer(colors.PlainProfile())
}

// FormatLogEntryTerminal composes rawgo-logger (CapturedEntry) with rawgo-colors
// to produce a human-readable, terminal-safe operator log line without coupling
// the two primitives.
func (app *App) FormatLogEntryTerminal(entry rawlogger.CapturedEntry, r *colors.Renderer) string {
	if r == nil {
		r = app.Colors
		if r == nil {
			r = colors.NewRenderer(colors.PlainProfile())
		}
	}
	t := r.Theme()
	lvl := colors.StatusInfo
	switch strings.ToUpper(strings.TrimSpace(entry.Level)) {
	case "WARN", "WARNING":
		lvl = colors.StatusWarning
	case "ERROR", "ERR":
		lvl = colors.StatusError
	case "DEBUG", "TRACE":
		lvl = colors.StatusDebug
	}
	spans := []colors.Span{
		t.Muted.Span(entry.Time.UTC().Format("15:04:05.000")),
		colors.Text(" "),
		colors.Text(r.Status(lvl, "["+strings.ToUpper(strings.TrimSpace(entry.Level))+"]", "")),
	}
	// Note: r.Status already styles the badge; build spans directly so nested composition is clean:
	var badgeStyle colors.Style
	switch lvl {
	case colors.StatusWarning:
		badgeStyle = t.WarningBadge
	case colors.StatusError:
		badgeStyle = t.ErrorBadge
	case colors.StatusDebug:
		badgeStyle = t.Debug
	default:
		badgeStyle = t.InfoBadge
	}
	spans = []colors.Span{
		t.Muted.Span(entry.Time.UTC().Format("15:04:05.000")),
		colors.Text(" "),
		badgeStyle.Span("[" + strings.ToUpper(strings.TrimSpace(entry.Level)) + "]"),
		colors.Text(" "),
		t.Value.Span(entry.Message),
	}
	for k, v := range entry.Attrs {
		spans = append(spans,
			colors.Text(" "),
			t.Key.Span(k),
			t.Muted.Span("="),
			t.Value.Span(v),
		)
	}
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_colors_renders_total").Inc()
	}
	return r.RenderSpans(spans...)
}

// HighlightCodeTerminal composes rawgo-code-highlighter's lexical tokenizer
// (app.TokenizeCode) with rawgo-colors' terminal styling to render syntax-colored
// source code for CLI and terminal diagnostics while keeping syntax tokenization
// strictly inside rawgo-code-highlighter.
func (app *App) HighlightCodeTerminal(ctx context.Context, source string, opts highlight.Options, r *colors.Renderer) (string, error) {
	if r == nil {
		r = app.Colors
		if r == nil {
			r = colors.NewRenderer(colors.DefaultProfile())
		}
	}
	tokRes, err := app.TokenizeCode(ctx, source, opts)
	if err != nil {
		return "", err
	}
	spans := make([]colors.Span, 0, len(tokRes.Tokens))
	for _, tok := range tokRes.Tokens {
		st := terminalStyleForTokenKind(tok.Kind)
		if st.IsZero() {
			spans = append(spans, colors.Text(tok.Value))
		} else {
			spans = append(spans, st.Span(tok.Value))
		}
	}
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_colors_renders_total").Inc()
	}
	return r.RenderSpans(spans...), nil
}

func terminalStyleForTokenKind(kind highlight.TokenKind) colors.Style {
	switch kind {
	case highlight.TokenKeyword, highlight.TokenKeywordDeclaration, highlight.TokenDirective:
		return colors.NewStyle().Foreground(colors.Magenta).Bold()
	case highlight.TokenKeywordType, highlight.TokenType:
		return colors.NewStyle().Foreground(colors.Cyan)
	case highlight.TokenKeywordConstant, highlight.TokenNumber:
		return colors.NewStyle().Foreground(colors.Yellow)
	case highlight.TokenFunction, highlight.TokenBuiltin:
		return colors.NewStyle().Foreground(colors.Blue).Bold()
	case highlight.TokenString, highlight.TokenStringEscape:
		return colors.NewStyle().Foreground(colors.Green)
	case highlight.TokenComment:
		return colors.NewStyle().Foreground(colors.BrightBlack).Italic()
	case highlight.TokenOperator, highlight.TokenTag:
		return colors.NewStyle().Foreground(colors.Red)
	case highlight.TokenAttribute, highlight.TokenProperty, highlight.TokenVariable:
		return colors.NewStyle().Foreground(colors.BrightCyan)
	case highlight.TokenError:
		return colors.NewStyle().Foreground(colors.BrightRed).Underline()
	default:
		return colors.NewStyle()
	}
}
