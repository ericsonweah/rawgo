package mvc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/auth"
	rawimage "github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func (app *App) configureAdminPanelIntegration(secretBytes []byte) error {
	if app == nil || app.Router == nil {
		return nil
	}

	var adminDir string
	if strings.TrimSpace(app.DataDir) != "" {
		adminDir = filepath.Join(app.DataDir, "admin_panel")
	}

	csrfKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-admin-panel-csrf", 32)
	if err != nil {
		return err
	}

	var localAudit rawadmin.AuditSink
	if adminDir != "" {
		fa, fErr := rawadmin.NewFileAuditSink(filepath.Join(adminDir, "audit.ndjson"), 4096)
		if fErr != nil {
			return fErr
		}
		localAudit = fa
	} else {
		localAudit = rawadmin.NewMemoryAuditSink(2048)
	}

	brand := "RawGo Admin"
	if app.Config != nil {
		brand = app.Config.String("APP_NAME", "RawGo Admin")
	}

	var panel *rawadmin.Panel
	panel, err = rawadmin.New(rawadmin.Config{
		BrandTitle: brand,
		Prefix:     "/admin",
		LoginURL:   "/login",
		DataDir:    adminDir,
		Store:      &mvcStoreDataStore{app: app},
		Collab:     adminpack.NewCRDTCollabEngine("mvc-admin", 2*time.Minute),
		Audit:      &mvcPanelAuditSink{app: app, inner: localAudit},
		Assistant:  adminpack.NewAIVectorEditorialAssistant(app.AI),
		Locales:    adminpack.NormalizeLocaleSpecs(nil),
		CSRFSecret: csrfKey,
		Authenticator: rawadmin.AuthenticatorFunc(func(r *http.Request) (*rawadmin.Principal, error) {
			return app.resolveMVCAdminPrincipal(r)
		}),
		Authorizer: rawadmin.AuthorizerFunc(func(ctx context.Context, pr *rawadmin.Principal, action, resource string, rec rawadmin.Record) (bool, string) {
			if pr == nil {
				return false, "authentication required"
			}
			if pr.IsSuperAdmin {
				return true, ""
			}
			var ownerID string
			if rec != nil && rec["owner_id"] != nil {
				ownerID = fmt.Sprint(rec["owner_id"])
			}
			if app.Access != nil {
				dec := app.evaluateAccess(ctx,
					access.Subject{ID: pr.ID, TenantID: pr.TenantID, Roles: pr.Roles},
					action,
					access.Resource{Type: resource, OwnerID: ownerID, TenantID: pr.TenantID},
				)
				if dec.Allowed {
					return true, ""
				}
				if dec.Reason == access.ReasonDeniedByExplicitRule || dec.Reason == access.ReasonDeniedByPolicy {
					return false, string(dec.Reason)
				}
			}
			if len(pr.Permissions) > 0 || (panel != nil && panel.PrincipalHasCapability(pr, "read")) {
				return true, ""
			}
			return false, "insufficient permission"
		}),
		CSRFExemptFunc: func(r *http.Request, _ *rawadmin.Principal) bool {
			if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
				return false
			}
			if r.Context().Value(verifiedRequestTokenKey{}) == true {
				return true
			}
			if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil {
				if ap.Method == auth.MethodBearer || ap.Method == auth.MethodAPIKey || ap.Method == auth.MethodDPoP || ap.Method == auth.MethodMTLS {
					return true
				}
			}
			return false
		},
	})
	if err != nil {
		return err
	}

	// Hook responsive image thumbnail generation via app.ImageProcessor + app.Storage
	if app.ImageProcessor != nil && app.Storage != nil {
		panel.AddMediaUploadHook(func(ctx context.Context, item *rawadmin.MediaItem, raw []byte) error {
			if !strings.HasPrefix(item.MIMEType, "image/") || item.MIMEType == "image/webp" {
				return nil
			}
			srcImg, _, decErr := app.ImageProcessor.DecodeBytes(raw)
			if decErr != nil {
				return nil
			}
			fitted, fitErr := rawimage.Fit(srcImg, 320, 320, rawimage.FilterBilinear)
			if fitErr != nil {
				return nil
			}
			pngBytes, encErr := rawimage.EncodePNG(fitted)
			if encErr != nil {
				return nil
			}
			meta, putErr := app.Storage.Put(ctx, "admin", item.ID+"_thumb.png", bytes.NewReader(pngBytes), map[string]string{
				"source_media_id": item.ID,
			})
			if putErr == nil {
				item.ThumbURL = "/_rawgo/admin/thumbs/" + meta.ID
			}
			return nil
		})

		app.Router.Get("/_rawgo/admin/thumbs/:id", func(w http.ResponseWriter, r *http.Request) {
			rc, meta, oErr := app.Storage.OpenByID(r.Context(), router.Param(r, "id"))
			if oErr != nil {
				http.NotFound(w, r)
				return
			}
			defer rc.Close()
			w.Header().Set("Content-Type", meta.ContentType)
			w.Header().Set("Cache-Control", "public, max-age=3600")
			_, _ = io.Copy(w, rc)
		})
	}

	// Hook BM25F global search via app.Search
	if app.Search != nil {
		panel.AddSearchHook(func(ctx context.Context, pr *rawadmin.Principal, query string) ([]rawadmin.SearchHit, error) {
			if strings.TrimSpace(query) == "" {
				return nil, nil
			}
			sr, sErr := app.Search.Search(ctx, search.SearchRequest{Query: query, Limit: 6})
			if sErr != nil || sr == nil {
				return nil, nil
			}
			var hits []rawadmin.SearchHit
			for _, h := range sr.Hits {
				urlStr, _ := h.Document.Stored["url"].(string)
				if urlStr == "" {
					continue
				}
				hits = append(hits, rawadmin.SearchHit{
					Kind:     "search",
					ID:       h.ID,
					Title:    h.Document.Fields["title"],
					Subtitle: fmt.Sprintf("BM25 %.2f", h.Score),
					URL:      urlStr,
				})
			}
			return hits, nil
		})
	}

	// Register live MVC Telemetry & Queue widget on the Admin Dashboard
	panel.RegisterWidget(rawadmin.WidgetSpec{
		ID:    "mvc_integrated_primitives",
		Title: "Integrated Primitives",
		Order: 40,
		Resolve: func(_ context.Context, _ *rawadmin.Panel, _ *rawadmin.Principal) (rawadmin.WidgetData, error) {
			return rawadmin.WidgetData{
				ID:       "mvc_integrated_primitives",
				Title:    "Integrated Primitives",
				Kind:     "kpi",
				Value:    fmt.Sprintf("%d", len(IntegratedPrimitives())),
				Delta:    "Zero third-party dependencies",
				Tone:     "success",
				Subtitle: "Full-stack MVC composition",
			}, nil
		},
	})

	// Register default WASI-sandboxed custom block renderer ("wasi_metric_card")
	if wasiRenderer, wErr := adminpack.NewWASISandboxedBlockRenderer(
		adminpack.BuildVerifiedMetricCardWasmModule(),
		"compute_score",
		adminpack.WASICustomBlockQuotas{MaxFuel: 25_000, MaxVFSBytes: 2048, MaxOpenFDs: 8, MaxStdoutBytes: 1024},
		nil,
	); wErr == nil {
		_ = panel.RegisterCustomBlock(rawadmin.CustomBlockSpec{
			Type:        "wasi_metric_card",
			Label:       "WASI Sandboxed Metric Card",
			Description: "Validated Wasm 1.0 + WASI VFS/stdout quota-guarded custom block.",
			Render:      wasiRenderer,
		})
	}

	app.AdminPanel = panel

	// Mirror any already-registered AdminResourceSpecs (such as default "users") onto AdminPanel
	if app.AdminResources != nil {
		for _, sp := range app.AdminResources.List() {
			app.syncAdminResourceToPanel(sp)
		}
	}

	// Mount AdminPanel under /admin (explicit routes in auth_sanctum_oauth_admin_mvc.go take precedence cleanly)
	app.Router.Mount("/admin", panel)

	// Reusable domain operations for HTTP, CLI, and Queue workers
	app.RegisterOperation("admin.cms.publish_scheduled", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		sys := &rawadmin.Principal{ID: "mvc-scheduler", IsSuperAdmin: true}
		published, pubErr := a.AdminPanel.PublishDueScheduled(ctx, sys, time.Now().UTC())
		if pubErr != nil {
			return nil, pubErr
		}
		return map[string]any{"published_count": len(published)}, nil
	})

	app.RegisterOperation("admin.cms.export_static", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		outDir, _ := input["output_dir"].(string)
		siteURL, _ := input["site_url"].(string)
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "mvc-exporter", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.ExportStaticSite(ctx, sys, rawadmin.StaticExportOptions{
			SiteURL:   siteURL,
			TenantID:  tenantID,
			ThemeID:   themeID,
			OutputDir: outDir,
		})
	})

	return nil
}

