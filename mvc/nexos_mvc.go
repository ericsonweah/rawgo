package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func (a *App) configureNexosIntegration(secretBytes []byte) error {
	appName := a.Config.String("APP_NAME", "rawgo-mvc-app")
	compiler := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:             appName,
		Profile:          a.Config.String("APP_ENV", "production"),
		PublicConfig:     map[string]any{"appName": appName, "framework": "RawGo MVC + NexosJS"},
		SensitiveStrings: []string{string(secretBytes)},
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "nexos.home",
				Path:       "/_nexos/app",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "mvc-status-island",
						Module:     "/_frontend/nexos/index.js",
						ExportName: "mount",
						Policy:     nexosjs.HydrationImmediate,
						Props:      map[string]any{"app": appName},
					},
				},
				Loader: &nexosjs.LoaderPolicy{
					Guard:          "public",
					Ability:        "public",
					Schema:         map[string]any{"type": "object"},
					ResponseSchema: map[string]any{"type": "object"},
					CacheMode:      "private",
					CacheTags:      []string{"nexos:mvc"},
				},
				Actions: map[string]nexosjs.ActionPolicy{
					"ping": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{"message"}},
						ResponseSchema: map[string]any{"required": []string{"ack"}},
						Invalidates:    []string{"nexos:mvc"},
						Audit:          true,
					},
				},
			},
			{
				ID:         "nexos.static",
				Path:       "/_nexos/static",
				RenderMode: nexosjs.RenderModeStatic,
			},
			{
				ID:         "nexos.stream",
				Path:       "/_nexos/stream",
				RenderMode: nexosjs.RenderModeStream,
			},
			{
				ID:         "nexos.client",
				Path:       "/_nexos/client",
				RenderMode: nexosjs.RenderModeClient,
				ClientRoot: &nexosjs.ClientRootSpec{
					Module:     "/_frontend/nexos/index.js",
					ExportName: "mountClient",
				},
			},
		},
		Protocols: []nexosjs.ProtocolContractSpec{
			{
				ID:       "mvc.status.read",
				Protocol: "httpRead",
				Method:   http.MethodGet,
				Path:     "/_nexos/api/status",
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
	})

	plan, err := compiler.Compile()
	if err != nil {
		return err
	}

	mgmtToken := a.Config.String("NEXOS_MANAGEMENT_TOKEN", "rawgo-nexos-mgmt")
	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:         &plan.Manifest,
		SensitiveStrings: []string{string(secretBytes)},
		CSRFSecret:       secretBytes,
		ManagementToken:  mgmtToken,
		ManagementBase:   "/_nexos/management",
		ExposeHealth:     true,
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			if p, ok := security.PrincipalFromContext(r.Context()); ok && p != nil {
				guards := map[string]bool{"public": true, "session": true}
				abilities := map[string]bool{"public": true}
				for _, role := range p.Roles {
					guards[role] = true
					abilities[role] = true
					if role == "admin" {
						abilities["*"] = true
					}
				}
				return &nexosjs.Principal{
					ID:        p.ID,
					TenantID:  "default",
					Guards:    guards,
					Abilities: abilities,
				}
			}
			return &nexosjs.Principal{
				ID:        "anonymous",
				TenantID:  "default",
				Guards:    map[string]bool{"public": true},
				Abilities: map[string]bool{"public": true},
			}
		},
		CacheInvalidator: func(tags ...string) error {
			if a.Cache != nil {
				for _, t := range tags {
					_ = a.Cache.Delete(context.Background(), t)
				}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}

	srv.BindRoute("nexos.home", nexosjs.RouteRuntimeBinding{
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"app":     appName,
				"epoch":   srv.Recovery().Current().Epoch,
				"buildId": srv.Manifest().BuildID(),
			}, nil
		},
		Head: func(ctx *nexosjs.RenderContext) (nexosjs.HeadContribution, error) {
			return nexosjs.HeadContribution{
				Title:       appName + " — NexosJS",
				Description: "RawGo MVC + NexosJS Integrated Runtime",
				Canonical:   "/_nexos/app",
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<section data-nexos-mvc="true"><h1>%s</h1><div data-nexos-island="mvc-status-island">Epoch: %s</div></section>`,
				nexosjs.EscapeHTML(appName),
				nexosjs.EscapeHTML(ctx.Generation.Epoch),
			), nil
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"ping": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				msg, _ := ctx.Body["message"].(string)
				return map[string]any{
					"ack":   "pong:" + msg,
					"epoch": ctx.Generation.Epoch,
				}, nil
			},
		},
	})

	srv.BindRoute("nexos.static", nexosjs.RouteRuntimeBinding{
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return `<article data-nexos-static="true">Static SSG Route</article>`, nil
		},
	})

	srv.BindRoute("nexos.stream", nexosjs.RouteRuntimeBinding{
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return `<div id="mvc-stream-shell">Stream Shell</div>`, nil
		},
		StreamProducer: func(ctx *nexosjs.RenderContext, emit func(chunk nexosjs.StreamChunk) error) error {
			return emit(nexosjs.StreamChunk{ID: "chunk-1", HTML: `<span>Streamed Chunk 1</span>`})
		},
	})

	srv.BindRoute("nexos.client", nexosjs.RouteRuntimeBinding{})

	a.Nexos = srv

	if a.Health != nil {
		a.Health.Register("nexosjs", func(ctx context.Context) error {
			r := srv.Studio().Readiness()
			if ok, _ := r["ok"].(bool); !ok {
				return fmt.Errorf("nexosjs readiness failed")
			}
			return nil
		})
	}

	// Register HTTP routes on MVC Router delegating to a.Nexos
	if a.Router != nil {
		a.Router.Handle(http.MethodGet, "/_nexos/app", a.Nexos).Name("nexos.app")
		a.Router.Handle(http.MethodGet, "/_nexos/static", a.Nexos).Name("nexos.static")
		a.Router.Handle(http.MethodGet, "/_nexos/stream", a.Nexos).Name("nexos.stream")
		a.Router.Handle(http.MethodGet, "/_nexos/client", a.Nexos).Name("nexos.client")
		a.Router.Handle(http.MethodGet, "/_nexos/studio", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			area := strings.TrimSpace(r.URL.Query().Get("area"))
			if area == "" {
				area = "overview"
			}
			snap, err := a.Nexos.Studio().Inspect(area)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if err != nil {
				w.WriteHeader(nexosjs.ErrorStatus(err, http.StatusNotFound))
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(snap)
		})).Name("nexos.studio")
	}

	// Register reusable MVC Operations
	a.RegisterOperation("nexos.studio.summary", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		area, _ := input["area"].(string)
		if area == "" {
			area = "overview"
		}
		return app.Nexos.Studio().Inspect(area)
	})

	a.RegisterOperation("nexos.render", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		pathname, _ := input["path"].(string)
		if pathname == "" {
			pathname = "/_nexos/app"
		}
		return app.Nexos.Renderer().RenderRoute(ctx, pathname, map[string]string{}, nil, "mvc-op-nonce")
	})

	a.RegisterOperation("nexos.recovery.advance", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		epoch, _ := input["epoch"].(string)
		reason, _ := input["reason"].(string)
		if epoch == "" {
			epoch = "r1-49-next"
		}
		gen, retired, err := app.Nexos.Recovery().AdvanceEpoch(epoch, "", reason)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"generation":   gen,
			"retiredCount": retired,
		}, nil
	})

	a.RegisterOperation("nexos.release.evaluate", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		gate, ledger := app.Nexos.ReleaseGate()
		return gate.Evaluate(app.Nexos.Manifest().BuildID(), ledger, nil), nil
	})

	return nil
}
