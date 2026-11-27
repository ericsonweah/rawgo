package mvc

import (
	"context"
	"fmt"
	"html/template"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/support"
)

func registerSupportTemplateFuncs(funcs template.FuncMap) {
	if funcs == nil {
		return
	}
	funcs["slugify"] = support.Slugify
	funcs["snake_case"] = support.SnakeCase
	funcs["screaming_snake_case"] = support.ScreamingSnakeCase
	funcs["kebab_case"] = support.KebabCase
	funcs["camel_case"] = support.CamelCase
	funcs["pascal_case"] = support.PascalCase
	funcs["human_bytes"] = support.HumanBytes
	funcs["mask_sensitive"] = support.MaskSensitive
	funcs["truncate_runes"] = support.TruncateRunes
}

func (app *App) configureSupportIntegration() {
	app.SupportSingleflight = &support.Group[string, any]{}

	app.RegisterOperation("support.transform_text", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw := fmt.Sprintf("%v", input["text"])
		return map[string]any{
			"words":           support.SplitWords(raw),
			"snake":           support.SnakeCase(raw),
			"screaming_snake": support.ScreamingSnakeCase(raw),
			"kebab":           support.KebabCase(raw),
			"camel":           support.CamelCase(raw),
			"pascal":          support.PascalCase(raw),
			"slug":            support.Slugify(raw),
		}, nil
	})

	app.RegisterOperation("support.flatten_map", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		data, _ := input["data"].(map[string]any)
		return support.FlattenMap(data)
	})

	app.RegisterOperation("support.unflatten_map", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		data, _ := input["data"].(map[string]any)
		return support.UnflattenMap(data)
	})
}

// DeduplicateWork coalesces concurrent identical operations keyed by key using
// the application's rawgo-support singleflight group and records telemetry counters.
func (app *App) DeduplicateWork(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error, bool) {
	if app.SupportSingleflight == nil {
		app.SupportSingleflight = &support.Group[string, any]{}
	}
	app.Metrics.Counter("rawgo_support_singleflight_calls_total").Inc()
	val, err, shared := app.SupportSingleflight.Do(ctx, key, fn)
	if shared {
		app.Metrics.Counter("rawgo_support_singleflight_shared_total").Inc()
	}
	return val, err, shared
}

// PaginateSliceMVC paginates an in-memory slice in an MVC HTTP controller using
// "page" and "per_page" query parameters parsed via rawgo-support's CoerceInt64
// and PaginateSlice.
func PaginateSliceMVC[T any](app *App, items []T, r *http.Request, defaultPerPage int) support.Page[T] {
	if defaultPerPage <= 0 {
		defaultPerPage = 20
	}
	page := 1
	perPage := defaultPerPage
	if r != nil && r.URL != nil {
		if p, err := support.CoerceInt64(r.URL.Query().Get("page")); err == nil && p > 0 {
			page = int(p)
		}
		if pp, err := support.CoerceInt64(r.URL.Query().Get("per_page")); err == nil && pp > 0 {
			perPage = int(pp)
		}
	}
	if app != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_support_slice_paginations_total").Inc()
	}
	return support.PaginateSlice(items, page, perPage)
}

// ExecuteSupportPipeline executes a rawgo-support Pipeline[T] within an MVC application
// and records execution and failure telemetry counters on app.Metrics.
func ExecuteSupportPipeline[T any](ctx context.Context, app *App, p *support.Pipeline[T], input T) (T, error) {
	if app != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_support_pipeline_executions_total").Inc()
	}
	out, err := p.Execute(ctx, input)
	if err != nil && app != nil && app.Metrics != nil {
		app.Metrics.Counter("rawgo_support_pipeline_failures_total").Inc()
	}
	return out, err
}
