package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// WAFManager integrates primitives/waf (BPF-style packet/request filter VM, OWASP CRS-style
// SQLi/XSS/SSRF/Path-Traversal lexical taint analyzer, JA3/TLS & HTTP/2 fingerprint scorer,
// and token-bucket tarpit) with primitives/security and /_rawgo/inspector.
type WAFManager struct {
	app    *App
	Shield *waf.Shield
}

func (app *App) configureWAFIntegration() error {
	shield := waf.NewShield(waf.ShieldOptions{
		BlockScoreThreshold:     50,
		TarpitScoreThreshold:    30,
		ChallengeScoreThreshold: 20,
		RateBucketCapacity:      50,
		RateRefillPerSecond:     15,
	})
	// Install default BPF bytecode rules for sensitive path protection
	shield.RegisterBPFProgram(waf.BPFProgram{
		Name: "rawgo-default-bpf-shield",
		Instructions: []waf.BPFInstruction{
			{Op: waf.OpLoadField, Operand: "path"},
			{Op: waf.OpJumpContains, Operand: "/.git/config", JumpTrue: 0, JumpFalse: 1},
			{Op: waf.OpRetVerdict, Operand: "BLOCK", IntVal: 100, RuleID: "BPF-GIT-CONFIG"},
			{Op: waf.OpJumpContains, Operand: "/.env", JumpTrue: 0, JumpFalse: 1},
			{Op: waf.OpRetVerdict, Operand: "BLOCK", IntVal: 100, RuleID: "BPF-ENV-EXPOSURE"},
			{Op: waf.OpJumpContains, Operand: "/wp-admin", JumpTrue: 0, JumpFalse: 1},
			{Op: waf.OpAddScore, IntVal: 35, RuleID: "BPF-SCANNER-TRAP"},
		},
	})

	wm := &WAFManager{
		app:    app,
		Shield: shield,
	}
	app.WAF = wm

	security.RegisterWAFInspectorHook(func(r *http.Request) security.WAFInspectionDecision {
		ev := wm.InspectHTTPRequest(r, nil)
		var ruleIDs []string
		ruleIDs = append(ruleIDs, ev.BPFMatched...)
		for _, f := range ev.Findings {
			ruleIDs = append(ruleIDs, f.RuleID)
		}
		return security.WAFInspectionDecision{
			Allowed:      ev.Verdict != waf.VerdictBlock,
			Verdict:      string(ev.Verdict),
			AnomalyScore: ev.AnomalyScore,
			RuleIDs:      ruleIDs,
		}
	})

	app.registerWAFRoutes()
	return nil
}

// Inspect evaluates a waf.RequestPacket + optional waf.ClientFingerprint and streams attack telemetry to /_rawgo/inspector and /ws/live.
func (wm *WAFManager) Inspect(pkt waf.RequestPacket, fp *waf.ClientFingerprint) waf.AttackTelemetryEvent {
	ev := wm.Shield.Inspect(pkt, fp)
	if (ev.Verdict != waf.VerdictAllow || ev.AnomalyScore > 0) && wm.app != nil {
		ctx := context.Background()
		if wm.app.Events != nil {
			_ = wm.app.Events.Publish(ctx, event.Event{
				Name:    "waf.attack_detected",
				Payload: ev,
			})
		}
		wm.app.PublishLiveEnvelope(ctx, "inspector", "waf.attack_telemetry", "waf", ev)
	}
	return ev
}

// InspectHTTPRequest extracts packet attributes from an *http.Request and runs WAF inspection.
func (wm *WAFManager) InspectHTTPRequest(r *http.Request, fp *waf.ClientFingerprint) waf.AttackTelemetryEvent {
	clientIP := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		clientIP = host
	}
	pkt := waf.RequestPacket{
		ClientIP: clientIP,
		Method:   r.Method,
		Path:     r.URL.Path,
		RawQuery: r.URL.RawQuery,
		Headers:  r.Header,
	}
	return wm.Inspect(pkt, fp)
}

// RecentAttackEvents returns recorded attack telemetry events for /_rawgo/inspector.
func (wm *WAFManager) RecentAttackEvents() []waf.AttackTelemetryEvent {
	return wm.Shield.RecentAttackEvents()
}

func (app *App) registerWAFRoutes() {
	if app == nil || app.Router == nil || app.WAF == nil {
		return
	}
	inspectHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Packet      waf.RequestPacket      `json:"packet"`
			Fingerprint *waf.ClientFingerprint `json:"fingerprint,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		ev := app.WAF.Inspect(req.Packet, req.Fingerprint)
		status := http.StatusOK
		if ev.Verdict == waf.VerdictBlock {
			status = http.StatusForbidden
		}
		_ = rawhttp.JSON(w, status, map[string]any{
			"ok":    ev.Verdict != waf.VerdictBlock,
			"event": ev,
		})
	}
	telemetryHandler := func(w http.ResponseWriter, r *http.Request) {
		events := app.WAF.RecentAttackEvents()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"count":  len(events),
			"events": events,
		})
	}

	for _, prefix := range []string{"/_rawgo/waf", "/api/waf", "/_rawgo/inspector/waf"} {
		app.Router.Post(prefix+"/inspect", func(w http.ResponseWriter, r *http.Request) {
			if !app.requireInspectorHTTPAdmin(w, r) {
				return
			}
			inspectHandler(w, r)
		})
		app.Router.Get(prefix+"/telemetry", func(w http.ResponseWriter, r *http.Request) {
			if !app.requireInspectorHTTPAdmin(w, r) {
				return
			}
			telemetryHandler(w, r)
		})
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("waf.telemetry", func(c *rawunified.WSContext) error {
			var req struct {
				AuthToken string `json:"auth_token,omitempty"`
			}
			if len(c.Envelope().Payload) > 0 {
				_ = c.Bind(&req)
			}
			if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
				if errors.Is(err, ErrInspectorForbidden) {
					return c.ReplyError(403, "FORBIDDEN", err.Error())
				}
				return c.ReplyError(401, "UNAUTHENTICATED", err.Error())
			}
			return c.Reply(200, map[string]any{
				"ok":     true,
				"events": app.WAF.RecentAttackEvents(),
			})
		})
	}
}
