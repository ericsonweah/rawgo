package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// PolicyManager integrates primitives/policy (Datalog/Rego-style lexer, parser, stratified negation,
// bottom-up semi-naive fixpoint evaluator, cryptographically signed policy bundles, and decision explanation trees)
// with app.Access, app.ReBAC, and HTTP/RPC/GraphQL admission control.
type PolicyManager struct {
	mu           sync.RWMutex
	app          *App
	Engine       *policy.Engine
	BundleSecret []byte
}

func (app *App) configurePolicyIntegration() error {
	secret := []byte("rawgo-policy-bundle-hmac-secret-key")
	if app.Config != nil {
		if s := strings.TrimSpace(app.Config.Secret("APP_SECRET").Expose()); s != "" {
			secret = []byte(s)
		}
	}
	pm := &PolicyManager{
		app:          app,
		Engine:       policy.NewEngine(),
		BundleSecret: secret,
	}
	app.Policy = pm
	app.registerPolicyRoutes()
	return nil
}

// SignAndLoadBundle signs a Datalog/Rego source bundle with the application's HMAC-SHA256 secret,
// verifies the signature, and loads it into Engine.
func (pm *PolicyManager) SignAndLoadBundle(bundleID, version, source string) (policy.Bundle, error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	bundle := policy.SignBundle(policy.Bundle{
		ID:      bundleID,
		Version: version,
		Source:  source,
	}, pm.BundleSecret)
	if err := pm.Engine.VerifyAndLoadBundle(bundle, pm.BundleSecret); err != nil {
		return policy.Bundle{}, err
	}
	pm.broadcastLive("policy.bundle_loaded", map[string]any{
		"bundle_id": bundle.ID,
		"version":   bundle.Version,
		"signature": bundle.Signature,
	})
	return bundle, nil
}

// VerifyAndLoadBundle verifies an externally signed policy bundle and loads it into Engine.
func (pm *PolicyManager) VerifyAndLoadBundle(bundle policy.Bundle) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if err := pm.Engine.VerifyAndLoadBundle(bundle, pm.BundleSecret); err != nil {
		return err
	}
	pm.broadcastLive("policy.bundle_loaded", map[string]any{
		"bundle_id": bundle.ID,
		"version":   bundle.Version,
	})
	return nil
}

// EvaluateWithAccessAndReBAC exports RBAC roles, grants, and Zanzibar ReBAC tuples from app.Access
// for tenantID, combines them with req.ExtraFacts, and evaluates req using the stratified Datalog/Rego engine.
func (pm *PolicyManager) EvaluateWithAccessAndReBAC(ctx context.Context, req policy.DecisionRequest) (policy.DecisionResult, error) {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	tenantID := req.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	var combined []policy.Fact
	if pm.app != nil && pm.app.Access != nil {
		exported, _, err := pm.app.Access.ExportPolicyFacts(ctx, tenantID)
		if err != nil {
			return policy.DecisionResult{}, err
		}
		for _, ef := range exported {
			combined = append(combined, policy.Fact{
				Predicate: ef.Predicate,
				Values:    ef.Args,
			})
		}
	}
	combined = append(combined, req.ExtraFacts...)
	evalReq := req
	evalReq.ExtraFacts = combined
	res, err := pm.Engine.Evaluate(evalReq)
	if err != nil {
		return policy.DecisionResult{}, err
	}
	pm.broadcastLive("policy.evaluated", map[string]any{
		"subject":  req.Subject,
		"action":   req.Action,
		"resource": req.Resource,
		"allowed":  res.Allowed,
		"derived":  res.DerivedCount,
	})
	return res, nil
}

// EnableAccessEngineBridge hooks PolicyManager into app.Access so every access.Engine.Evaluate(ctx, req)
// checks declarative Datalog rules `allow(Subject, Action, Resource)` and `deny(Subject, Action, Resource)`.
func (pm *PolicyManager) EnableAccessEngineBridge() {
	if pm.app == nil || pm.app.Access == nil {
		return
	}
	pm.app.Access.RegisterDeclarativePolicyHook(func(ctx context.Context, req access.Request, facts []access.ExportedPolicyFact) (access.Effect, string, error) {
		extra := make([]policy.Fact, 0, len(facts))
		for _, f := range facts {
			extra = append(extra, policy.Fact{Predicate: f.Predicate, Values: f.Args})
		}
		attrs := make(map[string]any, len(req.Context))
		for k, v := range req.Context {
			attrs[k] = v
		}
		resRef := req.Resource.Type + ":" + req.Resource.ID
		dec, err := pm.Engine.Evaluate(policy.DecisionRequest{
			Subject:    req.Subject.ID,
			Action:     req.Action,
			Resource:   resRef,
			TenantID:   req.Subject.TenantID,
			Attributes: attrs,
			ExtraFacts: extra,
		})
		if err != nil {
			return access.EffectError, "policy_error", err
		}
		if dec.Denied {
			rule := "policy:deny"
			if len(dec.MatchedRules) > 0 {
				rule = dec.MatchedRules[0]
			}
			return access.EffectDeny, rule, nil
		}
		if dec.Allowed {
			rule := "policy:allow"
			if len(dec.MatchedRules) > 0 {
				rule = dec.MatchedRules[0]
			}
			return access.EffectAllow, rule, nil
		}
		return access.EffectAbstain, "", nil
	})
}

