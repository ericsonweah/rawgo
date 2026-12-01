package mvc

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func (app *App) configureUnifiedThemeBridge(opts Options) {
	if app == nil || app.AdminPanel == nil {
		return
	}
	viewsDir := strings.TrimSpace(app.ViewsDir)
	if viewsDir == "" && app.Config != nil {
		viewsDir = strings.TrimSpace(app.Config.String("VIEWS_DIR", "resources/views"))
	}
	appName := "RawGo Application"
	isDev := true
	activeID := strings.TrimSpace(opts.ActiveThemeID)
	if app.Config != nil {
		appName = app.Config.String("APP_NAME", appName)
		isDev = !strings.EqualFold(app.Config.String("APP_ENV", ""), "production")
		if activeID == "" {
			activeID = strings.TrimSpace(app.Config.String("APP_THEME", ""))
		}
	}
	themeCoord, _ := core.NewThemeCoordinator(core.ThemeCoordinatorConfig{
		AppName:       appName,
		ViewsDir:      viewsDir,
		ViewsFS:       opts.ViewsFS,
		ThemesFS:      opts.ThemesFS,
		ActiveThemeID: activeID,
		DevReload:     isDev,
		Views:         app.Views,
		VirtualAssets: app.VirtualAssets,
		LegacyAssets:  app.Assets,
	})
	app.Themes = themeCoord

	bridge := adminpack.NewUnifiedThemeBridge(adminpack.UnifiedThemeBridge{
		Panel:               app.AdminPanel,
		Views:               app.Views,
		Coordinator:         themeCoord,
		VirtualAssets:       app.VirtualAssets,
		LegacyAssets:        app.Assets,
		AppViewsDir:         viewsDir,
		AppViewsFS:          opts.ViewsFS,
		DevReload:           isDev,
		StylesheetHref:      "/assets/theme.css",
		AdminStylesheetHref: "/assets/admin-theme.css",
		ResolvePrincipalFunc: func(r *http.Request) (*rawadmin.Principal, error) {
			return app.resolveMVCAdminPrincipal(r)
		},
		CSRFTokenFunc: func(r *http.Request) (string, string) {
			if r == nil {
				return "_csrf", ""
			}
			return "_csrf", security.MaskedCSRFTokenFromContext(r.Context())
		},
	})
	app.AdminThemeBridge = bridge
	if activeSlug := rawadmin.ThemeSlugify(activeID); activeSlug != "" {
		sys := &rawadmin.Principal{ID: "mvc-bootstrap", IsSuperAdmin: true}
		_, _ = app.AdminPanel.ActivateThemeForTenant(context.Background(), sys, activeSlug)
	}

	if app.Router != nil {
		if themeCoord != nil {
			app.Router.Use(themeCoord.Middleware)
		}
		app.Router.Handle(http.MethodGet, "/assets/theme.css", http.HandlerFunc(bridge.ServeStylesheetHTTP))
		app.Router.Handle(http.MethodHead, "/assets/theme.css", http.HandlerFunc(bridge.ServeStylesheetHTTP))
	}

	app.RegisterOperation("admin.theme.export_zip", func(_ context.Context, a *App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		outDir, _ := input["output_dir"].(string)
		mode, _ := input["mode"].(string)
		if strings.TrimSpace(outDir) != "" {
			if err := a.AdminPanel.ExportThemeToDirWithMode(tenantID, themeID, outDir, mode); err != nil {
				return nil, err
			}
			return map[string]any{"theme_id": themeID, "output_dir": outDir, "mode": mode, "exported": true}, nil
		}
		zipBytes, filename, err := a.ExportAdminThemeZip(tenantID, themeID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"filename": filename, "size_bytes": len(zipBytes), "zip_bytes": zipBytes}, nil
	})

	app.RegisterOperation("admin.theme.rollback", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		revisionID, _ := input["revision_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "mvc-theme-rollback", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.RollbackThemeRevision(ctx, sys, themeID, revisionID)
	})

	app.RegisterOperation("admin.theme.reset", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "mvc-theme-reset", TenantID: tenantID, IsSuperAdmin: true}
		if err := a.AdminPanel.ResetThemeCustomizations(ctx, sys, themeID); err != nil {
			return nil, err
		}
		return map[string]any{"theme_id": themeID, "reset": true}, nil
	})

	app.RegisterOperation("admin.theme.contrast", func(_ context.Context, a *App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		includeDraft, _ := input["include_draft"].(bool)
		checks, passes := a.AdminPanel.AuditTenantThemeContrast(tenantID, themeID, includeDraft)
		return map[string]any{"passes": passes, "checks": checks}, nil
	})

	app.RegisterOperation("admin.whitelabel.get", func(_ context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		return a.AdminPanel.GetWhiteLabelConfig(tenantID), nil
	})
}

// MountAdminThemeFS mounts a developer embed.FS or os.DirFS theme (parent or child) onto app.AdminPanel
// and synchronizes the unified MVC ViewEngine & VirtualAssets layers immediately.
func (app *App) MountAdminThemeFS(id string, fsys fs.FS) (rawadmin.ThemeSpec, error) {
	if app == nil || app.AdminPanel == nil {
		return rawadmin.ThemeSpec{}, errors.New("mvc: AdminPanel is not initialized")
	}
	spec, err := app.AdminPanel.MountThemeFS(id, fsys)
	if err != nil {
		return rawadmin.ThemeSpec{}, err
	}
	if app.AdminThemeBridge != nil {
		app.AdminThemeBridge.SyncTenant("")
	}
	return spec, nil
}