func (app *App) syncAdminResourceToPanel(spec AdminResourceSpec) {
	if app == nil || app.AdminPanel == nil {
		return
	}
	roSet := make(map[string]bool, len(spec.ReadOnlyFields))
	for _, f := range spec.ReadOnlyFields {
		roSet[f] = true
	}
	searchSet := make(map[string]bool, len(spec.SearchableFields))
	for _, f := range spec.SearchableFields {
		searchSet[f] = true
	}
	sortSet := make(map[string]bool, len(spec.SortableFields))
	for _, f := range spec.SortableFields {
		sortSet[f] = true
	}

	var fields []rawadmin.FieldSpec
	for _, fname := range spec.AllowedFields {
		ft := rawadmin.FieldText
		if strings.Contains(fname, "email") {
			ft = rawadmin.FieldEmail
		} else if strings.HasPrefix(fname, "is_") || strings.HasPrefix(fname, "has_") {
			ft = rawadmin.FieldBoolean
		}
		fields = append(fields, rawadmin.FieldSpec{
			Name:       fname,
			Label:      fname,
			Type:       ft,
			ReadOnly:   roSet[fname],
			Searchable: searchSet[fname],
			Sortable:   sortSet[fname],
		})
	}

	actions := make(map[string]rawadmin.ActionSpec, len(spec.Actions))
	for k, act := range spec.Actions {
		actCopy := act
		actions[k] = rawadmin.ActionSpec{
			Name:               actCopy.Name,
			Label:              actCopy.Label,
			Scope:              rawadmin.ActionScopeBoth,
			ConfirmDestructive: actCopy.ConfirmDestructive,
			RequiredPermission: actCopy.RequiredPermission,
			Handler: func(ctx context.Context, _ *rawadmin.Panel, pr *rawadmin.Principal, ids []string, input map[string]any) (any, error) {
				var results []any
				qCtx := ctx
				if spec.TenantScoped && pr != nil && pr.TenantID != "" {
					qCtx = store.WithTenant(ctx, pr.TenantID)
				}
				for _, id := range ids {
					rec, err := app.storeFindByID(qCtx, spec.Collection, id)
					if err != nil || rec == nil {
						return nil, rawadmin.ErrNotFound
					}
					res, err := actCopy.Handler(qCtx, app, rec, input)
					if err != nil {
						return nil, err
					}
					results = append(results, res)
				}
				return results, nil
			},
		}
	}

	_ = app.AdminPanel.RegisterResource(rawadmin.ResourceSpec{
		Slug:               spec.Slug,
		Title:              spec.Title,
		Table:              spec.Collection,
		Fields:             fields,
		RequiredPermission: spec.RequiredPermission,
		TenantScoped:       spec.TenantScoped,
		ConfirmDelete:      spec.ConfirmDelete,
		Actions:            actions,
	})
}

