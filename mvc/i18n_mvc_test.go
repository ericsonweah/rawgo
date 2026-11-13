package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/i18n"
)

func TestMVCI18nIntegration_Negotiation_Operations_AndBrowserBundle(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer app.Shutdown(context.Background())

	_ = app.I18n.SetMessages("en-US", map[string]string{
		"incidents.summary": "{count, plural, =0 {No active incidents} one {# active incident} other {# active incidents}}",
	})
	_ = app.I18n.SetMessages("ar-EG", map[string]string{
		"incidents.summary": "{count, plural, zero {لا توجد حوادث} one {حادث واحد نشط} two {حادثان نشطان} few {# حوادث نشطة} many {# حادثا نشطا} other {# حادث نشط}}",
	})

	app.MountI18nRoutes("/api/i18n")

	// 1. Verify reusable operation `i18n.translate`
	res, err := app.ExecuteOperation(context.Background(), "i18n.translate", map[string]any{
		"locale":      "ar-EG",
		"key":         "incidents.summary",
		"args":        map[string]any{"count": 2},
		"escape_html": true,
	})
	if err != nil {
		t.Fatalf("i18n.translate failed: %v", err)
	}
	resMap := res.(map[string]any)
	if resMap["direction"] != i18n.DirectionRTL || !strings.Contains(resMap["text"].(string), "حادثان") {
		t.Fatalf("unexpected translation result: %+v", resMap)
	}

	// 2. Verify HTTP `/api/i18n/catalog` with Accept-Language negotiation
	req := httptest.NewRequest(http.MethodGet, "/api/i18n/catalog", nil)
	req.Header.Set("Accept-Language", "ar-EG;q=0.9, en-US;q=0.8")
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var bundle i18n.BrowserBundle
	if err := json.Unmarshal(rec.Body.Bytes(), &bundle); err != nil {
		t.Fatalf("unmarshal bundle failed: %v", err)
	}
	if bundle.Locale != "ar-EG" || bundle.Direction != i18n.DirectionRTL || len(bundle.SHA256) != 64 {
		t.Fatalf("unexpected browser bundle: %+v", bundle)
	}
}
