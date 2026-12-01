package mvc

import (
	"context"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func (app *App) newCompositeAssetsHandler(legacy *view.AssetManager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")
		rel = strings.TrimPrefix(rel, "/")
		if app != nil && app.AssetServer != nil && rel != "" {
			serveFromAssetServer := false
			if app.VirtualAssets != nil {
				if _, ok := app.VirtualAssets.Get(rel); ok {
					serveFromAssetServer = true
				}
			}
			if !serveFromAssetServer {
				if snap := app.AssetServer.ActiveSnapshot(); snap != nil && snap.Manifest != nil {
					_, okFp := snap.Manifest.LookupFingerprinted(rel)
					_, okLog := snap.Manifest.LookupLogical(rel)
					serveFromAssetServer = okFp || okLog
				}
			}
			if serveFromAssetServer {
				r2 := *r
				u2 := *r.URL
				u2.Path = "/assets/" + rel
				r2.URL = &u2
				app.AssetServer.ServeHTTP(w, &r2)
				return
			}
		}
		if legacy != nil {
			legacy.ServeHTTP(w, r)
			return
		}
		if app != nil && app.AssetServer != nil {
			app.AssetServer.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

type cachedBuiltinAssets struct {
	prep        *assets.PrepareResult
	preparedSrc *assets.Source
}

var getCachedBuiltinAssets = sync.OnceValues(func() (*cachedBuiltinAssets, error) {
	builtinFS := fstest.MapFS{
		"rawgo.css":         &fstest.MapFile{Data: cachedDefaultCSSBundle().Bytes},
		"rawgo-scoped.css":  &fstest.MapFile{Data: cachedScopedStylesheetCSS()},
		"rawgo.js":          &fstest.MapFile{Data: []byte(view.BuiltinJS)},
		"rawgo-reactive.js": &fstest.MapFile{Data: []byte(view.BuiltinReactiveBootJS)},
	}
	builtinSrc, err := assets.NewFSSource(builtinFS, assets.FSSourceOptions{Name: "mvc-builtin"})
	if err != nil {
		return nil, err
	}

	prep, err := assets.Prepare(context.Background(), assets.PrepareConfig{
		Source:                 builtinSrc,
		URLPrefix:              "/assets",
		EnableGzip:             true,
		EnableDeflate:          true,
		AlsoWriteLogicalCopies: true,
		DynamicImportPolicy:    assets.DynamicImportLeaveIntact,
		MissingReferencePolicy: assets.MissingReferenceLeaveIntact,
	})
	if err != nil {
		return nil, err
	}

	preparedFS := make(fstest.MapFS, len(prep.Files))
	for rel, pf := range prep.Files {
		preparedFS[rel] = &fstest.MapFile{Data: pf.Content}
	}
	preparedSrc, err := assets.NewFSSource(preparedFS, assets.FSSourceOptions{Name: "mvc-prepared"})
	if err != nil {
		return nil, err
	}
	return &cachedBuiltinAssets{prep: prep, preparedSrc: preparedSrc}, nil
})

// configureAssetsIntegration wires rawgo-assets (github.com/ericsonweah/rawgo/primitives/assets) into mvc.App
// through its public API while preserving backward compatibility with app.Assets (*view.AssetManager).
func (app *App) configureAssetsIntegration() error {
	if app == nil {
		return nil
	}

	built, err := getCachedBuiltinAssets()
	if err != nil {
		return err
	}
	prep := built.prep
	preparedSrc := built.preparedSrc

	mode := assets.ModeProduction
	if app.Config != nil && strings.EqualFold(app.Config.String("APP_ENV", ""), "development") {
		mode = assets.ModeDevelopment
	}

	virtualAssets, err := assets.NewMemorySource("mvc-virtual", nil)
	if err != nil {
		return err
	}

	srv, err := assets.NewServer(assets.ServerConfig{
		URLPrefix:               "/assets",
		Mode:                    mode,
		Sources:                 []*assets.Source{virtualAssets.Source(), preparedSrc},
		PinnedSources:           []*assets.Source{virtualAssets.Source()},
		AllowedUnlistedPrefixes: []string{"theme.css", "admin-theme.css", "_themes/", "themes/"},
		Manifest:                prep.Manifest,
		RequireManifest:         mode == assets.ModeProduction,
		AllowLogicalURLs:        true,
		AllowUnlistedAssets:     true,
		EnablePrecompressed:     true,
		Observer: func(ctx context.Context, ev assets.RequestEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_assets_requests_total").Inc()
				if ev.Status >= 400 {
					app.Metrics.Counter("rawgo_assets_errors_total").Inc()
				}
			}
			if app.Events != nil {
				_ = app.Events.Publish(ctx, event.Event{
					Name:    "assets.http.served",
					Source:  "assets",
					Payload: ev,
					Metadata: map[string]any{
						"status":       ev.Status,
						"encoding":     ev.Encoding,
						"content_type": ev.ContentType,
						"bytes":        ev.BytesServed,
						"release_id":   ev.ReleaseID,
					},
				})
			}
		},
	})
	if err != nil {
		return err
	}

	resolver, err := assets.NewResolver(assets.ResolverConfig{
		Mode:                   mode,
		URLPrefix:              "/assets",
		Manifest:               prep.Manifest,
		Source:                 preparedSrc,
		AllowDevFallbackInProd: true,
	})
	if err != nil {
		_ = srv.Close()
		return err
	}

	app.AssetServer = srv
	app.AssetResolver = resolver
	app.VirtualAssets = virtualAssets

	if app.Health != nil {
		app.Health.Register("assets", func(_ context.Context) error {
			if app.AssetServer == nil || app.AssetServer.ActiveSnapshot() == nil {
				return errors.New("assets server snapshot unavailable")
			}
			return nil
		})
	}

	app.registerAssetsOperations()
	app.registerAssetsConsoleCommands()
	return nil
}

func (app *App) registerAssetsOperations() {
	app.RegisterOperation("assets.prepare", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		srcDir, _ := input["source_dir"].(string)
		outDir, _ := input["output_dir"].(string)
		prefix, _ := input["url_prefix"].(string)
		if prefix == "" {
			prefix = "/assets"
		}
		res, err := a.PrepareAndActivateAssets(ctx, assets.PrepareConfig{
			SourceDir:     srcDir,
			OutputDir:     outDir,
			URLPrefix:     prefix,
			EnableGzip:    true,
			EnableDeflate: true,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"release_id":    res.Manifest.ReleaseID,
			"total_source":  res.TotalSource,
			"total_written": res.TotalWritten,
			"manifest_path": res.ManifestPath,
		}, nil
	})

	app.RegisterOperation("assets.verify", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		outDir, _ := input["output_dir"].(string)
		m, err := assets.LoadManifest(filepath.Join(outDir, "manifest.json"))
		if err != nil {
			return nil, err
		}
		src, err := assets.NewDirSource(outDir)
		if err != nil {
			return nil, err
		}
		if err := assets.VerifyRelease(src, m); err != nil {
			return nil, err
		}
		return map[string]any{
			"release_id": m.ReleaseID,
			"assets":     len(m.Assets),
			"verified":   true,
		}, nil
	})

	app.RegisterOperation("assets.rollback", func(_ context.Context, a *App, input map[string]any) (any, error) {
		outDir, _ := input["output_dir"].(string)
		relID, _ := input["release_id"].(string)
		if strings.TrimSpace(outDir) != "" {
			m, err := assets.RollbackReleaseOnDisk(outDir, relID)
			if err != nil {
				return nil, err
			}
			src, err := assets.NewDirSource(outDir)
			if err == nil {
				_ = a.AssetServer.ActivateSnapshot(m, src)
				_ = a.AssetResolver.SetManifest(m)
			}
			return map[string]any{"release_id": m.ReleaseID, "mode": "disk"}, nil
		}
		m, err := a.RollbackAssets()
		if err != nil {
			return nil, err
		}
		return map[string]any{"release_id": m.ReleaseID, "mode": "memory"}, nil
	})

	app.RegisterOperation("assets.prune", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		outDir, _ := input["output_dir"].(string)
		keep := 2
		if k, ok := input["keep_releases"].(int); ok && k > 0 {
			keep = k
		}
		return assets.PruneReleases(ctx, assets.PruneOptions{
			OutputDir:       outDir,
			KeepReleases:    keep,
			RetentionWindow: 0 * time.Second,
		})
	})

	app.RegisterOperation("assets.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		if a.AssetServer == nil {
			return nil, errors.New("AssetServer not initialized")
		}
		return a.AssetServer.Stats(), nil
	})
}

