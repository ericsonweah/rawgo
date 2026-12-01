package rawhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type recursiveCategoryNode struct {
	ID       string                  `json:"id" required:"true"`
	Label    string                  `json:"label" required:"true" minLength:"2" maxLength:"64"`
	Parent   *recursiveCategoryNode  `json:"parent,omitempty"`
	Children []recursiveCategoryNode `json:"children,omitempty" maxItems:"5"`
}

type createProductInput struct {
	TenantID string   `path:"tenant_id" format:"uuid" doc:"Tenant UUID"`
	Tags     []string `query:"tag" maxItems:"4" doc:"Filter/assign tags"`
	DryRun   bool     `query:"dry_run" default:"false"`
	Limit    int      `query:"limit" default:"25" min:"1" max:"100"`
	TraceID  string   `header:"X-Trace-Id" minLength:"4"`
	Session  string   `cookie:"sid"`
	Body     struct {
		SKU      string                `json:"sku" required:"true" pattern:"^[A-Z0-9-]+$" minLength:"3" maxLength:"32"`
		Price    float64               `json:"price" min:"0.01" max:"99999.99"`
		Tier     string                `json:"tier" enum:"free,pro,enterprise" default:"pro"`
		Contact  string                `json:"contact" format:"email"`
		Category recursiveCategoryNode `json:"category" required:"true"`
	}
}

func (in *createProductInput) Normalize() {
	in.TraceID = strings.TrimSpace(in.TraceID)
}

func (in *createProductInput) Validate() error {
	if in.Body.Tier == "enterprise" && in.Body.Price < 100 {
		return errors.New("enterprise tier requires price >= 100")
	}
	return nil
}

type createProductOutput struct {
	Location string `header:"Location" doc:"Canonical URI of created product"`
	Body     struct {
		ProductID string                `json:"product_id"`
		TenantID  string                `json:"tenant_id"`
		SKU       string                `json:"sku"`
		Tier      string                `json:"tier"`
		Limit     int                   `json:"limit"`
		Tags      []string              `json:"tags,omitempty"`
		Category  recursiveCategoryNode `json:"category"`
		CreatedAt time.Time             `json:"created_at"`
	}
}

type flatPatchInput struct {
	ID    string `path:"id" minLength:"3"`
	Title string `json:"title" required:"true" minLength:"2"`
}

