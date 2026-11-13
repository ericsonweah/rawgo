package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/css"
)

func TestMVCCSSIntegrationAndOperations(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "CSSMVCTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
		CSSOptions: &css.BundleOptions{
			Profile: css.ProfileFull,
			Theme: &css.ThemeConfig{
				Selector: "[data-brand=\"mvc\"]",
				LightTokens: map[string]string{
					"--raw-primary": "#0369a1",
				},
				DarkTokens: map[string]string{
					"--raw-primary": "#38bdf8",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}

	if app.CSSBundle == nil || app.CSSHandler == nil {
		t.Fatal("expected app.CSSBundle and app.CSSHandler to be initialized")
	}

	// 1. Verify {{asset "rawgo.css"}} served by MVC router matches app.CSSBundle.CSS
	cssPath := app.Assets.Path("rawgo.css")
	req := httptest.NewRequest(http.MethodGet, cssPath, nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", cssPath, rec.Code)
	}
	if rec.Body.String() != app.CSSBundle.CSS {
		t.Fatal("MVC asset rawgo.css does not match app.CSSBundle.CSS")
	}
	if !strings.Contains(rec.Body.String(), `[data-brand="mvc"]`) {
		t.Fatal("expected MVC brand theme override in served rawgo.css")
	}

	// 2. Verify reusable "css.stats", "css.theme", and "css.bundle" operations
	ctx := context.Background()
	statsOut, err := app.ExecuteOperation(ctx, "css.stats", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(css.stats) failed: %v", err)
	}
	statsMap, ok := statsOut.(map[string]any)
	if !ok || statsMap["version"] != css.Version {
		t.Fatalf("unexpected css.stats output: %#v", statsOut)
	}

	themeOut, err := app.ExecuteOperation(ctx, "css.theme", map[string]any{
		"selector": ":root",
		"light_tokens": map[string]string{
			"--raw-primary": "#1d4ed8",
		},
		"dark_tokens": map[string]string{
			"--raw-primary": "#60a5fa",
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(css.theme) failed: %v", err)
	}
	themeMap := themeOut.(map[string]any)
	if !strings.Contains(themeMap["css"].(string), "light-dark(var(--raw-primary-light), var(--raw-primary-dark))") {
		t.Fatalf("unexpected css.theme output: %v", themeMap["css"])
	}

	// 3. Verify CSS injection rejection in "css.theme" operation
	_, err = app.ExecuteOperation(ctx, "css.theme", map[string]any{
		"selector": ":root",
		"light_tokens": map[string]string{
			"--raw-primary": "#fff; background: url(evil)",
		},
	})
	if !errors.Is(err, css.ErrUnsafeTokenValue) {
		t.Fatalf("expected ErrUnsafeTokenValue on CSS injection attempt, got %v", err)
	}
}