func registerAssetTemplateFuncs(funcs template.FuncMap, appRef **App) {
	funcs["assetUrl"] = func(logical string) (string, error) {
		if appRef == nil || *appRef == nil || (*appRef).AssetResolver == nil {
			return "/assets/" + strings.TrimPrefix(logical, "/"), nil
		}
		return (*appRef).AssetResolver.URL(logical)
	}
	funcs["assetSRI"] = func(logical string) (string, error) {
		if appRef == nil || *appRef == nil || (*appRef).AssetResolver == nil {
			return "", nil
		}
		return (*appRef).AssetResolver.Integrity(logical)
	}
	funcs["assetScriptTag"] = func(logical string, attrs ...string) (template.HTML, error) {
		if appRef == nil || *appRef == nil || (*appRef).AssetResolver == nil {
			return "", errors.New("mvc: AssetResolver not initialized")
		}
		return (*appRef).AssetResolver.ScriptTag(logical, attrs...)
	}
	funcs["assetStyleTag"] = func(logical string, attrs ...string) (template.HTML, error) {
		if appRef == nil || *appRef == nil || (*appRef).AssetResolver == nil {
			return "", errors.New("mvc: AssetResolver not initialized")
		}
		return (*appRef).AssetResolver.StyleTag(logical, attrs...)
	}
	funcs["assetPreloadTag"] = func(logical string, attrs ...string) (template.HTML, error) {
		if appRef == nil || *appRef == nil || (*appRef).AssetResolver == nil {
			return "", errors.New("mvc: AssetResolver not initialized")
		}
		return (*appRef).AssetResolver.PreloadTag(logical, attrs...)
	}
	funcs["assetImportMapTag"] = func(imports map[string]string, nonce ...string) (template.HTML, error) {
		if appRef == nil || *appRef == nil || (*appRef).AssetResolver == nil {
			return "", errors.New("mvc: AssetResolver not initialized")
		}
		return (*appRef).AssetResolver.ImportMapTag(imports, nonce...)
	}
}

