package mvc

import (
	"context"
	"html/template"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func registerHighlightTemplateFuncs(funcs template.FuncMap, appRef **App) {
	funcs["highlightBlock"] = func(code, lang string, lineNums ...bool) (template.HTML, error) {
		withLines := true
		if len(lineNums) > 0 {
			withLines = lineNums[0]
		}
		opts := highlight.Options{
			Language:        lang,
			WithLineNumbers: withLines,
			ShowCopyButton:  true,
		}
		if appRef != nil && *appRef != nil {
			return (*appRef).HighlightCode(context.Background(), code, opts)
		}
		return highlight.Highlight(context.Background(), code, opts)
	}

	funcs["highlightInline"] = func(code, lang string) (template.HTML, error) {
		if appRef != nil && *appRef != nil && (*appRef).Highlighter != nil {
			return (*appRef).Highlighter.HighlightInline(context.Background(), code, lang)
		}
		return highlight.HighlightInline(context.Background(), code, lang)
	}

	funcs["highlightFile"] = func(code, filename string, highlightLines ...string) (template.HTML, error) {
		spec := ""
		if len(highlightLines) > 0 {
			spec = highlightLines[0]
		}
		opts := highlight.Options{
			Filename:           filename,
			WithLineNumbers:    true,
			HighlightLinesSpec: spec,
			ShowCopyButton:     true,
		}
		if appRef != nil && *appRef != nil {
			return (*appRef).HighlightCode(context.Background(), code, opts)
		}
		return highlight.Highlight(context.Background(), code, opts)
	}
}

func (a *App) configureHighlightIntegration() {
	h := highlight.NewHighlighter(nil)
	if a.HighlightOptions != nil && a.HighlightOptions.Limits != (highlight.Limits{}) {
		h = h.WithLimits(a.HighlightOptions.Limits)
	}
	a.Highlighter = h

	if a.Assets != nil {
		_ = a.Assets.Register("highlight.css", "text/css; charset=utf-8", []byte(highlight.BuiltinCSS()))
		_ = a.Assets.Register("highlight.js", "application/javascript; charset=utf-8", []byte(highlight.BuiltinJS()))
	}
	if a.Router != nil {
		a.Router.Mount("/_highlight/highlight.css", highlight.CSSHandler())
		a.Router.Mount("/_highlight/highlight.js", highlight.JSHandler())
	}

	a.RegisterOperation("highlight.code", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		src, _ := input["source"].(string)
		lang, _ := input["language"].(string)
		filename, _ := input["filename"].(string)
		title, _ := input["title"].(string)
		linesSpec, _ := input["highlight_lines"].(string)
		withLineNums, ok := input["with_line_numbers"].(bool)
		if !ok {
			withLineNums = true
		}
		showCopy, _ := input["show_copy_button"].(bool)
		out, err := app.HighlightCode(ctx, src, highlight.Options{
			Language:           lang,
			Filename:           filename,
			Title:              title,
			WithLineNumbers:    withLineNums,
			HighlightLinesSpec: linesSpec,
			ShowCopyButton:     showCopy,
		})
		if err != nil {
			return nil, err
		}
		return string(out), nil
	})

	a.RegisterOperation("highlight.tokenize", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		src, _ := input["source"].(string)
		lang, _ := input["language"].(string)
		filename, _ := input["filename"].(string)
		allowDetect, _ := input["allow_content_detection"].(bool)
		return app.TokenizeCode(ctx, src, highlight.Options{
			Language:              lang,
			Filename:              filename,
			AllowContentDetection: allowDetect,
		})
	})

	a.RegisterOperation("highlight.languages", func(_ context.Context, app *App, _ map[string]any) (any, error) {
		return app.Highlighter.Registry().Languages(), nil
	})
}

// HighlightCode renders source into a trusted html/template.HTML block using app.Highlighter
// and records MVC observability counters.
func (a *App) HighlightCode(ctx context.Context, source string, opts highlight.Options) (template.HTML, error) {
	if a.Highlighter == nil {
		a.Highlighter = highlight.NewHighlighter(nil)
	}
	out, err := a.Highlighter.Highlight(ctx, source, opts)
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_highlight_renders_total").Inc()
		if err != nil {
			a.Metrics.Counter("rawgo_highlight_errors_total").Inc()
		}
	}
	return out, err
}

// TokenizeCode tokenizes source using app.Highlighter and records MVC observability counters.
func (a *App) TokenizeCode(ctx context.Context, source string, opts highlight.Options) (*highlight.TokenizeResult, error) {
	if a.Highlighter == nil {
		a.Highlighter = highlight.NewHighlighter(nil)
	}
	res, err := a.Highlighter.Tokenize(ctx, source, opts)
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_highlight_tokenizations_total").Inc()
		if err != nil {
			a.Metrics.Counter("rawgo_highlight_errors_total").Inc()
		}
	}
	return res, err
}
