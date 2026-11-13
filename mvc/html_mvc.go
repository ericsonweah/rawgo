package mvc

import (
	"context"
	"html/template"
	"net/http"

	rawhtml "github.com/ericsonweah/rawgo/primitives/html"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func registerHTMLTemplateFuncs(funcs template.FuncMap) {
	for k, v := range rawhtml.TemplateFuncs() {
		funcs[k] = v
	}
}

func (a *App) configureHTMLIntegration() {
	// Register reusable MVC business/rendering operations usable from HTTP, CLI, and background jobs
	a.RegisterOperation("html.sanitize_fragment", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		raw, _ := input["html"].(string)
		clean, err := rawhtml.SanitizeFragment(raw)
		if err != nil {
			return nil, err
		}
		return string(clean), nil
	})

	a.RegisterOperation("html.render_alert", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		kind, _ := input["kind"].(string)
		title, _ := input["title"].(string)
		message, _ := input["message"].(string)
		banner := rawhtml.AlertBanner(kind, title, message)
		return rawhtml.RenderString(ctx, banner)
	})
}

// RenderHTML renders a rawgo-html Node or Component to w using pre-commit buffered rendering
// (WriteHTTP) and records MVC observability counters.
func (a *App) RenderHTML(w http.ResponseWriter, r *http.Request, status int, item rawhtml.Item, opts ...rawhtml.RenderOptions) error {
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	err := rawhtml.WriteHTTP(ctx, w, status, item, opts...)
	if a.Metrics != nil {
		a.Metrics.Counter("rawgo_html_renders_total").Inc()
		if err != nil {
			a.Metrics.Counter("rawgo_html_render_errors_total").Inc()
		}
	}
	return err
}

// CSRFHiddenInput returns a `<input type="hidden" name="_csrf" value="...">` node populated
// with the request's active BREACH-masked CSRF token from security.MaskedCSRFTokenFromContext.
func (a *App) CSRFHiddenInput(r *http.Request) rawhtml.Node {
	if r == nil {
		return rawhtml.CSRFInput("")
	}
	return rawhtml.CSRFInput(security.MaskedCSRFTokenFromContext(r.Context()))
}
