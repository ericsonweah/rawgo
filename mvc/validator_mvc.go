package mvc

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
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

	// Register reusable MVC operation for exporting isomorphic validation schemas to browser clients / Live forms
	app.RegisterOperation("validation.export_schema", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var schema *validation.IsomorphicSchema
		if sample, ok := input["struct"]; ok && sample != nil {
			s, err := a.ExportStructValidationSchema(sample)
			if err != nil {
				return nil, err
			}
			schema = s
		} else {
			ms := validation.NewMapSchema(a.ValidatorEngine)
			if rulesMap, ok := input["rules"].(map[string]string); ok {
				for field, tag := range rulesMap {
					if err := ms.Field(field, field, tag); err != nil {
						return nil, err
					}
				}
			}
			if g, ok := input["at_least_one"].([]string); ok && len(g) > 0 {
				ms.RequireAtLeastOne(g...)
			}
			if g, ok := input["exactly_one"].([]string); ok && len(g) > 0 {
				ms.RequireExactlyOne(g...)
			}
			if g, ok := input["mutually_exclusive"].([]string); ok && len(g) > 0 {
				ms.MutuallyExclusive(g...)
			}
			schema = a.ExportMapValidationSchema(ms)
		}
		if name, ok := input["name"].(string); ok && strings.TrimSpace(name) != "" {
			schema.WithName(name)
		}
		if action, ok := input["submit_action"].(string); ok && strings.TrimSpace(action) != "" {
			schema.WithSubmitAction(action)
		}
		if initVals, ok := input["initial"].(map[string]any); ok {
			schema.WithInitial(initVals)
		}
		return schema, nil
	})

	return nil
}

// ExportStructValidationSchema exports a struct or pointer to a struct into a portable IsomorphicSchema
// using app.ValidatorEngine, suitable for SchemaValidator.js and LiveFormController.js.
func (app *App) ExportStructValidationSchema(sampleOrType any) (*validation.IsomorphicSchema, error) {
	eng := app.ValidatorEngine
	if eng == nil {
		eng = validation.DefaultEngine()
	}
	return eng.ExportStructSchema(sampleOrType)
}

// ExportMapValidationSchema exports a compiled MapSchema into a portable IsomorphicSchema.
func (app *App) ExportMapValidationSchema(ms *validation.MapSchema) *validation.IsomorphicSchema {
	if ms == nil {
		return &validation.IsomorphicSchema{
			Rules:  map[string][]string{},
			Labels: map[string]string{},
		}
	}
	return ms.ExportIsomorphicSchema()
}

func resolveTemplateIsomorphicSchema(appRef **App, v any) (*validation.IsomorphicSchema, error) {
	if v == nil {
		return &validation.IsomorphicSchema{
			Rules:  map[string][]string{},
			Labels: map[string]string{},
		}, nil
	}
	switch s := v.(type) {
	case *validation.IsomorphicSchema:
		return s, nil
	case validation.IsomorphicSchema:
		cp := s
		return &cp, nil
	case *validation.MapSchema:
		return s.ExportIsomorphicSchema(), nil
	default:
		if appRef != nil && *appRef != nil {
			return (*appRef).ExportStructValidationSchema(v)
		}
		return validation.ExportStructSchema(v)
	}
}

func registerValidationTemplateFuncs(funcs template.FuncMap, appRef **App) {
	if funcs == nil {
		return
	}
	funcs["validationSchemaJSON"] = func(schemaOrStruct any) (template.JS, error) {
		schema, err := resolveTemplateIsomorphicSchema(appRef, schemaOrStruct)
		if err != nil {
			return "", err
		}
		raw, err := schema.JSON()
		if err != nil {
			return "", err
		}
		return template.JS(raw), nil
	}
	funcs["validationLiveFormsAttr"] = func(formName string, schemaOrStruct any) (string, error) {
		schema, err := resolveTemplateIsomorphicSchema(appRef, schemaOrStruct)
		if err != nil {
			return "", err
		}
		return schema.LiveFormsAttributeJSON(formName)
	}
	funcs["validationInputAttrs"] = func(schemaOrStruct any, field string) (template.HTMLAttr, error) {
		schema, err := resolveTemplateIsomorphicSchema(appRef, schemaOrStruct)
		if err != nil {
			return "", err
		}
		return template.HTMLAttr(schema.HTMLAttributesString(field)), nil
	}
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
