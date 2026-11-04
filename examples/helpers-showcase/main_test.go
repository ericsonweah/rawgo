package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStandaloneHelpersShowcase(t *testing.T) {
	handler := NewShowcaseServer()

	payload := map[string]any{
		"customer_name":   "Éclair & Co. Enterprise",
		"customer_email":  "billing.team@eclair.example",
		"command_line":    `invoice-sync --tenant "eclair-eu" --mode 'strict'`,
		"webhook_url":     "https://hooks.eclair.example/notify?api_key=sk_live_secret999&env=prod",
		"filename":        "../../CON.pdf",
		"issue_date":      "2026-11-06",
		"net_terms_days":  3,
		"line_item_cents": []int64{125000, 75000, 50000},
		"latencies_ms":    []float64{10, 20, 30, 40, 50},
		"old_tags":        []string{"draft", "eu"},
		"new_tags":        []string{"eu", "approved"},
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/invoice-report", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if resp["customer_slug"] != "eclair-co-enterprise" {
		t.Fatalf("unexpected customer_slug: %v", resp["customer_slug"])
	}
	if resp["customer_email"] != "b***m@eclair.example" {
		t.Fatalf("unexpected customer_email: %v", resp["customer_email"])
	}
	if resp["total_formatted"] != "250,000" {
		t.Fatalf("unexpected total_formatted: %v", resp["total_formatted"])
	}
	if resp["due_business_date"] != "2026-11-11" {
		t.Fatalf("unexpected due_business_date: %v", resp["due_business_date"])
	}
	redacted, _ := resp["redacted_webhook"].(string)
	if strings.Contains(redacted, "sk_live_secret999") {
		t.Fatalf("webhook URL leaked secret key: %s", redacted)
	}
}
