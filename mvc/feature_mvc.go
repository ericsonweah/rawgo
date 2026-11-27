package mvc

import (
	"context"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/feature"
)

func registerFeatureTemplateFuncs(funcs template.FuncMap, appRef **App) {
	funcs["featureEnabled"] = func(flagKey, subjectKey string) bool {
		if appRef == nil || *appRef == nil || (*appRef).Features == nil {
			return false
		}
		return (*appRef).Features.Evaluate(flagKey, feature.EvalContext{SubjectKey: subjectKey}).Enabled
	}
	funcs["featureVariant"] = func(flagKey, subjectKey string) string {
		if appRef == nil || *appRef == nil || (*appRef).Features == nil {
			return ""
		}
		return (*appRef).Features.Evaluate(flagKey, feature.EvalContext{SubjectKey: subjectKey}).Variant
	}
	funcs["featureBootstrapScript"] = func(subjectKey string) template.HTML {
		if appRef == nil || *appRef == nil || (*appRef).Features == nil {
			return ""
		}
		boot := (*appRef).Features.ExportClientBootstrap(feature.EvalContext{SubjectKey: subjectKey})
		raw, err := json.Marshal(boot)
		if err != nil {
			return ""
		}
		safe := strings.ReplaceAll(string(raw), "<", `\u003c`)
		return template.HTML(`<script id="rawgo-feature-bootstrap" type="application/json">` + safe + `</script>`)
	}
}

func (app *App) configureFeatureIntegration(persistent bool) error {
	cfgPersist, _ := app.Config.Bool("FEATURE_PERSISTENT", false)
	useDisk := (persistent || cfgPersist) && strings.TrimSpace(app.DataDir) != ""

	var eng *feature.Engine
	if useDisk {
		var err error
		eng, err = feature.Open(filepath.Join(app.DataDir, "feature_flags"))
		if err != nil {
			return err
		}
	} else {
		eng = feature.NewMemory()
	}
	app.Features = eng

	app.RegisterOperation("feature.upsert", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var fl feature.Flag
		if err := json.Unmarshal(raw, &fl); err != nil {
			return nil, err
		}
		if err := a.Features.Upsert(fl); err != nil {
			return nil, err
		}
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_feature_upserts_total").Inc()
		}
		return fl, nil
	})

	app.RegisterOperation("feature.evaluate", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		flagKey, _ := input["flag_key"].(string)
		subjectKey, _ := input["subject_key"].(string)
		attrs := make(map[string]string)
		switch m := input["attributes"].(type) {
		case map[string]string:
			attrs = m
		case map[string]any:
			for k, v := range m {
				if s, ok := v.(string); ok {
					attrs[k] = s
				}
			}
		}
		res := a.Features.Evaluate(flagKey, feature.EvalContext{
			SubjectKey: subjectKey,
			Attributes: attrs,
		})
		if a.Metrics != nil {
			a.Metrics.Counter("rawgo_feature_evaluations_total").Inc()
		}
		return res, nil
	})

	return nil
}

// RequireFeature returns an HTTP middleware that gates access behind an enabled feature flag.
func (app *App) RequireFeature(flagKey string, subjectExtractor func(*http.Request) feature.EvalContext) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if app.Features == nil {
				http.Error(w, "feature flag not enabled", http.StatusNotFound)
				return
			}
			var evalCtx feature.EvalContext
			if subjectExtractor != nil {
				evalCtx = subjectExtractor(r)
			} else {
				evalCtx = feature.EvalContext{
					SubjectKey: r.URL.Query().Get("subject"),
					Attributes: map[string]string{
						"plan": r.Header.Get("X-Tenant-Plan"),
					},
				}
			}
			res := app.Features.Evaluate(flagKey, evalCtx)
			if !res.Enabled {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":    "feature_disabled",
					"flag_key": flagKey,
					"reason":   res.Reason,
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// MountFeatureRoutes mounts `/api/features/bootstrap` and `/api/features/flags` onto app.Router.
func (app *App) MountFeatureRoutes(prefix string) {
	if app.Router == nil || app.Features == nil {
		return
	}
	clean := strings.TrimRight(strings.TrimSpace(prefix), "/")
	if clean == "" {
		clean = "/api/features"
	}

	app.Router.Get(clean+"/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		subject := strings.TrimSpace(r.URL.Query().Get("subject"))
		boot := app.Features.ExportClientBootstrap(feature.EvalContext{
			SubjectKey: subject,
			Attributes: map[string]string{
				"plan": r.URL.Query().Get("plan"),
			},
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(boot)
	})

	app.Router.Post(clean+"/flags", func(w http.ResponseWriter, r *http.Request) {
		var fl feature.Flag
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&fl); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		if err := app.Features.Upsert(fl); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(fl)
	})
}
