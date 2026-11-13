package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ai"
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

	// 5. Stateful AgentGraph with checkpointed memory and human-in-the-loop approval (/api/ai/agent/graph + /api/ai/agent/approve)
	gRec := httptest.NewRecorder()
	h.ServeHTTP(gRec, httptest.NewRequest(http.MethodPost, "/api/ai/agent/graph", bytes.NewBufferString(`{"run_id":"run_showcase_1","prompt":"Diagnose auth subsystem"}`)))
	if gRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/agent/graph status=%d body=%s", gRec.Code, gRec.Body.String())
	}
	var pausedState ai.AgentRunState
	if err := json.Unmarshal(gRec.Body.Bytes(), &pausedState); err != nil {
		t.Fatalf("decode pausedState: %v", err)
	}
	if pausedState.Status != ai.AgentStatusWaitingApproval || len(pausedState.PendingApprovals) != 1 {
		t.Fatalf("expected waiting_approval, got %+v", pausedState)
	}

	appRec := httptest.NewRecorder()
	approveBody, _ := json.Marshal(ai.ApprovalDecision{
		RunID:      "run_showcase_1",
		ApprovalID: pausedState.PendingApprovals[0].ApprovalID,
		Approved:   true,
		Reviewer:   "ops-lead",
	})
	h.ServeHTTP(appRec, httptest.NewRequest(http.MethodPost, "/api/ai/agent/approve", bytes.NewReader(approveBody)))
	if appRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/agent/approve status=%d body=%s", appRec.Code, appRec.Body.String())
	}
	var doneState ai.AgentRunState
	if err := json.Unmarshal(appRec.Body.Bytes(), &doneState); err != nil {
		t.Fatalf("decode doneState: %v", err)
	}
	if doneState.Status != ai.AgentStatusCompleted || !strings.Contains(doneState.FinalOutput, "Remediation finalized") {
		t.Fatalf("unexpected doneState: %+v", doneState)
	}

	if client.Budget().Snapshot().RequestsUsed < 4 {
		t.Fatalf("expected >= 4 metered requests, got %d", client.Budget().Snapshot().RequestsUsed)
	}
}