func TestTypedContractsBindingValidationAndOpenAPI31(t *testing.T) {
	reg := NewContractRegistry(ContractConfig{
		Title:       "Catalog Contract API",
		Version:     "1.2.0",
		Description: "Zero-dependency typed contract suite",
		Servers:     []ServerEntry{{URL: "https://api.example.com", Description: "Production"}},
		SecuritySchemes: map[string]SecurityScheme{
			"bearerAuth": {Type: "http", Scheme: "bearer", BearerFormat: "JWT"},
		},
	})
	router := NewRouter()

	RegisterTyped(reg, router, OperationSpec{
		OperationID:   "createProduct",
		Method:        http.MethodPost,
		Pattern:       "/v1/tenants/{tenant_id}/products",
		Summary:       "Create a catalog product",
		Tags:          []string{"catalog"},
		SuccessStatus: http.StatusCreated,
		Security:      []map[string][]string{{"bearerAuth": {}}},
	}, func(_ context.Context, in createProductInput) (createProductOutput, error) {
		var out createProductOutput
		out.Location = "/v1/tenants/" + in.TenantID + "/products/" + in.Body.SKU
		out.Body.ProductID = "prd_" + in.Body.SKU
		out.Body.TenantID = in.TenantID
		out.Body.SKU = in.Body.SKU
		out.Body.Tier = in.Body.Tier
		out.Body.Limit = in.Limit
		out.Body.Tags = in.Tags
		out.Body.Category = in.Body.Category
		out.Body.CreatedAt = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		return out, nil
	})

	RegisterTyped(reg, router, OperationSpec{
		OperationID: "deleteProduct",
		Method:      http.MethodDelete,
		Pattern:     "/v1/tenants/{tenant_id}/products/{sku}",
		Summary:     "Delete product",
	}, func(_ context.Context, in struct {
		TenantID string `path:"tenant_id" format:"uuid"`
		SKU      string `path:"sku" minLength:"3"`
	}) (NoContentOutput, error) {
		if in.SKU == "MISSING" {
			return NoContentOutput{}, ProblemDetails{
				Status: http.StatusNotFound,
				Title:  "Not Found",
				Code:   "product_not_found",
				Detail: "Requested SKU does not exist.",
			}
		}
		return NoContentOutput{}, nil
	})

	// Flat struct anti-spoofing test: path param must win over any JSON field
	RegisterTyped(reg, router, OperationSpec{
		OperationID: "patchItem",
		Method:      http.MethodPatch,
		Pattern:     "/v1/items/{id}",
	}, func(_ context.Context, in flatPatchInput) (map[string]string, error) {
		return map[string]string{"id": in.ID, "title": in.Title}, nil
	})

	// 1. Valid 201 Created call with defaults, comma-separated slice query, header, cookie, and recursive struct
	validBody := `{
		"sku": "BOLT-900",
		"price": 149.50,
		"contact": "ops@example.com",
		"category": {
			"id": "cat-1",
			"label": "Hardware",
			"children": [{"id": "cat-2", "label": "Fasteners"}]
		}
	}`
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/tenants/550e8400-e29b-41d4-a716-446655440000/products?tag=metal,industrial",
		strings.NewReader(validBody),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Trace-Id", "  trc-9876  ")
	req.AddCookie(&http.Cookie{Name: "sid", Value: "sess-abc"})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/v1/tenants/550e8400-e29b-41d4-a716-446655440000/products/BOLT-900" {
		t.Fatalf("unexpected Location header: %q", loc)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode response JSON: %v", err)
	}
	if created["tier"] != "pro" || created["limit"] != float64(25) {
		t.Fatalf("defaults not applied: %+v", created)
	}

	// 2. Multi-field RFC 9457 422 validation error across path, query, header, and nested body
	badBody := `{
		"sku": "bad sku!",
		"price": 10.0,
		"tier": "enterprise",
		"contact": "not-an-email",
		"category": {"id": "c1", "label": "X"}
	}`
	reqBad := httptest.NewRequest(
		http.MethodPost,
		"/v1/tenants/invalid-uuid/products?limit=999",
		strings.NewReader(badBody),
	)
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.Header.Set("X-Trace-Id", "ab")
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 Unprocessable Entity, got %d: %s", recBad.Code, recBad.Body.String())
	}
	if ct := recBad.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("expected application/problem+json Content-Type, got %q", ct)
	}
	var prob ProblemDetails
	if err := json.Unmarshal(recBad.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal ProblemDetails: %v", err)
	}
	for _, expectedKey := range []string{
		"path.tenant_id",
		"query.limit",
		"header.X-Trace-Id",
		"body.sku",
		"body.contact",
		"body.category.label",
		"request",
	} {
		if len(prob.Errors[expectedKey]) == 0 {
			t.Errorf("expected validation error for %q, got map: %+v", expectedKey, prob.Errors)
		}
	}

	// 3. Unknown JSON field rejected with 400 Bad Request
	reqUnknown := httptest.NewRequest(
		http.MethodPost,
		"/v1/tenants/550e8400-e29b-41d4-a716-446655440000/products",
		strings.NewReader(`{"sku":"BOLT-1","price":5,"category":{"id":"1","label":"OK"},"rogue":true}`),
	)
	recUnknown := httptest.NewRecorder()
	router.ServeHTTP(recUnknown, reqUnknown)
	if recUnknown.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on unknown field, got %d", recUnknown.Code)
	}

	// 4. 204 NoContent and 404 ProblemDetails on DELETE
	reqDel := httptest.NewRequest(http.MethodDelete, "/v1/tenants/550e8400-e29b-41d4-a716-446655440000/products/BOLT-900", nil)
	recDel := httptest.NewRecorder()
	router.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusNoContent || recDel.Body.Len() != 0 {
		t.Fatalf("expected 204 No Content with empty body, got %d (%d bytes)", recDel.Code, recDel.Body.Len())
	}

	reqDel404 := httptest.NewRequest(http.MethodDelete, "/v1/tenants/550e8400-e29b-41d4-a716-446655440000/products/MISSING", nil)
	recDel404 := httptest.NewRecorder()
	router.ServeHTTP(recDel404, reqDel404)
	if recDel404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 ProblemDetails, got %d", recDel404.Code)
	}

	// 5. Path parameter cannot be spoofed by flat JSON payload
	reqPatch := httptest.NewRequest(http.MethodPatch, "/v1/items/real-999", strings.NewReader(`{"ID":"spoofed","title":"Updated"}`))
	recPatch := httptest.NewRecorder()
	router.ServeHTTP(recPatch, reqPatch)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on patch, got %d: %s", recPatch.Code, recPatch.Body.String())
	}
	if !strings.Contains(recPatch.Body.String(), `"id":"real-999"`) {
		t.Fatalf("path parameter was spoofed by JSON payload: %s", recPatch.Body.String())
	}

	// 6. OpenAPI 3.1.0 + JSON Schema 2020-12 + ETag / 304 Not Modified
	specHandler := reg.SpecHandler()
	reqSpec := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	recSpec := httptest.NewRecorder()
	specHandler.ServeHTTP(recSpec, reqSpec)
	if recSpec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from SpecHandler, got %d", recSpec.Code)
	}
	etag := recSpec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected strong ETag header on SpecHandler response")
	}

	doc, err := ParseOpenAPIDocument(recSpec.Body.Bytes())
	if err != nil {
		t.Fatalf("ParseOpenAPIDocument failed: %v", err)
	}
	if doc.OpenAPI != OpenAPIVersion31 || doc.JSONSchemaDialect != JSONSchemaDialect202012 {
		t.Fatalf("unexpected OpenAPI dialect headers: %s / %s", doc.OpenAPI, doc.JSONSchemaDialect)
	}
	catSchema := doc.Components.Schemas["recursiveCategoryNode"]
	if catSchema == nil || catSchema.Properties["parent"] == nil || len(catSchema.Properties["parent"].OneOf) != 2 {
		t.Fatalf("expected recursiveCategoryNode nullable $ref OneOf schema in components, got %+v", catSchema)
	}

	// Conditional 304 Not Modified
	req304 := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	specHandler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified for matching ETag, got %d", rec304.Code)
	}
}

