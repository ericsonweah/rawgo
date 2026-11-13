package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/helpers"
	"github.com/ericsonweah/rawgo/primitives/view"
)

func TestMVCHelpersIntegrationOperationsTemplatesAndSafePaths(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGo Helpers MVC Test",
		"APP_SECRET": "mvc-helpers-integration-secret-key-32b",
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

	// 1. Verify reusable operation "helpers.summarize_numbers"
	res, err := app.ExecuteOperation(ctx, "helpers.summarize_numbers", map[string]any{
		"values": []float64{5, 15, 25, 35, 45},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(helpers.summarize_numbers): %v", err)
	}
	stats := res.(helpers.StatsSummary)
	if stats.Mean != 25 || stats.Median != 25 || stats.Count != 5 {
		t.Fatalf("unexpected StatsSummary: %+v", stats)
	}

	// 2. Verify SafeDataPath rejects traversal and allows contained path
	if _, err := app.SafeDataPath("../../etc/shadow"); !errors.Is(err, helpers.ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal, got %v", err)
	}
	validPath, err := app.SafeDataPath("exports", "report.csv")
	if err != nil || !strings.HasSuffix(validPath, "exports/report.csv") {
		t.Fatalf("SafeDataPath = %q, err=%v", validPath, err)
	}

	// 3. Verify "helpers.normalize_url" operation
	urlRes, err := app.ExecuteOperation(ctx, "helpers.normalize_url", map[string]any{
		"url": "HTTPS://API.EXAMPLE.COM:443/v1/hooks?token=secret123&a=1",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(helpers.normalize_url): %v", err)
	}
	urlMap := urlRes.(map[string]any)
	redacted := urlMap["redacted"].(string)
	if strings.Contains(redacted, "secret123") || !strings.HasPrefix(redacted, "https://api.example.com/v1/hooks?") {
		t.Fatalf("unexpected redacted URL: %s", redacted)
	}

	// 4. Verify rawgo-helpers template functions in app.Views
	err = app.Views.RegisterPage("helpers_demo", `<span data-num="{{format_thousands .Data.Count}}" data-pct="{{format_percentage .Data.Ratio 1}}" data-email="{{mask_email .Data.Email}}"></span>`)
	if err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/helpers-demo", nil)
	err = app.Views.Render(rec, req, http.StatusOK, "helpers_demo", view.PageData{
		Title: "Helpers Demo",
		Data: map[string]any{
			"Count": int64(9876543),
			"Ratio": 0.942,
			"Email": "grace.hopper@navy.mil",
		},
	})
	if err != nil {
		t.Fatalf("Views.Render: %v", err)
	}
	htmlOut := rec.Body.String()
	if !strings.Contains(htmlOut, `data-num="9,876,543"`) || !strings.Contains(htmlOut, `data-pct="94.2%"`) || !strings.Contains(htmlOut, `data-email="g***r@navy.mil"`) {
		t.Fatalf("unexpected rendered HTML: %s", htmlOut)
	}
}
