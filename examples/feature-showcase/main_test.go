package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/feature"
)

func TestStandaloneFeatureShowcase_EndToEnd(t *testing.T) {
	h := NewShowcaseHandler()

	req := httptest.NewRequest(http.MethodGet, "/evaluate?subject=u-99&plan=enterprise", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	var res feature.EvaluationResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if !res.Enabled || res.Variant != "vip-gold" || res.Reason != feature.ReasonRuleMatch {
		t.Fatalf("expected vip-gold RULE_MATCH, got %+v", res)
	}
}
