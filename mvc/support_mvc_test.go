package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/support"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func TestMVCSupportIntegrationOperationsTemplatesPaginationAndPipeline(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGo Support MVC Test",
		"APP_SECRET": "mvc-support-integration-secret-key-32b",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	// 1. Verify reusable MVC operation "support.transform_text"
	res, err := app.ExecuteOperation(ctx, "support.transform_text", map[string]any{
		"text": "HTTPGatewayService v2",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(support.transform_text): %v", err)
	}
	tMap := res.(map[string]any)
	if tMap["snake"] != "http_gateway_service_v2" || tMap["kebab"] != "http-gateway-service-v2" || tMap["slug"] != "httpgatewayservice-v2" {
		t.Fatalf("unexpected transform_text result: %+v", tMap)
	}

	// 2. Verify reusable MVC operations "support.flatten_map" and "support.unflatten_map"
	flatRes, err := app.ExecuteOperation(ctx, "support.flatten_map", map[string]any{
		"data": map[string]any{
			"service": map[string]any{"port": 8080},
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(support.flatten_map): %v", err)
	}
	flatMap := flatRes.(map[string]any)
	if flatMap["service.port"] != 8080 {
		t.Fatalf("expected service.port=8080, got %+v", flatMap)
	}

	// 3. Verify built-in rawgo-support template functions in app.Views
	err = app.Views.RegisterPage("support_demo", `<div data-slug="{{slugify .Data.Name}}" data-size="{{human_bytes .Data.Bytes}}" data-mask="{{mask_sensitive .Data.Token 3 3}}"></div>`)
	if err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}
	recView := httptest.NewRecorder()
	reqView := httptest.NewRequest(http.MethodGet, "/demo", nil)
	err = app.Views.Render(recView, reqView, http.StatusOK, "support_demo", view.PageData{
		Title: "Support Demo",
		Data: map[string]any{
			"Name":  "RawGo Support 2.0",
			"Bytes": int64(1048576),
			"Token": "rk_live_123456",
		},
	})
	if err != nil {
		t.Fatalf("Views.Render: %v", err)
	}
	htmlOut := recView.Body.String()
	if !strings.Contains(htmlOut, `data-slug="rawgo-support-2-0"`) || !strings.Contains(htmlOut, `data-size="1.00 MiB"`) {
		t.Fatalf("unexpected rendered view HTML: %s", htmlOut)
	}

	// 4. Verify PaginateSliceMVC, DeduplicateWork, and ExecuteSupportPipeline in an HTTP route
	pipeline := support.NewPipeline[string]().
		Pipe("trim", func(ctx context.Context, s string) (string, error) {
			return strings.TrimSpace(s), nil
		}).
		Pipe("snake", func(ctx context.Context, s string) (string, error) {
			return support.SnakeCase(s), nil
		})

	app.Router.Get("/api/items", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		val, err, _ := app.DeduplicateWork(r.Context(), "items-list", func(ctx context.Context) (any, error) {
			rawItems := []string{"  FirstItem ", "SecondItem", "ThirdItem"}
			out := make([]string, len(rawItems))
			for i, item := range rawItems {
				norm, err := mvc.ExecuteSupportPipeline(ctx, app, pipeline, item)
				if err != nil {
					return nil, err
				}
				out[i] = norm
			}
			return out, nil
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		page := mvc.PaginateSliceMVC(app, val.([]string), r, 2)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(page)
	}))

	reqItems := httptest.NewRequest(http.MethodGet, "/api/items?page=1&per_page=2", nil)
	recItems := httptest.NewRecorder()
	app.ServeHTTP(recItems, reqItems)
	if recItems.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", recItems.Code, recItems.Body.String())
	}
	var pageOut support.Page[string]
	if err := json.Unmarshal(recItems.Body.Bytes(), &pageOut); err != nil {
		t.Fatalf("failed to decode page response: %v", err)
	}
	if len(pageOut.Items) != 2 || pageOut.Items[0] != "first_item" || !pageOut.HasNext {
		t.Fatalf("unexpected pageOut: %+v", pageOut)
	}
	if app.Metrics.Counter("rawgo_support_singleflight_calls_total").Value() != 1 {
		t.Fatalf("expected rawgo_support_singleflight_calls_total=1")
	}
	if app.Metrics.Counter("rawgo_support_pipeline_executions_total").Value() != 3 {
		t.Fatalf("expected rawgo_support_pipeline_executions_total=3")
	}
}