// AdmissionMiddleware enforces declarative policy admission control on HTTP/REST/GraphQL handlers,
// evaluating allow(subject, action, resource) and returning the decision explanation tree on 403 Forbidden.
func (pm *PolicyManager) AdmissionMiddleware(action, resource string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			subj := strings.TrimSpace(r.Header.Get("X-RawGo-Subject"))
			if subj == "" {
				if p, ok := security.PrincipalFromContext(r.Context()); ok && p != nil {
					subj = p.ID
				}
			}
			if subj == "" {
				subj = "anonymous"
			}
			tenant := strings.TrimSpace(r.Header.Get("X-RawGo-Tenant"))
			if tenant == "" {
				tenant = "default"
			}
			var extra []policy.Fact
			if mfa := strings.TrimSpace(r.Header.Get("X-RawGo-MFA")); mfa != "" {
				extra = append(extra, policy.Fact{
					Predicate: "context_attr",
					Values:    []string{"mfa", mfa},
				})
			}
			dec, err := pm.EvaluateWithAccessAndReBAC(r.Context(), policy.DecisionRequest{
				Subject:    subj,
				Action:     action,
				Resource:   resource,
				TenantID:   tenant,
				ExtraFacts: extra,
			})
			if err != nil || !dec.Allowed {
				_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
					"ok":       false,
					"error":    "policy admission denied",
					"decision": dec,
				})
				return
			}
			w.Header().Set("X-RawGo-Policy-Allowed", "true")
			next.ServeHTTP(w, r)
		})
	}
}

func (pm *PolicyManager) broadcastLive(eventName string, payload any) {
	if pm.app == nil {
		return
	}
	ctx := context.Background()
	if pm.app.Events != nil {
		_ = pm.app.Events.Publish(ctx, event.Event{
			Name:    eventName,
			Payload: payload,
		})
	}
	pm.app.PublishLiveEnvelope(ctx, "policy", eventName, "policy", payload)
}

func (app *App) registerPolicyRoutes() {
	if app == nil || app.Router == nil || app.Policy == nil {
		return
	}
	statusHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"bundles": app.Policy.Engine.Bundles(),
		})
	}
	bundleHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BundleID string         `json:"bundle_id"`
			Version  string         `json:"version"`
			Source   string         `json:"source"`
			Signed   *policy.Bundle `json:"signed,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if req.Signed != nil {
			if err := app.Policy.VerifyAndLoadBundle(*req.Signed); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "bundle": req.Signed})
			return
		}
		b, err := app.Policy.SignAndLoadBundle(req.BundleID, req.Version, req.Source)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "bundle": b})
	}
	evaluateHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID string     `json:"tenant_id"`
			Subject  string     `json:"subject"`
			Action   string     `json:"action"`
			Resource string     `json:"resource"`
			Facts    [][]string `json:"facts,omitempty"` // each entry: [predicate, arg1, arg2, ...]
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		var extra []policy.Fact
		for _, f := range req.Facts {
			if len(f) == 0 {
				continue
			}
			extra = append(extra, policy.Fact{Predicate: f[0], Values: f[1:]})
		}
		dec, err := app.Policy.EvaluateWithAccessAndReBAC(r.Context(), policy.DecisionRequest{
			TenantID:   req.TenantID,
			Subject:    req.Subject,
			Action:     req.Action,
			Resource:   req.Resource,
			ExtraFacts: extra,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"decision": dec,
		})
	}

	for _, prefix := range []string{"/_rawgo/policy", "/api/policy"} {
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Post(prefix+"/bundle", bundleHandler)
		app.Router.Post(prefix+"/evaluate", evaluateHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("policy.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, map[string]any{"ok": true, "bundles": app.Policy.Engine.Bundles()})
		})
		app.UnifiedServer.TCP().Route("POLICY.STATUS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, map[string]any{"ok": true, "bundles": app.Policy.Engine.Bundles()})
		})
		app.UnifiedServer.UDP().Route("POLICY.STATUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "bundles": app.Policy.Engine.Bundles()})
		})
	}
}
