package mvc

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"rawgo.local/primitives/store"
	"rawgo.local/primitives/validation"
)

func (app *App) configureValidatorIntegration() error {
	locale := app.Config.String("APP_LOCALE", "en")
	eng := validation.NewEngine(validation.EngineOptions{
		TagName:          "validate",
		LabelTag:         "label",
		UseJSONFieldPath: true,
		MaxDepth:         32,
		Locale:           locale,
	})

	// Register a context-aware store uniqueness rule ("unique_store=table.column")
	// that checks app.DB only after local deterministic rules pass.
	if err := eng.RegisterContextRule("unique_store", func(ctx context.Context, val any, param string) (bool, error) {
		if app.DB == nil {
			return true, nil
		}
		table, col, ok := strings.Cut(strings.TrimSpace(param), ".")
		if !ok || table == "" || col == "" {
			return true, nil
		}
		targetStr := fmt.Sprintf("%v", val)
		isUnique := true
		_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			rows, err := tx.Find(table, func(rec store.Record) bool {
				return fmt.Sprintf("%v", rec[col]) == targetStr
			}, nil, 1)
			if err == nil && len(rows) > 0 {
				isUnique = false
			}
			return nil
		})
		return isUnique, nil
	}); err != nil {
		return err
	}

	app.ValidatorEngine = eng

	// Register reusable MVC operation for dynamic map validation across HTTP, CLI, and background jobs
	app.RegisterOperation("validation.validate_map", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		ms := validation.NewMapSchema(a.ValidatorEngine)
		if rulesMap, ok := input["rules"].(map[string]string); ok {
			for field, tag := range rulesMap {
				if err := ms.Field(field, field, tag); err != nil {
					return nil, err
				}
			}
		}
		data, _ := input["data"].(map[string]any)
		return ms.ValidateMap(ctx, data)
	})

	return nil
}

// ValidateStruct validates a struct or pointer to a struct using app.ValidatorEngine
// and records validation telemetry counters on app.Metrics.
func (app *App) ValidateStruct(ctx context.Context, s any) (*validation.Result, error) {
	eng := app.ValidatorEngine
	if eng == nil {
		eng = validation.DefaultEngine()
	}
	app.Metrics.Counter("rawgo_validations_total").Inc()
	res, err := eng.ValidateContext(ctx, s)
	if err == nil && res != nil && res.HasErrors() {
		app.Metrics.Counter("rawgo_validation_failures_total").Inc()
	}
	return res, err
}

// ValidatePartial validates only the specified fields of a struct using app.ValidatorEngine.
func (app *App) ValidatePartial(ctx context.Context, s any, onlyFields ...string) (*validation.Result, error) {
	eng := app.ValidatorEngine
	if eng == nil {
		eng = validation.DefaultEngine()
	}
	app.Metrics.Counter("rawgo_validations_total").Inc()
	res, err := eng.ValidateStructPartial(ctx, s, onlyFields...)
	if err == nil && res != nil && res.HasErrors() {
		app.Metrics.Counter("rawgo_validation_failures_total").Inc()
	}
	return res, err
}

// BindAndValidateJSON decodes a JSON HTTP request into T, validates it with app.ValidatorEngine,
// and writes a 422 Unprocessable Entity JSON error response if validation fails.
func BindAndValidateJSON[T any](app *App, w http.ResponseWriter, r *http.Request) (T, *validation.Result, bool) {
	var eng *validation.Engine
	if app != nil {
		eng = app.ValidatorEngine
		app.Metrics.Counter("rawgo_validations_total").Inc()
	}
	payload, res, err := validation.DecodeAndValidateJSON[T](r, eng, 1024*1024)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return payload, nil, false
	}
	if res != nil && res.HasErrors() {
		if app != nil {
			app.Metrics.Counter("rawgo_validation_failures_total").Inc()
		}
		validation.WriteValidationErrorJSON(w, http.StatusUnprocessableEntity, res)
		return payload, res, false
	}
	return payload, res, true
}
