package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawimage "github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/myersdiff"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func (app *App) configureAdminPanelIntegration(secretBytes []byte, opts Options) error {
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

	var storageBridge *adminpack.PackStorageBridge
	if app.Storage != nil {
		var bridgeRoot string
		if adminDir != "" {
			bridgeRoot = filepath.Join(adminDir, "storage")
		}
		sb, sbErr := adminpack.NewPackStorageBridge(adminpack.PackStorageBridgeOptions{
			Storage: app.Storage,
			Mounts:  app.Storage.Mounts(),
			RootDir: bridgeRoot,
			Observer: func(ev storage.OperationEvent) {
				if app.Metrics != nil {
					app.Metrics.Counter("rawgo_storage_operations_total").Inc()
					if ev.Err != nil {
						app.Metrics.Counter("rawgo_storage_errors_total").Inc()
					}
				}
			},
		})
		if sbErr != nil {
			return sbErr
		}
		storageBridge = sb
	}

	var panel *rawadmin.Panel

	var edgeCacheDir string
	if adminDir != "" {
		edgeCacheDir = filepath.Join(adminDir, "edge_cache")
	}
	tlog, err := merkle.NewTransparencyGossipEngine("rawgo.mvc.admin.continuity/v1")
	if err != nil {
		return err
	}
	continuityBridge, err := adminpack.NewPackContinuityEdgeBridge(adminpack.PackContinuityEdgeBridgeOptions{
		EdgeCacheDir:  edgeCacheDir,
		AppCache:      app.Cache,
		SigningSecret: csrfKey,
		Origin:        "rawgo.mvc.admin.continuity/v1",
		PanelLookup: func() *rawadmin.Panel {
			return panel
		},
		LineDiffer: func(before, after string) []rawadmin.TextDiffHunk {
			res, dErr := myersdiff.Diff(myersdiff.DiffRequest{
				OldText:   before,
				NewText:   after,
				Algorithm: "myers_linear",
			})
			if dErr != nil {
				return nil
			}
			out := make([]rawadmin.TextDiffHunk, 0, len(res.Script))
			for _, op := range res.Script {
				out = append(out, rawadmin.TextDiffHunk{
					Op:   string(op.Kind),
					Line: op.Text,
				})
			}
			return out
		},
		ExtraAttest: func(_ context.Context, snap rawadmin.BackupSnapshotManifest) (map[string]string, error) {
			_, sth, cosigs, aErr := tlog.AppendRecord("admin.backup.snapshot", snap.ID, []byte(snap.MerkleRoot))
			if aErr != nil {
				return nil, aErr
			}
			sthRaw, err := json.Marshal(sth)
			if err != nil {
				return nil, err
			}
			extra := map[string]string{
				"tlog_sth_json":      string(sthRaw),
				"tlog_witness_count": strconv.Itoa(len(cosigs)),
			}
			if len(cosigs) > 0 {
				if csRaw, cErr := json.Marshal(cosigs[0]); cErr == nil {
					extra["tlog_cosig_json"] = string(csRaw)
				}
			}
			return extra, nil
		},
		ExtraVerify: func(_ context.Context, snap rawadmin.BackupSnapshotManifest) error {
			rawSTH := strings.TrimSpace(snap.Attestation["tlog_sth_json"])
			if rawSTH == "" {
				return nil
			}
			var sth merkle.SignedTreeHead
			if err := json.Unmarshal([]byte(rawSTH), &sth); err != nil {
				return err
			}
			if !strings.EqualFold(sth.LogPublicKeyHex, tlog.LogPublicKeyHex()) {
				return merkle.ErrInvalidSTHSignature
			}
			if err := merkle.VerifySTHSignature(sth); err != nil {
				return err
			}
			if rawCS := strings.TrimSpace(snap.Attestation["tlog_cosig_json"]); rawCS != "" {
				var cs merkle.WitnessCosignature
				if err := json.Unmarshal([]byte(rawCS), &cs); err != nil {
					return err
				}
				if err := merkle.VerifyWitnessObservation(sth, cs); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if c := app.Container(); c != nil {
		_ = ProvideTyped[*adminpack.PackContinuityEdgeBridge](
			c,
			"admin.continuity_edge_bridge",
			LifetimeSingleton,
			nil,
			func(_ context.Context, _ *Container) (*adminpack.PackContinuityEdgeBridge, error) {
				return continuityBridge, nil
			},
			func(_ context.Context, b *adminpack.PackContinuityEdgeBridge) error {
				return b.Close()
			},
		)
		_, _ = c.Resolve(context.Background(), "admin.continuity_edge_bridge")
	}

	panel, err = rawadmin.New(rawadmin.Config{
		BrandTitle:           brand,
		Prefix:               "/admin",
		LoginURL:             "/login",
		DataDir:              adminDir,
		Store:                &mvcStoreDataStore{app: app},
		Collab:               adminpack.NewCRDTCollabEngine("mvc-admin", 2*time.Minute),
		Audit:                &mvcPanelAuditSink{app: app, inner: localAudit},
		Assistant:            adminpack.NewAIVectorEditorialAssistant(app.AI),
		Locales:              adminpack.NormalizeLocaleSpecs(nil),
		CSRFSecret:           csrfKey,
		BaseStylesheetProvider: func() string {
			return cachedDefaultCSSBundle().CSS
		},
		StorageBridge:        storageBridge,
		ContinuityEdgeBridge: continuityBridge,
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

	if storageBridge != nil {
		storageBridge.SetProfileLookup(func(tenantID, profileID string) (rawadmin.StorageProfile, bool) {
			prof, gErr := panel.GetStorageProfile(tenantID, profileID)
			return prof, gErr == nil
		})
		webdavHandler, _, wdErr := adminpack.NewAuthenticatedWebDAVHandler(
			storageBridge.WebDAVDisk(),
			"/_rawgo/admin/webdav",
			64<<20,
			func(r *http.Request) (*rawadmin.Principal, error) {
				return app.resolveMVCAdminPrincipal(r)
			},
			panel,
			nil, // root mvc CSRF middleware already guards session-authenticated requests while exempting verified Bearer/DPoP tokens
		)
		if wdErr != nil {
			return wdErr
		}
		app.Router.Mount("/_rawgo/admin/webdav", webdavHandler)
	}

	// Hook V9 wavelet perceptual hash, multi-size responsive PNG derivatives (thumb 320px, medium 768px),
	// and BM25 media/document indexing via app.ImageProcessor + app.Storage + app.Search.
	if app.ImageProcessor != nil && app.Storage != nil {
		panel.AddMediaUploadHook(func(ctx context.Context, item *rawadmin.MediaItem, raw []byte) error {
			if strings.HasPrefix(item.MIMEType, "image/") && item.MIMEType != "image/webp" && item.MIMEType != "image/svg+xml" {
				if srcImg, _, decErr := app.ImageProcessor.DecodeBytes(raw); decErr == nil {
					if phash, _, phErr := adminpack.ComputeImageWaveletPHash(srcImg); phErr == nil {
						item.PerceptualHash = phash
					}
					if item.Variants == nil {
						item.Variants = make(map[string]string, 2)
					}
					if fittedThumb, fitErr := rawimage.Fit(srcImg, 320, 320, rawimage.FilterBilinear); fitErr == nil {
						if pngBytes, encErr := rawimage.EncodePNG(fittedThumb); encErr == nil {
							if meta, putErr := app.Storage.Put(ctx, "admin", item.ID+"_thumb.png", bytes.NewReader(pngBytes), map[string]string{
								"source_media_id": item.ID,
								"variant":         "thumb",
							}); putErr == nil {
								item.ThumbURL = "/_rawgo/admin/thumbs/" + meta.ID
								item.Variants["thumb"] = item.ThumbURL
							}
						}
					}
					if fittedMed, fitErr := rawimage.Fit(srcImg, 768, 768, rawimage.FilterBilinear); fitErr == nil {
						if medBytes, encErr := rawimage.EncodePNG(fittedMed); encErr == nil {
							if medMeta, putErr := app.Storage.Put(ctx, "admin", item.ID+"_medium.png", bytes.NewReader(medBytes), map[string]string{
								"source_media_id": item.ID,
								"variant":         "medium",
							}); putErr == nil {
								item.Variants["medium"] = "/_rawgo/admin/thumbs/" + medMeta.ID
							}
						}
					}
				}
			}
			if app.Search != nil && strings.TrimSpace(item.ID) != "" {
				title := strings.TrimSpace(item.Title)
				if title == "" {
					title = item.Filename
				} else if item.Filename != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(item.Filename)) {
					title = title + " (" + item.Filename + ")"
				}
				_ = app.Search.Index(ctx, search.Document{
					ID: "media:" + item.ID,
					Fields: map[string]string{
						"title":   title,
						"summary": strings.TrimSpace(item.MIMEType + " " + strings.Join(item.Tags, " ")),
						"body":    strings.Join([]string{item.Filename, item.Title, item.Description, item.Caption, item.AltText, strings.Join(item.Tags, " ")}, "\n"),
					},
					Stored: map[string]any{
						"url": "/admin/media-folders?item=" + item.ID,
					},
				})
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

	// V8 Real-Time Composition: Bridge AdminPanel SDSPA/SSE/Lock/Epoch events onto app.Events, app.SDSPA, app.LiveEngine, and app.Sessions
	panel.OnRealtimeEvent(func(ev rawadmin.AdminRealtimeEvent) {
		bgCtx := context.Background()
		if app.Events != nil {
			_ = app.Events.Publish(bgCtx, event.Event{
				Name:   "admin.realtime." + ev.Type,
				Source: "mvc/admin",
				Payload: map[string]any{
					"id":             ev.ID,
					"tenant_id":      ev.TenantID,
					"type":           ev.Type,
					"target":         ev.Target,
					"url":            ev.URL,
					"content_type":   ev.ContentType,
					"content_id":     ev.ContentID,
					"actor_id":       ev.ActorID,
					"target_user_id": ev.TargetUserID,
					"session_epoch":  ev.SessionEpoch,
					"message":        ev.Message,
				},
			})
		}
		if app.SDSPA != nil {
			switch ev.Type {
			case "oob":
				if ev.Target != "" {
					_, _ = app.SDSPA.PushOOB(sdspa.OOBSwap{
						Target: ev.Target,
						Mode:   sdspa.SwapMode(ev.Swap),
						HTML:   ev.HTML,
					}, "global")
				}
			case "invalidate":
				if ev.URL != "" {
					_, _ = app.SDSPA.Invalidate(ev.URL, ev.Revalidate, "global")
				}
			}
		}
		if app.LiveEngine != nil {
			app.LiveEngine.BroadcastRoom(bgCtx, NormalizeRealtimeRoomTopic("admin:presence"), "admin:"+ev.Type, ev)
		}
		if ev.Type == "epoch_revoked" && ev.TargetUserID != "" {
			_, _ = app.bumpAccountSecurityEpoch(bgCtx, ev.TargetUserID)
		}
	})

	if app.LiveEngine != nil && !app.LiveEngine.HasComponent("admin-live-presence") {
		app.LiveEngine.Register("admin-live-presence", func() live.Component {
			return &mvcAdminLivePresenceComponent{app: app}
		})
	}

	// Mirror any already-registered AdminResourceSpecs (such as default "users") onto AdminPanel
	if app.AdminResources != nil {
		for _, sp := range app.AdminResources.List() {
			app.syncAdminResourceToPanel(sp)
		}
	}

	// Mount AdminPanel under /admin (explicit routes in auth_sanctum_oauth_admin_mvc.go take precedence cleanly)
	app.Router.Mount("/admin", panel)
	app.configureUnifiedThemeBridge(opts)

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

	app.RegisterOperation("admin.cms.export_theme_json", func(_ context.Context, a *App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		raw, tErr := a.AdminPanel.ExportThemeJSON(tenantID, themeID)
		if tErr != nil {
			return nil, tErr
		}
		return map[string]any{"theme_id": themeID, "theme_json": string(raw)}, nil
	})

	app.RegisterOperation("admin.acf.export_schema", func(_ context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		raw, sErr := a.AdminPanel.ExportACFSchemaBundle(tenantID)
		if sErr != nil {
			return nil, sErr
		}
		return map[string]any{"schema_json": string(raw)}, nil
	})

	app.RegisterOperation("admin.acf.generate_go_types", func(_ context.Context, a *App, input map[string]any) (any, error) {
		pkgName, _ := input["package"].(string)
		tenantID, _ := input["tenant_id"].(string)
		groupSlug, _ := input["group"].(string)
		return map[string]any{"code": a.AdminPanel.GenerateACFGoStructs(pkgName, tenantID, groupSlug)}, nil
	})

	app.RegisterOperation("admin.storage.probe_profile", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		profileID, _ := input["profile_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "mvc-storage-probe", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.VerifyStorageProfile(ctx, sys, profileID)
	})

	app.RegisterOperation("admin.storage.run_maintenance", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		action, _ := input["action"].(string)
		srcID, _ := input["source_profile_id"].(string)
		dstID, _ := input["target_profile_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		var mediaIDs []string
		switch v := input["media_ids"].(type) {
		case []string:
			mediaIDs = v
		case []any:
			for _, elem := range v {
				if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
					mediaIDs = append(mediaIDs, s)
				}
			}
		}
		concurrency, _ := input["concurrency"].(int)
		sys := &rawadmin.Principal{ID: "mvc-storage-maint", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.RunStorageMaintenance(ctx, sys, rawadmin.StorageMaintenanceRequest{
			Action:          action,
			SourceProfileID: srcID,
			TargetProfileID: dstID,
			MediaIDs:        mediaIDs,
			Concurrency:     concurrency,
		})
	})

	app.RegisterOperation("admin.storage.create_signed_link", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		mediaID, _ := input["media_id"].(string)
		libraryID, _ := input["library_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		maxDownloads, _ := input["max_downloads"].(int)
		ttl := 15 * time.Minute
		if d, ok := input["ttl"].(time.Duration); ok && d > 0 {
			ttl = d
		} else if mins, ok := input["ttl_minutes"].(int); ok && mins > 0 {
			ttl = time.Duration(mins) * time.Minute
		} else if secs, ok := input["ttl_seconds"].(int); ok && secs > 0 {
			ttl = time.Duration(secs) * time.Second
		}
		sys := &rawadmin.Principal{ID: "mvc-signed-link", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.CreateSignedDownloadLink(ctx, sys, mediaID, libraryID, ttl, maxDownloads)
	})

	// V10 Continuity, CoW Staging & Surrogate-Key Edge Performance reusable domain operations
	app.RegisterOperation("admin.continuity.create_snapshot", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		label, _ := input["label"].(string)
		note, _ := input["note"].(string)
		kindStr, _ := input["kind"].(string)
		profileID, _ := input["storage_profile_id"].(string)
		parentID, _ := input["parent_snapshot_id"].(string)
		includeMedia, _ := input["include_media_blobs"].(bool)
		includeResources, _ := input["include_resources"].(bool)
		sys := &rawadmin.Principal{ID: "mvc-continuity", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.CreateBackupSnapshot(ctx, sys, rawadmin.BackupCreateRequest{
			Label:             label,
			Note:              note,
			Kind:              rawadmin.BackupSnapshotKind(kindStr),
			StorageProfileID:  profileID,
			ParentSnapshotID:  parentID,
			IncludeMediaBlobs: includeMedia,
			IncludeResources:  includeResources,
		})
	})

	app.RegisterOperation("admin.continuity.verify_snapshot", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		snapshotID, _ := input["snapshot_id"].(string)
		sys := &rawadmin.Principal{ID: "mvc-continuity", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.VerifyBackupSnapshot(ctx, sys, snapshotID)
	})

	app.RegisterOperation("admin.continuity.restore_snapshot", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		snapshotID, _ := input["snapshot_id"].(string)
		dryRun, _ := input["dry_run"].(bool)
		skipSafety, _ := input["skip_safety_checkpoint"].(bool)
		restoreContent, _ := input["restore_content"].(bool)
		restoreSchemas, _ := input["restore_schemas_and_themes"].(bool)
		restoreSettings, _ := input["restore_settings_and_menus"].(bool)
		restoreMedia, _ := input["restore_media"].(bool)
		restoreResources, _ := input["restore_resources"].(bool)
		sys := &rawadmin.Principal{ID: "mvc-continuity", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.RestoreBackupSnapshot(ctx, sys, rawadmin.BackupRestoreOptions{
			SnapshotID:              snapshotID,
			DryRun:                  dryRun,
			SkipSafetyCheckpoint:    skipSafety,
			RestoreContent:          restoreContent,
			RestoreSchemasAndThemes: restoreSchemas,
			RestoreSettingsAndMenus: restoreSettings,
			RestoreMedia:            restoreMedia,
			RestoreResources:        restoreResources,
		})
	})

	app.RegisterOperation("admin.staging.promote", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		envID, _ := input["env_id"].(string)
		allowConflicts, _ := input["allow_overwrite_conflicts"].(bool)
		preserveLive := true
		if explicit, ok := input["preserve_live_operational_data"].(bool); ok {
			preserveLive = explicit
		}
		sys := &rawadmin.Principal{ID: "mvc-staging", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.PromoteStagingEnvironment(ctx, sys, rawadmin.StagingPromoteRequest{
			EnvID:                       envID,
			EntityKeys:                  adminpack.ParseStringSliceArg(input["entity_keys"]),
			AllowOverwriteConflicts:     allowConflicts,
			PreserveLiveOperationalData: preserveLive,
		})
	})

	app.RegisterOperation("admin.edge.purge_tags", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		tags := adminpack.ParseStringSliceArg(input["tags"])
		sys := &rawadmin.Principal{ID: "mvc-edge", TenantID: tenantID, IsSuperAdmin: true}
		purged, pErr := a.AdminPanel.InvalidateEdgeCacheByTags(ctx, sys, tags...)
		if pErr != nil {
			return nil, pErr
		}
		return map[string]any{"purged": purged, "tags": tags}, nil
	})

	app.RegisterOperation("admin.edge.warm", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		extraPaths := adminpack.ParseStringSliceArg(input["paths"])
		var h http.Handler
		if customH, ok := input["handler"].(http.Handler); ok {
			h = customH
		}
		sys := &rawadmin.Principal{ID: "mvc-edge", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.WarmEdgeCache(ctx, sys, h, extraPaths...)
	})

	// V11 Dynamic Schema-Driven GraphQL Bridge (/_rawgo/admin/graphql) + Schema/Migration Operations
	gqlBridge := adminpack.NewAdminGraphQLBridge(adminpack.AdminGraphQLBridgeOptions{
		Panel: panel,
		Authenticator: func(r *http.Request) (*rawadmin.Principal, error) {
			return app.resolveMVCAdminPrincipal(r)
		},
	})
	if c := app.Container(); c != nil {
		_ = ProvideTyped[*adminpack.AdminGraphQLBridge](
			c,
			"admin.graphql_bridge",
			LifetimeSingleton,
			nil,
			func(_ context.Context, _ *Container) (*adminpack.AdminGraphQLBridge, error) {
				return gqlBridge, nil
			},
			nil,
		)
		_, _ = c.Resolve(context.Background(), "admin.graphql_bridge")
	}
	app.Router.Mount("/_rawgo/admin/graphql", gqlBridge)

	app.RegisterOperation("admin.schema.graph", func(_ context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		return a.AdminPanel.BuildSchemaGraph(tenantID), nil
	})

	app.RegisterOperation("admin.schema.openapi", func(_ context.Context, a *App, input map[string]any) (any, error) {
		siteURL, _ := input["site_url"].(string)
		tenantID, _ := input["tenant_id"].(string)
		return a.AdminPanel.BuildDeliveryOpenAPISpec(siteURL, tenantID), nil
	})

	app.RegisterOperation("admin.graphql.sdl", func(_ context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		gb := a.AdminGraphQLBridge()
		if gb == nil {
			return map[string]any{"sdl": ""}, nil
		}
		return map[string]any{"sdl": gb.SDL(tenantID)}, nil
	})

	app.RegisterOperation("admin.acf.migrate_field", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		groupSlug, _ := input["group_slug"].(string)
		oldName, _ := input["old_name"].(string)
		newName, _ := input["new_name"].(string)
		newType, _ := input["new_type"].(string)
		dryRun, _ := input["dry_run"].(bool)
		sys := &rawadmin.Principal{ID: "mvc-schema-migrator", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.MigrateFieldSchema(ctx, sys, rawadmin.FieldMigrationRequest{
			GroupSlug: groupSlug,
			OldName:   oldName,
			NewName:   newName,
			NewType:   rawadmin.ACFFieldType(newType),
			DryRun:    dryRun,
		})
	})

	app.RegisterOperation("admin.acf.import_wp_json", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		rawJSON, _ := input["json"].(string)
		dryRun, _ := input["dry_run"].(bool)
		sys := &rawadmin.Principal{ID: "mvc-schema-importer", TenantID: tenantID, IsSuperAdmin: true}
		return a.AdminPanel.ImportWordPressPluginSchemas(ctx, sys, []byte(rawJSON), dryRun)
	})

	return nil
}

// AdminGraphQLBridge returns the V11 dynamic schema-driven AdminGraphQLBridge mounted on /_rawgo/admin/graphql.
func (app *App) AdminGraphQLBridge() *adminpack.AdminGraphQLBridge {
	if app == nil {
		return nil
	}
	c := app.Container()
	if c == nil {
		return nil
	}
	raw, err := c.Resolve(context.Background(), "admin.graphql_bridge")
	if err != nil {
		return nil
	}
	b, _ := raw.(*adminpack.AdminGraphQLBridge)
	return b
}

// RegisterContentType registers a code-first Custom Post Type on app.AdminPanel.
func (app *App) RegisterContentType(spec rawadmin.ContentTypeSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.RegisterContentType(spec)
}

// RegisterTaxonomy registers a code-first Taxonomy on app.AdminPanel.
func (app *App) RegisterTaxonomy(spec rawadmin.TaxonomySpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.RegisterTaxonomy(spec)
}

// RegisterFieldGroup registers a code-first FieldGroupSpec on app.AdminPanel.
func (app *App) RegisterFieldGroup(spec rawadmin.FieldGroupSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.RegisterFieldGroup(spec)
}

// RegisterMetaBox registers a programmatic MetaBoxSpec on app.AdminPanel.
func (app *App) RegisterMetaBox(spec rawadmin.MetaBoxSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.RegisterMetaBox(spec)
}

// RegisterOptionsPage registers a code-first OptionsPageSpec on app.AdminPanel.
func (app *App) RegisterOptionsPage(spec rawadmin.OptionsPageSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.RegisterOptionsPage(spec)
}

// RegisterPublicSubmissionForm registers a code-first front-end submission form on app.AdminPanel.
func (app *App) RegisterPublicSubmissionForm(spec rawadmin.PublicSubmissionFormSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.RegisterPublicSubmissionForm(spec)
}

// QueryAdminContent executes a typed ContentQuery (MetaQuery, TaxQuery, RelQuery, Facets, Preload) on app.AdminPanel.
func (app *App) QueryAdminContent(ctx context.Context, pr *rawadmin.Principal, q rawadmin.ContentQuery) (rawadmin.ContentQueryResult, error) {
	if app == nil || app.AdminPanel == nil {
		return rawadmin.ContentQueryResult{}, fmt.Errorf("mvc: AdminPanel is not initialized")
	}
	return app.AdminPanel.ExecuteContentQuery(ctx, pr, q)
}

// AdminOptions returns the structured OptionsPage values for (tenantID, pageSlug).
func (app *App) AdminOptions(tenantID, pageSlug string) rawadmin.Record {
	if app == nil || app.AdminPanel == nil {
		return rawadmin.Record{}
	}
	return app.AdminPanel.GetOptionsValues(tenantID, pageSlug)
}

// AdminContinuityBridge returns the V10 PackContinuityEdgeBridge wired onto app.AdminPanel.
func (app *App) AdminContinuityBridge() *adminpack.PackContinuityEdgeBridge {
	if app == nil {
		return nil
	}
	c := app.Container()
	if c == nil {
		return nil
	}
	raw, err := c.Resolve(context.Background(), "admin.continuity_edge_bridge")
	if err != nil {
		return nil
	}
	b, _ := raw.(*adminpack.PackContinuityEdgeBridge)
	return b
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
	var attrs map[string]string
	if sess := session.FromContext(r.Context()); sess != nil && sess.SecurityEpoch() > 0 {
		attrs = map[string]string{"session_epoch": strconv.FormatUint(sess.SecurityEpoch(), 10)}
	} else if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil && ap.SecurityEpoch > 0 {
		attrs = map[string]string{"session_epoch": strconv.FormatInt(ap.SecurityEpoch, 10)}
	}
	return &rawadmin.Principal{
		ID:           uid,
		Name:         uid,
		TenantID:     tenantID,
		Roles:        slices.Clone(roles),
		Permissions:  perms,
		IsSuperAdmin: isAdmin,
		Attributes:   attrs,
	}, nil
}

type mvcAdminLivePresenceComponent struct {
	live.ComponentBase `live:"-"`
	app                *App
}

func (c *mvcAdminLivePresenceComponent) Name() string { return "admin-live-presence" }

func (c *mvcAdminLivePresenceComponent) Render(_ context.Context) (live.HTML, error) {
	if c.app == nil || c.app.AdminPanel == nil {
		return live.HTML(`<div class="rg-live-presence" data-live-admin="idle"></div>`), nil
	}
	st := c.app.AdminPanel.SDSPAStats()
	locks := len(c.app.AdminPanel.ActiveContentLocks("", ""))
	return live.RenderTemplate("admin-live-presence",
		`<div class="rg-live-presence" data-live-admin="active"><span>SPA Swaps: {{.Swaps}}</span> &middot; <span>Active Locks: {{.Locks}}</span> &middot; <span>SSE Clients: {{.SSE}}</span></div>`,
		map[string]any{
			"Swaps": st.PartialExtractions,
			"Locks": locks,
			"SSE":   st.ActiveSSEClients,
		})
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

// RegisterAdminCPT registers a Custom Post Type on the full-stack MVC app's AdminPanel.
func (app *App) RegisterAdminCPT(spec rawadmin.ContentTypeSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not configured")
	}
	return app.AdminPanel.RegisterContentType(spec)
}

// RegisterAdminTaxonomy registers a Custom Taxonomy on the full-stack MVC app's AdminPanel.
func (app *App) RegisterAdminTaxonomy(spec rawadmin.TaxonomySpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not configured")
	}
	return app.AdminPanel.RegisterTaxonomy(spec)
}

// RegisterAdminFieldGroup registers a structured Custom Field Group on the full-stack MVC app's AdminPanel.
func (app *App) RegisterAdminFieldGroup(spec rawadmin.FieldGroupSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not configured")
	}
	return app.AdminPanel.RegisterFieldGroup(spec)
}

// RegisterAdminMetaBox registers a Universal MetaBoxSpec on the full-stack MVC app's AdminPanel.
func (app *App) RegisterAdminMetaBox(spec rawadmin.MetaBoxSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not configured")
	}
	return app.AdminPanel.RegisterMetaBox(spec)
}

// GetAdminOptions retrieves typed Options Page values from the full-stack MVC app's AdminPanel.
func (app *App) GetAdminOptions(tenantID, pageSlug string) rawadmin.Record {
	if app == nil || app.AdminPanel == nil {
		return rawadmin.Record{}
	}
	return app.AdminPanel.GetOptionsValues(tenantID, pageSlug)
}

// RegisterAdminTheme registers or updates a ThemeSpec on the full-stack MVC app's AdminPanel.
func (app *App) RegisterAdminTheme(spec rawadmin.ThemeSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not configured")
	}
	app.AdminPanel.RegisterTheme(spec)
	return nil
}

// RegisterAdminPlugin registers a WordPress-parity PluginSpec on the full-stack MVC app's AdminPanel.
func (app *App) RegisterAdminPlugin(spec rawadmin.PluginSpec) error {
	if app == nil || app.AdminPanel == nil {
		return fmt.Errorf("mvc: AdminPanel is not configured")
	}
	return app.AdminPanel.RegisterPlugin(spec)
}

// IsAdminPluginActive reports whether a registered or installed plugin is currently active for tenantID.
func (app *App) IsAdminPluginActive(tenantID, slug string) bool {
	if app == nil || app.AdminPanel == nil {
		return false
	}
	return app.AdminPanel.IsPluginActive(tenantID, slug)
}
