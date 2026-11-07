package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rawgo.local/primitives/ai"
)

func TestStandaloneAIShowcase_EndToEnd(t *testing.T) {
	t.Setenv("AI_DEFAULT_PROVIDER", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	h, client := NewShowcaseHandler()

	// 1. HTML index
	idxRec := httptest.NewRecorder()
	h.ServeHTTP(idxRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if idxRec.Code != http.StatusOK || !strings.Contains(idxRec.Body.String(), ai.DefaultGeminiModel) {
		t.Fatalf("GET / status=%d body=%s", idxRec.Code, idxRec.Body.String())
	}

	// 2. Structured JSON triage (/api/ai/triage)
	tRec := httptest.NewRecorder()
	h.ServeHTTP(tRec, httptest.NewRequest(http.MethodPost, "/api/ai/triage", bytes.NewBufferString(`{"prompt":"Audit passkey policy"}`)))
	if tRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/triage status=%d body=%s", tRec.Code, tRec.Body.String())
	}
	var triageOut struct {
		Decision TriageDecision `json:"decision"`
	}
	if err := json.Unmarshal(tRec.Body.Bytes(), &triageOut); err != nil {
		t.Fatalf("decode triage JSON: %v", err)
	}
	if triageOut.Decision.Category != "security" || triageOut.Decision.Priority != 1 {
		t.Fatalf("unexpected triage decision: %+v", triageOut.Decision)
	}

	// 3. Multi-turn tool execution (/api/ai/agent)
	aRec := httptest.NewRecorder()
	h.ServeHTTP(aRec, httptest.NewRequest(http.MethodPost, "/api/ai/agent", bytes.NewBufferString(`{"prompt":"Inspect auth subsystem"}`)))
	if aRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/agent status=%d body=%s", aRec.Code, aRec.Body.String())
	}
	var agentResp ai.Response
	if err := json.Unmarshal(aRec.Body.Bytes(), &agentResp); err != nil {
		t.Fatalf("decode agent response: %v", err)
	}
	if len(agentResp.Steps) < 4 {
		t.Fatalf("expected multi-turn step history (user + thought + call + result + output), got %d steps", len(agentResp.Steps))
	}

	// 4. SSE streaming (/api/ai/stream)
	sRec := httptest.NewRecorder()
	h.ServeHTTP(sRec, httptest.NewRequest(http.MethodPost, "/api/ai/stream", bytes.NewBufferString(`{"prompt":"Hello SSE"}`)))
	if sRec.Code != http.StatusOK || !strings.Contains(sRec.Body.String(), "event: text.delta") || !strings.Contains(sRec.Body.String(), "data: [DONE]") {
		t.Fatalf("POST /api/ai/stream status=%d body=%s", sRec.Code, sRec.Body.String())
	}

	if client.Budget().Snapshot().RequestsUsed < 4 {
		t.Fatalf("expected >= 4 metered requests, got %d", client.Budget().Snapshot().RequestsUsed)
	}
}
