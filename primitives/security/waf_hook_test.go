package security

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityWAFInspectorHook(t *testing.T) {
	defer RegisterWAFInspectorHook(nil)
	RegisterWAFInspectorHook(func(r *http.Request) WAFInspectionDecision {
		if strings.Contains(r.URL.RawQuery, "UNION") {
			return WAFInspectionDecision{
				Allowed:      false,
				Verdict:      "BLOCK",
				AnomalyScore: 95,
				RuleIDs:      []string{"CRS-942100-SQLI"},
			}
		}
		return WAFInspectionDecision{Allowed: true, Verdict: "ALLOW"}
	})

	req := httptest.NewRequest("GET", "/items?id=1+UNION+SELECT+1", nil)
	dec := EvaluateWAFHook(req)
	if dec.Allowed || dec.Verdict != "BLOCK" || dec.AnomalyScore != 95 {
		t.Fatalf("expected BLOCK decision from WAF hook, got %+v", dec)
	}
}
