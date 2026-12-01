package mvc

import (
	"context"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/css"
)

var (
	cachedDefaultCSSBundle    = sync.OnceValue(css.DefaultBundle)
	cachedScopedStylesheetCSS = sync.OnceValue(css.ScopedStylesheetBytes)
	cachedDefaultCSSHandler   = sync.OnceValues(func() (*css.Handler, error) {
		return css.NewHandler(css.HandlerOptions{
			Prefix: "/assets/css",
			Bundle: cachedDefaultCSSBundle(),
		})
	})
)

func (app *App) configureCSSIntegration(opts *css.BundleOptions) error {
	var bundle *css.Bundle
	var handler *css.Handler
	var err error
	if opts != nil {
		bundle, err = css.BuildBundle(*opts)
		if err != nil {
			return err
		}
		handler, err = css.NewHandler(css.HandlerOptions{
			Prefix: "/assets/css",
			Bundle: bundle,
		})
	} else {
		bundle = cachedDefaultCSSBundle()
		handler, err = cachedDefaultCSSHandler()
	}
	if err != nil {
		return err
	}

	app.CSSBundle = bundle
	app.CSSHandler = handler
	if opts != nil {
		reg := css.NewThemeRegistry(opts.Profile)
		_ = reg.SetAppOverrides(css.ThemeCustomizations{
			SharedTokens:  opts.Theme.SharedTokens,
			LightTokens:   opts.Theme.LightTokens,
			DarkTokens:    opts.Theme.DarkTokens,
			AdditionalCSS: opts.AppendCustomCSS,
		})
		app.ThemeRegistry = reg
	} else {
		app.ThemeRegistry = css.NewThemeRegistry(css.ProfileFull)
	}

	if app.Assets != nil {
		// Register canonical rawgo-css bundles directly into the MVC AssetManager
		// so {{asset "rawgo.css"}} and {{asset "rawgo-scoped.css"}} serve the exact
		// standalone github.com/ericsonweah/rawgo/primitives/css stylesheets.
		app.Assets.Register("rawgo.css", "text/css; charset=utf-8", bundle.Bytes)
		app.Assets.Register("rawgo-scoped.css", "text/css; charset=utf-8", cachedScopedStylesheetCSS())
	}

	app.registerCSSOperations()
	return nil
}

func (app *App) registerCSSOperations() {
	app.RegisterOperation("css.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		targetCSS := css.Stylesheet()
		if a.CSSBundle != nil && a.CSSBundle.CSS != "" {
			targetCSS = a.CSSBundle.CSS
		}
		stats, err := css.Analyze(targetCSS)
		if err != nil {
			return nil, err
		}
		contrast, err := css.VerifyDefaultTokenContrast()
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"version":  css.Version,
			"stats":    stats,
			"contrast": contrast,
		}, nil
	})

	app.RegisterOperation("css.theme", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		selector, _ := input["selector"].(string)
		lightTokens := toStringMap(input["light_tokens"])
		darkTokens := toStringMap(input["dark_tokens"])
		sharedTokens := toStringMap(input["shared_tokens"])

		themeCSS, err := css.BuildThemeCSS(css.ThemeConfig{
			Selector:     selector,
			SharedTokens: sharedTokens,
			LightTokens:  lightTokens,
			DarkTokens:   darkTokens,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"css": themeCSS,
		}, nil
	})

	app.RegisterOperation("css.bundle", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		profileStr, _ := input["profile"].(string)
		minify, _ := input["minify"].(bool)
		customCSS, _ := input["custom_css"].(string)

		b, err := css.BuildBundle(css.BundleOptions{
			Profile:         css.Profile(strings.TrimSpace(profileStr)),
			AppendCustomCSS: customCSS,
			Minify:          minify,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"profile":           string(b.Profile),
			"etag":              b.ETag,
			"fingerprint":       b.FingerprintFilename,
			"uncompressed_size": b.UncompressedSize,
			"minified_size":     b.MinifiedSize,
			"gzip_size":         b.GzipSize,
			"css":               b.CSS,
		}, nil
	})
}

func toStringMap(v any) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		return m
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
		return out
	default:
		return nil
	}
}