func TestOpenAPISemanticDiffEngine(t *testing.T) {
	v1 := NewContractRegistry(ContractConfig{Title: "Payments", Version: "1.0.0"})
	RegisterTyped(v1, nil, OperationSpec{
		OperationID: "chargeCard",
		Method:      http.MethodPost,
		Pattern:     "/v1/charges",
		Summary:     "Create charge",
	}, func(_ context.Context, in struct {
		IdempotencyKey string `header:"Idempotency-Key"`
		Body           struct {
			Amount   int64  `json:"amount" required:"true" min:"1" max:"100000"`
			Currency string `json:"currency" required:"true" enum:"USD,EUR,GBP"`
		}
	}) (struct {
		ChargeID string `json:"charge_id"`
		Status   string `json:"status"`
	}, error) {
		return struct {
			ChargeID string `json:"charge_id"`
			Status   string `json:"status"`
		}{}, nil
	})
	v1Bytes, _, _ := v1.SpecJSON()

	// Identical spec -> "none"
	sameReport, err := DiffOpenAPISpecs(v1Bytes, v1Bytes)
	if err != nil {
		t.Fatalf("DiffOpenAPISpecs identical: %v", err)
	}
	if sameReport.HasBreakingChanges || sameReport.RecommendedBump != "none" {
		t.Fatalf("expected bump=none on identical specs, got %+v", sameReport)
	}

	// Additive v1.1 -> "minor"
	v1Minor := NewContractRegistry(ContractConfig{Title: "Payments", Version: "1.1.0"})
	RegisterTyped(v1Minor, nil, OperationSpec{
		OperationID: "chargeCard",
		Method:      http.MethodPost,
		Pattern:     "/v1/charges",
		Summary:     "Create charge",
	}, func(_ context.Context, in struct {
		IdempotencyKey string `header:"Idempotency-Key"`
		Capture        bool   `query:"capture"`
		Body           struct {
			Amount   int64  `json:"amount" required:"true" min:"1" max:"100000"`
			Currency string `json:"currency" required:"true" enum:"USD,EUR,GBP,CAD"`
			Note     string `json:"note,omitempty"`
		}
	}) (struct {
		ChargeID   string `json:"charge_id"`
		Status     string `json:"status"`
		ReceiptURL string `json:"receipt_url"`
	}, error) {
		return struct {
			ChargeID   string `json:"charge_id"`
			Status     string `json:"status"`
			ReceiptURL string `json:"receipt_url"`
		}{}, nil
	})
	v1MinorBytes, _, _ := v1Minor.SpecJSON()
	minorReport, err := DiffOpenAPISpecs(v1Bytes, v1MinorBytes)
	if err != nil {
		t.Fatalf("DiffOpenAPISpecs minor: %v", err)
	}
	if minorReport.HasBreakingChanges || minorReport.RecommendedBump != "minor" {
		t.Fatalf("expected non-breaking minor bump, got %+v", minorReport)
	}

	// Breaking v2.0 -> "major" (required header, removed GBP enum, lowered max amount, removed Status response prop)
	v2Breaking := NewContractRegistry(ContractConfig{Title: "Payments", Version: "2.0.0"})
	RegisterTyped(v2Breaking, nil, OperationSpec{
		OperationID: "chargeCard",
		Method:      http.MethodPost,
		Pattern:     "/v1/charges",
		Summary:     "Create charge",
	}, func(_ context.Context, in struct {
		IdempotencyKey string `header:"Idempotency-Key" required:"true"`
		Body           struct {
			Amount     int64  `json:"amount" required:"true" min:"10" max:"5000"`
			Currency   string `json:"currency" required:"true" enum:"USD,EUR"`
			CustomerID string `json:"customer_id" required:"true"`
		}
	}) (struct {
		ChargeID string `json:"charge_id"`
	}, error) {
		return struct {
			ChargeID string `json:"charge_id"`
		}{}, nil
	})
	v2Bytes, _, _ := v2Breaking.SpecJSON()
	majorReport, err := DiffOpenAPISpecs(v1Bytes, v2Bytes)
	if err != nil {
		t.Fatalf("DiffOpenAPISpecs major: %v", err)
	}
	if !majorReport.HasBreakingChanges || majorReport.RecommendedBump != "major" || majorReport.BreakingCount < 4 {
		t.Fatalf("expected major bump with >=4 breaking changes, got %+v", majorReport)
	}
}

