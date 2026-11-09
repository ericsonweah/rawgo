package security

import (
	"net/http"
	"sync/atomic"
)

// WAFInspectionDecision reports the verdict of an external or embedded L7 WAF hook.
type WAFInspectionDecision struct {
	Allowed      bool     `json:"allowed"`
	Verdict      string   `json:"verdict"`
	AnomalyScore int      `json:"anomaly_score"`
	RuleIDs      []string `json:"rule_ids,omitempty"`
}

// WAFInspectorHook is a pluggable contract allowing an L7 WAF engine (such as primitives/waf via MVC)
// to inspect incoming HTTP requests within a security middleware chain without coupling standalone modules.
type WAFInspectorHook func(r *http.Request) WAFInspectionDecision

var defaultWAFHook atomic.Value // stores WAFInspectorHook

// RegisterWAFInspectorHook sets the process-wide optional WAFInspectorHook.
func RegisterWAFInspectorHook(hook WAFInspectorHook) {
	if hook == nil {
		defaultWAFHook.Store(WAFInspectorHook(func(*http.Request) WAFInspectionDecision {
			return WAFInspectionDecision{Allowed: true, Verdict: "ALLOW"}
		}))
		return
	}
	defaultWAFHook.Store(hook)
}

// EvaluateWAFHook runs the registered WAFInspectorHook (or returns Allowed: true if none is registered).
func EvaluateWAFHook(r *http.Request) WAFInspectionDecision {
	if v := defaultWAFHook.Load(); v != nil {
		if fn, ok := v.(WAFInspectorHook); ok && fn != nil {
			return fn(r)
		}
	}
	return WAFInspectionDecision{Allowed: true, Verdict: "ALLOW"}
}