func (app *App) resolveMVCAdminPrincipal(r *http.Request) (*rawadmin.Principal, error) {
	if pr, ok := rawadmin.PrincipalFromContext(r.Context()); ok {
		return pr, nil
	}
	uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(r.Context())
	if uid == "" {
		return nil, nil
	}
	var perms []string
	if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil {
		perms = append(perms, ap.Scopes...)
	}
	if app.Access != nil {
		if snap, _, err := app.Access.Store().Snapshot(r.Context(), tenantID); err == nil && snap != nil {
			for _, ra := range snap.Assignments[uid] {
				if rd, exists := snap.Roles[ra.Role]; exists {
					perms = append(perms, rd.Permissions...)
				}
			}
			for _, pg := range snap.Grants[uid] {
				perms = append(perms, pg.Permission)
			}
		}
	}
	return &rawadmin.Principal{
		ID:           uid,
		Name:         uid,
		TenantID:     tenantID,
		Roles:        slices.Clone(roles),
		Permissions:  perms,
		IsSuperAdmin: isAdmin,
	}, nil
}

type mvcPanelAuditSink struct {
	app   *App
	inner rawadmin.AuditSink
}

func (s *mvcPanelAuditSink) Record(ctx context.Context, entry rawadmin.AuditEntry) error {
	if s.app != nil {
		if err := s.app.PublishMandatoryAudit(ctx, "admin.panel."+entry.Event, map[string]any{
			"resource":  entry.Resource,
			"record_id": entry.RecordID,
			"summary":   entry.Summary,
			"changes":   entry.Changes,
		}, map[string]any{
			"actor_id":      entry.ActorID,
			"tenant_id":     entry.TenantID,
			"resource_type": entry.Resource,
			"resource_id":   entry.RecordID,
		}); err != nil {
			return err
		}
	}
	return s.inner.Record(ctx, entry)
}