// SetAdminThemeOverrides updates Layer 4 Application/MVC programmatic theme overrides and refreshes compiled snapshots.
func (app *App) SetAdminThemeOverrides(ov rawadmin.ThemeAppOverrides) error {
	if app == nil || app.AdminPanel == nil {
		return errors.New("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.SetAppThemeOverrides(ov)
}

// SetAdminWhiteLabel updates Admin Back-Office white-labeling & accessibility configuration for a tenant.
func (app *App) SetAdminWhiteLabel(ctx context.Context, tenantID string, cfg rawadmin.AdminWhiteLabelConfig) (rawadmin.AdminWhiteLabelConfig, error) {
	if app == nil || app.AdminPanel == nil {
		return rawadmin.AdminWhiteLabelConfig{}, errors.New("mvc: AdminPanel is not initialized")
	}
	sys := &rawadmin.Principal{ID: "mvc-whitelabel", TenantID: tenantID, IsSuperAdmin: true}
	return app.AdminPanel.SaveWhiteLabelConfig(ctx, sys, cfg)
}

// PublicSiteHandler returns app.AdminPanel's public CMS handler pre-wired with unified /assets/theme.css and MVC CSRF tokens.
func (app *App) PublicSiteHandler(opts ...rawadmin.PublicSiteOptions) http.Handler {
	if app == nil || app.AdminPanel == nil {
		return http.NotFoundHandler()
	}
	var pubOpts rawadmin.PublicSiteOptions
	if len(opts) > 0 {
		pubOpts = opts[0]
	}
	if app.AdminThemeBridge != nil {
		return app.AdminThemeBridge.PublicSiteHandler(pubOpts)
	}
	return app.AdminPanel.PublicSiteHandler(pubOpts)
}

// MountPublicSite mounts the unified Block-Theme PublicSiteHandler onto app.Router under prefix (defaults to "/").
func (app *App) MountPublicSite(prefix string, opts ...rawadmin.PublicSiteOptions) {
	if app == nil || app.Router == nil {
		return
	}
	var pubOpts rawadmin.PublicSiteOptions
	if len(opts) > 0 {
		pubOpts = opts[0]
	}
	mountPrefix := strings.TrimSpace(prefix)
	if mountPrefix == "" {
		mountPrefix = "/"
	}
	if pubOpts.BasePath == "" && mountPrefix != "/" {
		pubOpts.BasePath = mountPrefix
	}
	app.Router.Mount(mountPrefix, app.PublicSiteHandler(pubOpts))
}

// ThemePageData builds request-aware adminpack.ThemePageData on *mvc.App for custom Go MVC routes.
func (app *App) ThemePageData(r *http.Request, title string, data any) adminpack.ThemePageData {
	if app != nil && app.AdminThemeBridge != nil {
		return app.AdminThemeBridge.BuildThemePageData(r, title, data)
	}
	var out adminpack.ThemePageData
	out.Title = title
	out.Data = data
	if r != nil {
		out.CSRFToken = security.MaskedCSRFTokenFromContext(r.Context())
		if r.URL != nil {
			out.CurrentPath = r.URL.Path
		}
		if pr, ok := security.PrincipalFromContext(r.Context()); ok && pr != nil {
			out.User = pr
		}
	}
	return out
}

// RenderThemeView renders a named template in app.Views using request-aware ThemePageData.
func (app *App) RenderThemeView(w http.ResponseWriter, r *http.Request, status int, page, title string, data any) error {
	if app == nil || app.Views == nil {
		return errors.New("mvc: Views engine is not initialized")
	}
	tpd := app.ThemePageData(r, title, data)
	if tpd.IsDraftPreview {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	return app.Views.Render(w, r, status, page, tpd)
}

// RenderTypedThemeView renders a compile-time generic view.TypedView[T] wrapped in request-aware ThemePageData on *mvc.App.
func RenderTypedThemeView[T any](app *App, w http.ResponseWriter, r *http.Request, status int, tv view.TypedView[T], title string, props T) error {
	if app == nil {
		return errors.New("mvc: nil App")
	}
	return app.RenderThemeView(w, r, status, tv.Name, title, props)
}

// ExportAdminThemeZip exports the active or specified theme (with persisted Global Styles, FSE templates/parts,
// and Customizer Additional CSS) as a deterministic .zip archive ready for Git or re-upload.
func (app *App) ExportAdminThemeZip(tenantID, themeID string) ([]byte, string, error) {
	if app == nil || app.AdminPanel == nil {
		return nil, "", errors.New("mvc: AdminPanel is not initialized")
	}
	raw, err := app.AdminPanel.ExportThemeBundleZip(tenantID, themeID)
	if err != nil {
		return nil, "", err
	}
	slug := rawadmin.Slugify(themeID)
	if slug == "" {
		slug = app.AdminPanel.ActiveThemeForTenant(tenantID).ID
	}
	if slug == "" {
		slug = "rawgo-theme"
	}
	return raw, slug + ".zip", nil
}
