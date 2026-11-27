package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

// ShowcaseApp encapsulates a standalone Go application powered directly by github.com/ericsonweah/rawgo/primitives/nexosjs without MVC.
type ShowcaseApp struct {
	Server *nexosjs.Server
	Count  atomic.Int64
}

// NewShowcaseApp builds the .nexos production artifact in workDir, verifies manifest-only boot, and wires the standalone Server.
func NewShowcaseApp(workDir string) (*ShowcaseApp, error) {
	app := &ShowcaseApp{}
	app.Count.Store(9)

	outputDir := filepath.Join(workDir, ".nexos")
	coord := nexosjs.NewBuildCoordinator(nexosjs.BuildCoordinatorOptions{
		OutputDir: outputDir,
		Compiler: nexosjs.CompilerOptions{
			Name:             "nexos-standalone-showcase",
			Profile:          "production",
			PublicConfig:     map[string]any{"appName": "NexosJS Standalone Showcase", "mode": "standalone"},
			SensitiveStrings: []string{"STANDALONE_DB_PRIVATE_CANARY_KEY"},
			Routes: []nexosjs.RouteSpec{
				{
					ID:         "counter",
					Path:       "/",
					RenderMode: nexosjs.RenderModeServer,
					Islands: []nexosjs.IslandSpec{
						{
							ID:         "counter-island",
							Module:     "virtual:counter-island",
							ExportName: "mount",
							Policy:     nexosjs.HydrationImmediate,
							Props:      map[string]any{"step": 1},
						},
					},
					LayoutLoaders: []nexosjs.LoaderPolicy{
						{
							Guard:          "public",
							Ability:        "public",
							Schema:         map[string]any{"type": "object"},
							ResponseSchema: map[string]any{"type": "object"},
							CacheMode:      "private",
						},
					},
					Loader: &nexosjs.LoaderPolicy{
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"type": "object"},
						ResponseSchema: map[string]any{"type": "object"},
						CacheMode:      "private",
						CacheTags:      []string{"counter"},
					},
					Actions: map[string]nexosjs.ActionPolicy{
						"increment": {
							Guard:          "public",
							Ability:        "public",
							Schema:         map[string]any{"required": []string{"delta"}},
							ResponseSchema: map[string]any{"required": []string{"count"}},
							Invalidates:    []string{"counter"},
							Audit:          true,
						},
					},
				},
				{
					ID:         "guide",
					Path:       "/guides/:topic",
					RenderMode: nexosjs.RenderModeStatic,
				},
				{
					ID:         "telemetry.stream",
					Path:       "/stream",
					RenderMode: nexosjs.RenderModeStream,
				},
				{
					ID:         "workspace",
					Path:       "/workspace",
					RenderMode: nexosjs.RenderModeClient,
					ClientRoot: &nexosjs.ClientRootSpec{
						Module:     "virtual:workspace-client",
						ExportName: "mountClient",
					},
				},
			},
			Protocols: []nexosjs.ProtocolContractSpec{
				{
					ID:       "counter.snapshot",
					Protocol: "httpRead",
					Method:   http.MethodGet,
					Path:     "/api/counter",
					Guard:    "public",
					Ability:  "public",
				},
				{
					ID:       "reference.echo",
					Protocol: "tcp",
					Guard:    "public",
					Ability:  "public",
				},
				{
					ID:              "reference.telemetry",
					Protocol:        "udp",
					Guard:           "public",
					Ability:         "public",
					ReliableOrdered: true,
				},
			},
		},
	})

	if _, err := coord.Build(); err != nil {
		return nil, err
	}

	manifest, err := nexosjs.LoadProductionManifest(nexosjs.ProductionBootOptions{
		OutputDir:       outputDir,
		SourceDiscovery: false,
		Watchers:        false,
	})
	if err != nil {
		return nil, err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:         manifest,
		SensitiveStrings: []string{"STANDALONE_DB_PRIVATE_CANARY_KEY"},
		ManagementToken:  "showcase-mgmt-token",
	})
	if err != nil {
		return nil, err
	}

	srv.BindRoute("counter", nexosjs.RouteRuntimeBinding{
		Layouts: []nexosjs.LayoutRuntimeBinding{
			{
				ID: "shell",
				Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
					return map[string]any{"suite": "RawGo Native NexosJS"}, nil
				},
				Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
					suite, _ := ctx.LoaderData["suite"].(string)
					return fmt.Sprintf(`<div class="nexos-shell" data-suite="%s">%s</div>`, nexosjs.EscapeAttribute(suite), childHTML), nil
				},
			},
		},
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{"count": app.Count.Load()}, nil
		},
		Head: func(ctx *nexosjs.RenderContext) (nexosjs.HeadContribution, error) {
			return nexosjs.HeadContribution{
				Title:     fmt.Sprintf("Counter: %v", ctx.LoaderData["count"]),
				Canonical: "/",
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(`<div data-nexos-island="counter-island">Count: %v</div>`, ctx.LoaderData["count"]), nil
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"increment": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				var delta int64 = 1
				switch v := ctx.Body["delta"].(type) {
				case float64:
					delta = int64(v)
				case json.Number:
					d, _ := v.Int64()
					delta = d
				}
				next := app.Count.Add(delta)
				return map[string]any{"count": next}, nil
			},
		},
	})

	srv.BindRoute("guide", nexosjs.RouteRuntimeBinding{
		StaticPaths: func() ([]string, error) {
			return []string{"/guides/rendering", "/guides/recovery"}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(`<article data-topic="%s">Guide: %s</article>`, nexosjs.EscapeAttribute(ctx.Params["topic"]), nexosjs.EscapeHTML(ctx.Params["topic"])), nil
		},
	})

	srv.BindRoute("telemetry.stream", nexosjs.RouteRuntimeBinding{
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return `<div id="stream-root">Streaming...</div>`, nil
		},
		StreamProducer: func(ctx *nexosjs.RenderContext, emit func(chunk nexosjs.StreamChunk) error) error {
			if err := emit(nexosjs.StreamChunk{ID: "s1", HTML: `<p>Batch 1</p>`}); err != nil {
				return err
			}
			return emit(nexosjs.StreamChunk{ID: "s2", HTML: `<p>Batch 2</p>`})
		},
	})

	srv.BindRoute("workspace", nexosjs.RouteRuntimeBinding{})

	app.Server = srv
	return app, nil
}

// RewindToSnapshot simulates an operational snapshot restore to restoredCount and advances the R1.49 recovery epoch.
func (a *ShowcaseApp) RewindToSnapshot(restoredCount int64, newEpoch string) (nexosjs.RecoveryGeneration, int, error) {
	a.Count.Store(restoredCount)
	return a.Server.Recovery().AdvanceEpoch(newEpoch, "", "operational-snapshot-restore")
}

func main() {
	tmpDir, err := os.MkdirTemp("", "nexos-showcase-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	app, err := NewShowcaseApp(tmpDir)
	if err != nil {
		panic(err)
	}
	summary, _ := app.Server.Studio().Inspect("overview")
	raw, _ := nexosjs.StableJSON(summary)
	fmt.Println(raw)
}