func TestExplorerStrictCSPVanillaESMAndCLI(t *testing.T) {
	reg := NewContractRegistry(ContractConfig{Title: "Explorer Demo", Version: "1.0.0"})
	RegisterTyped(reg, nil, OperationSpec{
		OperationID: "getHealth",
		Method:      http.MethodGet,
		Pattern:     "/v1/health",
		Summary:     "Health probe",
	}, func(_ context.Context, _ struct{}) (map[string]string, error) {
		return map[string]string{"status": "ok"}, nil
	})

	explorer := ExplorerHandler(ExplorerOptions{
		Prefix:   "/_docs",
		Registry: reg,
	})

	// HTML page check
	recHTML := httptest.NewRecorder()
	explorer.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, "/_docs", nil))
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for explorer HTML, got %d", recHTML.Code)
	}
	csp := recHTML.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("strict CSP violated: %q", csp)
	}
	bodyHTML := recHTML.Body.String()
	if strings.Contains(bodyHTML, "<style") || strings.Contains(bodyHTML, "onclick=") {
		t.Fatalf("explorer HTML must not contain inline styles or event attributes")
	}

	// External CSS & JS assets check
	recCSS := httptest.NewRecorder()
	explorer.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, "/_docs/explorer.css", nil))
	if recCSS.Code != http.StatusOK || !strings.Contains(recCSS.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("expected explorer.css 200 text/css, got %d %s", recCSS.Code, recCSS.Header().Get("Content-Type"))
	}

	recJS := httptest.NewRecorder()
	explorer.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/_docs/explorer.js", nil))
	if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("expected explorer.js 200 text/javascript, got %d %s", recJS.Code, recJS.Header().Get("Content-Type"))
	}

	// Concurrent lock-free SpecHandler + ExportMCPTools race verification
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				tools := reg.ExportMCPTools()
				if len(tools) != 1 || !tools[0].Annotations.ReadOnlyHint {
					t.Errorf("unexpected MCP tool projection: %+v", tools)
				}
				rr := httptest.NewRecorder()
				explorer.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/_docs/openapi.json", nil))
				if rr.Code != http.StatusOK {
					t.Errorf("unexpected spec status %d", rr.Code)
				}
			}
		}()
	}
	wg.Wait()

	// CLI end-to-end verification (self-test, gen-client, openapi-diff)
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI([]string{"self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("RunCLI self-test failed (code %d): %s", code, errBuf.String())
	}

	tmpDir := t.TempDir()
	oldSpecPath := filepath.Join(tmpDir, "old.json")
	newSpecPath := filepath.Join(tmpDir, "new.json")
	esmOutPath := filepath.Join(tmpDir, "client.mjs")

	oldBytes, _, _ := reg.SpecJSON()
	if err := os.WriteFile(oldSpecPath, oldBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	emptyReg := NewContractRegistry(ContractConfig{Title: "Explorer Demo", Version: "2.0.0"})
	newBytes, _, _ := emptyReg.SpecJSON()
	if err := os.WriteFile(newSpecPath, newBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI([]string{"openapi-diff", "--old", oldSpecPath, "--new", newSpecPath, "--fail-on-breaking", "--json"}, &outBuf, &errBuf); code != 1 {
		t.Fatalf("expected exit code 1 on breaking diff with --fail-on-breaking, got %d (%s)", code, errBuf.String())
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI([]string{"gen-client", "--spec", oldSpecPath, "--out", esmOutPath, "--class", "DemoSDK"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("RunCLI gen-client failed (code %d): %s", code, errBuf.String())
	}
	generatedJS, err := os.ReadFile(esmOutPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(generatedJS), "export class DemoSDK") || !strings.Contains(string(generatedJS), "async getHealth(") {
		t.Fatalf("generated ESM client missing expected class or method:\n%s", string(generatedJS))
	}
}

func FuzzOpenAPIDiffAndTypedBinding(f *testing.F) {
	reg := NewContractRegistry(ContractConfig{Title: "Fuzz API", Version: "1.0.0"})
	router := NewRouter()
	RegisterTyped(reg, router, OperationSpec{
		OperationID: "submitOrder",
		Method:      http.MethodPost,
		Pattern:     "/v1/orders/{id}",
	}, func(_ context.Context, in struct {
		ID   string `path:"id" minLength:"2" maxLength:"40"`
		Mode string `query:"mode" enum:"fast,safe" default:"safe"`
		Body struct {
			Quantity int     `json:"qty" required:"true" min:"1" max:"1000"`
			Email    string  `json:"email" format:"email"`
			Price    float64 `json:"price" min:"0"`
		}
	}) (map[string]any, error) {
		return map[string]any{"ok": true, "id": in.ID, "qty": in.Body.Quantity}, nil
	})
	baseSpec, _, _ := reg.SpecJSON()

	f.Add([]byte(`{"qty":5,"email":"a@b.co","price":12.5}`), "ord-100", "fast")
	f.Add([]byte(`{"qty":-1,"email":"bad","unknown":1}`), "x", "invalid")
	f.Add(baseSpec, "ord-200", "safe")

	f.Fuzz(func(t *testing.T, payload []byte, idParam string, modeQuery string) {
		// 1. Fuzz typed request binding & RFC 9457 responder (must never panic)
		safeID := strings.ReplaceAll(strings.ReplaceAll(idParam, "/", "_"), "?", "_")
		if safeID == "" {
			safeID = "id"
		}
		target := "/v1/orders/" + safeID + "?mode=" + strings.ReplaceAll(modeQuery, "&", "")
		req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(payload))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code < 200 || rec.Code >= 600 {
				t.Fatalf("invalid HTTP status code %d", rec.Code)
			}
		}

		// 2. Fuzz OpenAPI diff parser against arbitrary untrusted JSON
		_, _ = DiffOpenAPISpecs(baseSpec, payload)
	})
}

func BenchmarkTypedContractHandlerHotPath(b *testing.B) {
	reg := NewContractRegistry(ContractConfig{Title: "Bench API", Version: "1.0.0"})
	router := NewRouter()

	type benchIn struct {
		ID    string `path:"id" minLength:"3" maxLength:"36"`
		Limit int    `query:"limit" default:"20" min:"1" max:"100"`
		Body  struct {
			Name string `json:"name" required:"true" minLength:"2" maxLength:"64"`
			Tier string `json:"tier" enum:"free,pro" default:"pro"`
		}
	}
	type benchOut struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Limit int    `json:"limit"`
	}

	RegisterTyped(reg, router, OperationSpec{
		OperationID: "benchUpdate",
		Method:      http.MethodPost,
		Pattern:     "/v1/bench/{id}",
	}, func(_ context.Context, in benchIn) (benchOut, error) {
		return benchOut{ID: in.ID, Name: in.Body.Name, Limit: in.Limit}, nil
	})

	bodyBytes := []byte(`{"name":"ultralight","tier":"pro"}`)

	b.Run("TypedPOSTBindValidateRespond", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := httptest.NewRequest(http.MethodPost, "/v1/bench/item-42?limit=50", bytes.NewReader(bodyBytes))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("unexpected status %d", rec.Code)
			}
		}
	})

	specHandler := reg.SpecHandler()
	_, etag, _ := reg.SpecJSON()
	b.Run("SpecHandler304Conditional", func(b *testing.B) {
		b.ReportAllocs()
		req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
		req.Header.Set("If-None-Match", etag)
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			specHandler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("unexpected status %d", rec.Code)
			}
		}
	})
}
