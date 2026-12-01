package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ericsonweah/rawgo/mvc"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/view"
)

type mvcStorefrontProps struct {
	Headline string
}

func TestFullStackMVCUnifiedDualPersonaTheming(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "FullStack Studio")
	cfg.Set("APP_SECRET", "fullstack-mvc-dual-persona-secret-2026")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	ctx := context.Background()
	defer func() { _ = app.Shutdown(ctx) }()

	themeFS := fstest.MapFS{
		"theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "aurora-mvc",
    "title": "Aurora MVC Theme",
    "version": "1.0.0",
    "tokens": {
      "light": {
        "--raw-bg": "#ffffff",
        "--raw-surface": "#f8fafc",
        "--raw-text": "#0f172a",
        "--raw-muted": "#475569",
        "--raw-primary": "#4338ca",
        "--raw-primary-hover": "#3730a3",
        "--raw-border": "#cbd5e1"
      }
    }
  }
}`)},
		"style.css":         &fstest.MapFile{Data: []byte("@layer components { .aurora-card { border: 1px solid var(--raw-border); } }\n")},
		"parts/header.html": &fstest.MapFile{Data: []byte(`<header class="wp-block-template-header" data-aurora="header"><a href="{{home_url}}">{{site_title}}</a><nav aria-label="Primary">{{nav_primary}}</nav></header>`)},
	}

	if _, err := app.MountAdminThemeFS("aurora-mvc", themeFS); err != nil {
		t.Fatalf("MountAdminThemeFS failed: %v", err)
	}
	sys := &rawadmin.Principal{ID: "sys", IsSuperAdmin: true}
	if _, err := app.AdminPanel.ActivateThemeForTenant(ctx, sys, "aurora-mvc"); err != nil {
		t.Fatalf("ActivateThemeForTenant failed: %v", err)
	}
	if err := app.SetAdminThemeOverrides(rawadmin.ThemeAppOverrides{
		AdditionalCSS: ".mvc-root-override { font-weight: 600; }",
	}); err != nil {
		t.Fatalf("SetAdminThemeOverrides failed: %v", err)
	}

	if err := app.Views.RegisterPage("storefront/index", `@extends('theme/layout')
@section('content')<section class="aurora-card"><h1>{{ $Data.Headline }}</h1></section>@endsection`); err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}
	storeView := view.Define[mvcStorefrontProps]("storefront/index")
	app.Router.Get("/storefront", func(w http.ResponseWriter, r *http.Request) {
		_ = mvc.RenderTypedThemeView(app, w, r, http.StatusOK, storeView, "Storefront", mvcStorefrontProps{
			Headline: "Unified Full-Stack MVC",
		})
	})
	app.MountPublicSite("/cms")

	// 1. Verify /assets/theme.css serves Aurora theme + MVC override
	cssRec := httptest.NewRecorder()
	app.Router.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/theme.css status=%d", cssRec.Code)
	}
	if !strings.Contains(cssRec.Body.String(), "#4338ca") || !strings.Contains(cssRec.Body.String(), ".mvc-root-override") {
		t.Fatalf("unexpected /assets/theme.css:\n%s", cssRec.Body.String())
	}

	// 2. Verify custom /storefront route and /cms/ share the exact Aurora header and theme stylesheet
	sfRec := httptest.NewRecorder()
	app.Router.ServeHTTP(sfRec, httptest.NewRequest(http.MethodGet, "/storefront", nil))
	if sfRec.Code != http.StatusOK || !strings.Contains(sfRec.Body.String(), `data-aurora="header"`) || !strings.Contains(sfRec.Body.String(), "Unified Full-Stack MVC") {
		t.Fatalf("GET /storefront unexpected (%d):\n%s", sfRec.Code, sfRec.Body.String())
	}

	cmsRec := httptest.NewRecorder()
	app.Router.ServeHTTP(cmsRec, httptest.NewRequest(http.MethodGet, "/cms/", nil))
	if cmsRec.Code != http.StatusOK || !strings.Contains(cmsRec.Body.String(), `data-aurora="header"`) {
		t.Fatalf("GET /cms/ unexpected (%d):\n%s", cmsRec.Code, cmsRec.Body.String())
	}

	// 3. Export deterministic .zip via app.ExportAdminThemeZip
	zipBytes, name, err := app.ExportAdminThemeZip("", "aurora-mvc")
	if err != nil || len(zipBytes) == 0 || !strings.HasSuffix(name, ".zip") {
		t.Fatalf("ExportAdminThemeZip failed: name=%q len=%d err=%v", name, len(zipBytes), err)
	}
}