func (s *mvcPanelAuditSink) List(ctx context.Context, tenantID string, limit int, filterResource string) ([]rawadmin.AuditEntry, error) {
	return s.inner.List(ctx, tenantID, limit, filterResource)
}

type mvcStoreDataStore struct {
	app *App
}

func (s *mvcStoreDataStore) withTenant(ctx context.Context, tenantID string) context.Context {
	if tenantID != "" {
		return store.WithTenant(ctx, tenantID)
	}
	return ctx
}

func (s *mvcStoreDataStore) List(ctx context.Context, table string, q rawadmin.ListQuery) (rawadmin.ListResult, error) {
	qCtx := s.withTenant(ctx, q.TenantID)
	recs, err := s.app.storeList(qCtx, table, q.SortField, q.SortDesc)
	if err != nil {
		return rawadmin.ListResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(q.Search))
	var matched []rawadmin.Record
	for _, r := range recs {
		if q.TenantID != "" && r["tenant_id"] != nil && fmt.Sprint(r["tenant_id"]) != q.TenantID {
			continue
		}
		okFilter := true
		for fk, fv := range q.Filters {
			if fv != "" && !strings.EqualFold(fmt.Sprint(r[fk]), fv) {
				okFilter = false
				break
			}
		}
		if !okFilter {
			continue
		}
		if needle != "" && len(q.SearchableFields) > 0 {
			hit := false
			for _, sf := range q.SearchableFields {
				if strings.Contains(strings.ToLower(fmt.Sprint(r[sf])), needle) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		matched = append(matched, rawadmin.Record(r))
	}
	if q.SortField == "" {
		sort.Slice(matched, func(i, j int) bool {
			return fmt.Sprint(matched[i]["id"]) < fmt.Sprint(matched[j]["id"])
		})
	}
	page := max(q.Page, 1)
	perPage := q.PerPage
	if perPage <= 0 {
		perPage = 25
	}
	total := len(matched)
	start := (page - 1) * perPage
	var items []rawadmin.Record
	if start < total {
		items = matched[start:min(start+perPage, total)]
	} else {
		items = []rawadmin.Record{}
	}
	return rawadmin.ListResult{
		Items:      items,
		Total:      total,
		Page:       page,
		PerPage:    perPage,
		TotalPages: max(1, (total+perPage-1)/perPage),
	}, nil
}

func (s *mvcStoreDataStore) Get(ctx context.Context, table, tenantID, id string) (rawadmin.Record, error) {
	rec, err := s.app.storeFindByID(s.withTenant(ctx, tenantID), table, id)
	if err != nil || rec == nil {
		return nil, rawadmin.ErrNotFound
	}
	if tenantID != "" && rec["tenant_id"] != nil && fmt.Sprint(rec["tenant_id"]) != tenantID {
		return nil, rawadmin.ErrNotFound
	}
	return rawadmin.Record(rec), nil
}

func (s *mvcStoreDataStore) Create(ctx context.Context, table, tenantID string, data rawadmin.Record) (rawadmin.Record, error) {
	in := store.Record(data)
	if tenantID != "" {
		in["tenant_id"] = tenantID
	}
	created, err := s.app.storeInsert(s.withTenant(ctx, tenantID), table, in)
	if err != nil {
		return nil, err
	}
	return rawadmin.Record(created), nil
}

func (s *mvcStoreDataStore) Update(ctx context.Context, table, tenantID, id string, patch rawadmin.Record) (rawadmin.Record, error) {
	if _, err := s.Get(ctx, table, tenantID, id); err != nil {
		return nil, err
	}
	updated, err := s.app.storeUpdate(s.withTenant(ctx, tenantID), table, id, store.Record(patch))
	if err != nil {
		return nil, err
	}
	return rawadmin.Record(updated), nil
}

func (s *mvcStoreDataStore) Delete(ctx context.Context, table, tenantID, id string) error {
	if _, err := s.Get(ctx, table, tenantID, id); err != nil {
		return err
	}
	return s.app.storeDelete(s.withTenant(ctx, tenantID), table, id)
}

func (s *mvcStoreDataStore) Count(ctx context.Context, table, tenantID string) (int, error) {
	res, err := s.List(ctx, table, rawadmin.ListQuery{TenantID: tenantID, Page: 1, PerPage: 500})
	if err != nil {
		return 0, err
	}
	return res.Total, nil
}