// PrepareAndActivateAssets runs assets.Prepare on cfg, verifies the generated release,
// and atomically activates the new snapshot on app.AssetServer and app.AssetResolver.
func (app *App) PrepareAndActivateAssets(ctx context.Context, cfg assets.PrepareConfig) (*assets.PrepareResult, error) {
	if app == nil || app.AssetServer == nil || app.AssetResolver == nil {
		return nil, errors.New("mvc: AssetServer is not initialized")
	}
	if cfg.URLPrefix == "" {
		cfg.URLPrefix = "/assets"
	}
	res, err := assets.Prepare(ctx, cfg)
	if err != nil {
		return nil, err
	}

	var src *assets.Source
	if strings.TrimSpace(cfg.OutputDir) != "" {
		src, err = assets.NewDirSource(cfg.OutputDir)
		if err != nil {
			return nil, err
		}
	} else {
		memFS := make(fstest.MapFS, len(res.Files))
		for rel, pf := range res.Files {
			memFS[rel] = &fstest.MapFile{Data: pf.Content}
		}
		src, err = assets.NewFSSource(memFS, assets.FSSourceOptions{Name: "mvc-activated"})
		if err != nil {
			return nil, err
		}
	}

	if err := app.AssetServer.ActivateSnapshot(res.Manifest, src); err != nil {
		return nil, err
	}
	if err := app.AssetResolver.SetManifest(res.Manifest); err != nil {
		return nil, err
	}
	return res, nil
}

