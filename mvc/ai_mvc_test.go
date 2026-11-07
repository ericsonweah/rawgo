package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rawgo.local/mvc"
	"rawgo.local/primitives/ai"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/security"
)

func TestMVCAIIntegration_GeminiWire_SSEStream_Operations_AndRedaction(t *testing.T) {
	// 1. Verify rawgo.local/primitives/ai v0.1.0 is registered in IntegratedPrimitives()
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "ai" && p.ModulePath == "rawgo.local/primitives/ai" && p.Version == "v0.1.0" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected rawgo.local/primitives/ai v0.1.0 in mvc.IntegratedPrimitives()")
	}

	const secretKey = "AIzaMVCIntegrationSecretKey_112233"
	geminiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != secretKey {
			t.Errorf("unexpected x-goog-api-key: %q", r.Header.Get("x-goog-api-key"))
		}
		if r.Header.Get("Accept") == "text/event-stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: interaction.created\ndata: {\"type\":\"interaction.created\",\"interaction\":{\"id\":\"int_mvc_sse\",\"model\":\"gemini-3.8-flash\"}}\n\n")
			_, _ = io.WriteString(w, "event: step.delta\ndata: {\"type\":\"step.delta\",\"delta\":{\"type\":\"text\",\"text\":\"MVC SSE ready\"}}\n\n")
			_, _ = io.WriteString(w, "event: interaction.completed\ndata: {\"type\":\"interaction.completed\",\"interaction\":{\"id\":\"int_mvc_sse\",\"usage\":{\"input_tokens\":6,\"output_tokens\":4,\"total_tokens\":10}}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"int_mvc_sync","model":"gemini-3.8-flash","output":{"steps":[{"type":"model_output","content":[{"type":"text","text":"MVC Gemini response"}]}]},"usage":{"input_tokens":8,"output_tokens":5,"total_tokens":13}}`)
	}))
	defer geminiMock.Close()

	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("AI_DEFAULT_PROVIDER", "gemini")
	cfg.Set("GEMINI_API_KEY", secretKey)
	cfg.Set("GEMINI_BASE_URL", geminiMock.URL)
	cfg.Set("AI_MAX_REQUESTS", "10")
	cfg.Set("AI_MAX_TOTAL_TOKENS", "500")

	// Verify GEMINI_API_KEY is automatically redacted in Config snapshots
	snapStr := fmt.Sprintf("%v", cfg.RedactedSnapshot())
	if strings.Contains(snapStr, secretKey) {
		t.Fatalf("GEMINI_API_KEY leaked in RedactedSnapshot: %s", snapStr)
	}

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	app.MountAIRoutes("/api/ai")
	app.Router.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(security.CSRFTokenFromContext(r.Context())))
	})

	// 2. Execute reusable MVC operation ("ai.generate")
	opOut, err := app.ExecuteOperation(context.Background(), "ai.generate", map[string]any{
		"prompt": "Check deployment readiness",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(ai.generate): %v", err)
	}
	aiResp, ok := opOut.(*ai.Response)
	if !ok || aiResp.Text != "MVC Gemini response" || aiResp.Model != ai.DefaultGeminiModel {
		t.Fatalf("unexpected operation response: %#v", opOut)
	}

	// 3. Test HTTP SSE streaming route (/api/ai/stream) with MVC CSRF protection
	csrfRec := httptest.NewRecorder()
	app.Router.ServeHTTP(csrfRec, httptest.NewRequest(http.MethodGet, "/csrf", nil))
	csrfToken := csrfRec.Body.String()

	reqBody := bytes.NewBufferString(`{"prompt":"Stream status"}`)
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ai/stream", reqBody)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-CSRF-Token", csrfToken)
	for _, ck := range csrfRec.Result().Cookies() {
		httpReq.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/stream status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"MVC SSE ready"`) || !strings.Contains(rec.Body.String(), "event: done\ndata: [DONE]") {
		t.Fatalf("unexpected SSE body:\n%s", rec.Body.String())
	}

	// 4. Test /api/ai/budget & Metrics counters
	bRec := httptest.NewRecorder()
	app.Router.ServeHTTP(bRec, httptest.NewRequest(http.MethodGet, "/api/ai/budget", nil))
	if bRec.Code != http.StatusOK {
		t.Fatalf("GET /api/ai/budget status = %d", bRec.Code)
	}
	var bPayload struct {
		Providers []string          `json:"providers"`
		Budget    ai.BudgetSnapshot `json:"budget"`
	}
	if err := json.Unmarshal(bRec.Body.Bytes(), &bPayload); err != nil {
		t.Fatalf("decode budget JSON: %v", err)
	}
	if bPayload.Budget.RequestsUsed != 2 || bPayload.Budget.TotalTokensUsed != 23 {
		t.Fatalf("unexpected budget snapshot: %+v", bPayload)
	}
	if app.Metrics.Counter("rawgo_ai_requests_total").Value() != 2 || app.Metrics.Counter("rawgo_ai_tokens_total").Value() != 23 {
		t.Fatalf("unexpected observe metrics: reqs=%d tokens=%d",
			app.Metrics.Counter("rawgo_ai_requests_total").Value(),
			app.Metrics.Counter("rawgo_ai_tokens_total").Value())
	}
}
