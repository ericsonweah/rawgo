package mvc_test

import (
	"context"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/http"
)

type mvcOrderInput struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

func (in *mvcOrderInput) Normalize() {
	in.SKU = strings.ToUpper(strings.TrimSpace(in.SKU))
}

func (in *mvcOrderInput) Validate() error {
	if in.SKU == "" || in.Quantity <= 0 {
		return rawhttp.ProblemDetails{
			Status: http.StatusUnprocessableEntity,
			Title:  "Validation Failed",
			Detail: "sku and positive quantity are required",
		}
	}
	return nil
}

func TestMVCHTTPIntegration(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "HTTPMVCTest",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatal(err)
	}

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer app.Shutdown(ctx)

	if app.HTTPServer == nil {
		t.Fatalf("expected app.HTTPServer to be initialized")
	}

	corsMW, err := app.CORSMiddleware(rawhttp.CORSConfig{
		AllowedOrigins:   []string{"https://portal.rawgo.local"},
		AllowedMethods:   []string{"GET", "POST"},
		AllowCredentials: true,
	})
	if err != nil {
		t.Fatalf("CORSMiddleware: %v", err)
	}

	api := app.Router.Group("/api/orders", corsMW)
	api.Post("/create", func(w http.ResponseWriter, r *http.Request) {
		var in mvcOrderInput
		if err := app.BindJSON(w, r, &in); err != nil {
			_ = app.WriteHTTPError(w, r, err)
			return
		}
		_ = app.WriteJSON(w, http.StatusCreated, map[string]any{
			"sku":      in.SKU,
			"quantity": in.Quantity,
		})
	})

	api.Get("/export", func(w http.ResponseWriter, r *http.Request) {
		app.ServeDownload(w, r, "orders.csv", "text/csv; charset=utf-8", time.Now().UTC(), strings.NewReader("sku,qty\nRG-1,2\n"))
	})

	// 1. Test /api/http/protocols endpoint
	recProto := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.HTTPServer, recProto, httptest.NewRequest(http.MethodGet, "/api/http/protocols", nil))
	if recProto.Code != http.StatusOK || !strings.Contains(recProto.Body.String(), "HTTP/2") {
		t.Fatalf("unexpected /api/http/protocols response: %d %q", recProto.Code, recProto.Body.String())
	}

	// 2. Test strict BindJSON + Normalize + WriteJSON through app.HTTPServer
	reqOrder := httptest.NewRequest(http.MethodPost, "/api/orders/create", strings.NewReader(`{"sku":"  rg-pro-01 ","quantity":3}`))
	reqOrder.Header.Set("Origin", "https://portal.rawgo.local")
	// Add valid CSRF token or test via CSRF cookie/header
	getFormRec := httptest.NewRecorder()
	app.HTTPServer.ServeHTTP(getFormRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	for _, ck := range getFormRec.Result().Cookies() {
		reqOrder.AddCookie(ck)
		if ck.Name == "rawgo_csrf" {
			reqOrder.Header.Set("X-CSRF-Token", ck.Value)
		}
	}

	recOrder := httptest.NewRecorder()
	app.HTTPServer.ServeHTTP(recOrder, reqOrder)
	if recOrder.Code != http.StatusCreated || !strings.Contains(recOrder.Body.String(), `"sku":"RG-PRO-01"`) {
		t.Fatalf("unexpected /api/orders/create response: %d %q", recOrder.Code, recOrder.Body.String())
	}
	if recOrder.Header().Get("Access-Control-Allow-Origin") != "https://portal.rawgo.local" {
		t.Fatalf("expected CORS header on response, got %q", recOrder.Header().Get("Access-Control-Allow-Origin"))
	}

	// 3. Test /api/http/metrics snapshot
	recMetrics := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.HTTPServer, recMetrics, httptest.NewRequest(http.MethodGet, "/api/http/metrics", nil))
	if recMetrics.Code != http.StatusOK || !strings.Contains(recMetrics.Body.String(), `"total_requests"`) {
		t.Fatalf("unexpected /api/http/metrics response: %d %q", recMetrics.Code, recMetrics.Body.String())
	}
}
