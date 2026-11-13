package mvc

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/i18n"
)

type i18nLocaleCtxKey struct{}

// LocaleFromContext returns the negotiated BCP 47 locale from a request context, or fallback if unset.
func LocaleFromContext(ctx context.Context, fallback string) string {
	if ctx != nil {
		if loc, ok := ctx.Value(i18nLocaleCtxKey{}).(string); ok && loc != "" {
			return loc
		}
	}
	return fallback
}

func registerI18nTemplateFuncs(funcs template.FuncMap, appRef **App) {
	funcs["t"] = func(locale, key string, args ...any) string {
		if appRef == nil || *appRef == nil || (*appRef).I18n == nil {
			return key
		}
		argMap := make(map[string]any)
		for i := 0; i+1 < len(args); i += 2 {
			if k, ok := args[i].(string); ok {
				argMap[k] = args[i+1]
			}
		}
		msg, err := (*appRef).I18n.Format(locale, key, argMap)
		if err != nil {
			return key
		}
		return msg
	}
	funcs["localeDir"] = func(locale string) string {
		tag, err := i18n.ParseTag(locale)
		if err != nil {
			return string(i18n.DirectionLTR)
		}
		return string(tag.Direction())
	}
	funcs["formatCurrency"] = func(locale string, amount float64, code string) string {
		return i18n.FormatCurrency(locale, amount, code)
	}
	funcs["i18nBundleScript"] = func(locale string) template.HTML {
		if appRef == nil || *appRef == nil || (*appRef).I18n == nil {
			return ""
		}
		rawJSON, err := (*appRef).I18n.MarshalBrowserBundleJSON(locale)
		if err != nil {
			return ""
		}
		safe := strings.ReplaceAll(string(rawJSON), "<", `\u003c`)
		return template.HTML(`<script id="rawgo-i18n-bundle" type="application/json">` + safe + `</script>`)
	}
}

func (app *App) configureI18nIntegration(defaultLocale string) error {
	if strings.TrimSpace(defaultLocale) == "" {
		defaultLocale = app.Config.String("APP_LOCALE", "en-US")
	}
	cat := i18n.NewCatalog(defaultLocale)
	app.I18n = cat

	app.RegisterOperation("i18n.translate", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		locale, _ := input["locale"].(string)
		if locale == "" {
			locale = a.I18n.DefaultLocale()
		}
		key, _ := input["key"].(string)
		var args map[string]any
		if m, ok := input["args"].(map[string]any); ok {
			args = m
		}
		escapeHTML, _ := input["escape_html"].(bool)
		var rendered string
		var err error
		if escapeHTML {
			rendered, err = a.I18n.FormatHTML(locale, key, args)
		} else {
			rendered, err = a.I18n.Format(locale, key, args)
		}
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_i18n_translations_total").Inc()
		}
		if err != nil {
			return nil, err
		}
		tag, _ := i18n.ParseTag(locale)
		return map[string]any{
			"locale":    tag.Canonical,
			"direction": tag.Direction(),
			"key":       key,
			"text":      rendered,
		}, nil
	})

	app.RegisterOperation("i18n.negotiate", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		header, _ := input["accept_language"].(string)
		chosen := a.I18n.Negotiate(header)
		tag, _ := i18n.ParseTag(chosen)
		return map[string]any{
			"locale":    chosen,
			"direction": tag.Direction(),
		}, nil
	})

	return nil
}

// LocaleMiddleware negotiates the active request locale from `?lang=`, cookie `rawgo_locale`,
// or the HTTP `Accept-Language` header, stores it in the request context, and sets `Content-Language`.
func (app *App) LocaleMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app.I18n == nil {
			next.ServeHTTP(w, r)
			return
		}
		candidate := strings.TrimSpace(r.URL.Query().Get("lang"))
		if candidate == "" {
			if c, err := r.Cookie("rawgo_locale"); err == nil {
				candidate = strings.TrimSpace(c.Value)
			}
		}
		var resolved string
		if candidate != "" {
			resolved = app.I18n.Negotiate(candidate)
		} else {
			resolved = app.I18n.Negotiate(r.Header.Get("Accept-Language"))
		}
		w.Header().Set("Content-Language", resolved)
		w.Header().Add("Vary", "Accept-Language")
		ctx := context.WithValue(r.Context(), i18nLocaleCtxKey{}, resolved)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// MountI18nRoutes mounts `/api/i18n/catalog` onto app.Router.
func (app *App) MountI18nRoutes(prefix string) {
	if app.Router == nil || app.I18n == nil {
		return
	}
	clean := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if clean == "" {
		clean = "/api/i18n"
	}

	app.Router.Get(clean+"/catalog", func(w http.ResponseWriter, r *http.Request) {
		loc := strings.TrimSpace(r.URL.Query().Get("locale"))
		if loc == "" {
			loc = app.I18n.Negotiate(r.Header.Get("Accept-Language"))
		}
		bundle := app.I18n.ExportBrowserBundle(loc)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(bundle)
	})
}