// MountEmbeddedAssets loads a prepared release from fsys (such as an embed.FS) and activates it
// on app.AssetServer and app.AssetResolver.
func (app *App) MountEmbeddedAssets(fsys fs.FS, subdir, manifestFile string) (*assets.Manifest, error) {
	src, err := assets.NewFSSource(fsys, assets.FSSourceOptions{
		Name:   "mvc-embedded",
		Subdir: subdir,
	})
	if err != nil {
		return nil, err
	}
	if manifestFile == "" {
		manifestFile = "manifest.json"
	}
	m, err := assets.LoadManifestFS(src.FS(), manifestFile)
	if err != nil {
		return nil, err
	}
	if err := app.AssetServer.ActivateSnapshot(m, src); err != nil {
		return nil, err
	}
	if err := app.AssetResolver.SetManifest(m); err != nil {
		return nil, err
	}
	return m, nil
}

// RollbackAssets atomically reverts app.AssetServer and app.AssetResolver to the previous release snapshot.
func (app *App) RollbackAssets() (*assets.Manifest, error) {
	if app == nil || app.AssetServer == nil || app.AssetResolver == nil {
		return nil, errors.New("mvc: AssetServer is not initialized")
	}
	prev, err := app.AssetServer.Rollback()
	if err != nil {
		return nil, err
	}
	if err := app.AssetResolver.SetManifest(prev); err != nil {
		return nil, err
	}
	return prev, nil
}

func (app *App) registerAssetsConsoleCommands() {
	if app == nil || app.Console == nil {
		return
	}

	_ = app.RegisterOperationAsConsoleCommand(
		"assets:prepare",
		"Prepare fingerprinted assets, rewrite ES module/CSS references, precompress sidecars, and emit manifest.json",
		"assets.prepare",
		console.FlagSpec{Name: "source_dir", Type: console.TypeString, Required: true, Description: "Source assets directory"},
		console.FlagSpec{Name: "output_dir", Type: console.TypeString, Required: true, Description: "Managed output directory"},
		console.FlagSpec{Name: "url_prefix", Type: console.TypeString, Default: "/assets", Description: "URL mount prefix"},
	)

	_ = app.RegisterOperationAsConsoleCommand(
		"assets:verify",
		"Verify a prepared asset directory and its manifest.json hashes",
		"assets.verify",
		console.FlagSpec{Name: "output_dir", Type: console.TypeString, Required: true, Description: "Prepared asset directory containing manifest.json"},
	)

	_ = app.RegisterOperationAsConsoleCommand(
		"assets:rollback",
		"Rollback active asset release in-memory and optionally on disk",
		"assets.rollback",
		console.FlagSpec{Name: "output_dir", Type: console.TypeString, Description: "Optional managed output directory on disk"},
		console.FlagSpec{Name: "release_id", Type: console.TypeString, Description: "Optional target release ID"},
	)

	_ = app.RegisterOperationAsConsoleCommand(
		"assets:prune",
		"Prune expired unreferenced asset files from a managed output directory",
		"assets.prune",
		console.FlagSpec{Name: "output_dir", Type: console.TypeString, Required: true, Description: "Managed output directory"},
		console.FlagSpec{Name: "keep_releases", Type: console.TypeInt, Default: "2", Description: "Number of recent releases to retain"},
	)

	_ = app.RegisterOperationAsConsoleCommand(
		"assets:stats",
		"Print active release ID and HTTP asset serving counters",
		"assets.stats",
	)
}

var _ = os.ErrNotExist
