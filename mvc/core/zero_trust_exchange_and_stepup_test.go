package core_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/session"
)

func TestCoreRFC8693TokenExchangeScopedStepUpAndBatchAccess(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_SECRET", "core-zero-trust-secret-0123456789abcdef")

	app, err := core.New(core.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. RFC 8693 Token Exchange via both TypedOperation and POST /_core/oauth/token (CSRF-delegated).
	subjTok, _, err := app.JWTService.IssueAccessToken("user:lead-eng", func(c *jwt.Claims) {
		c.Scopes = []string{"deployments:read", "deployments:promote", "logs:read"}
		c.MayAct = &jwt.MayActClaim{Subject: "svc:release-bot"}
	})
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	actorTok, _, err := app.JWTService.IssueAccessToken("svc:release-bot", nil)
	if err != nil {
		t.Fatalf("actor IssueAccessToken: %v", err)
	}

	exTyped, err := core.ExecuteTypedOperation[jwt.TokenExchangeRequest, jwt.TokenExchangeResponse](ctx, app, "core.auth.token_exchange", jwt.TokenExchangeRequest{
		SubjectToken:    subjTok,
		ActorToken:      actorTok,
		RequestedScopes: []string{"deployments:read"},
		RequestedTTL:    2 * time.Minute,
	})
	if err != nil || exTyped.Scope != "deployments:read" || exTyped.Claims.Actor == nil || exTyped.Claims.Actor.Subject != "svc:release-bot" {
		t.Fatalf("ExecuteTypedOperation(core.auth.token_exchange) = %+v, err=%v", exTyped, err)
	}

	form := url.Values{
		"grant_type":         {jwt.GrantTypeTokenExchange},
		"subject_token":      {subjTok},
		"subject_token_type": {jwt.TokenTypeAccessToken},
		"actor_token":        {actorTok},
		"scope":              {"logs:read"},
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/_core/oauth/token", strings.NewReader(form.Encode()))
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(httpRec, httpReq)
	if httpRec.Code != http.StatusOK {
		t.Fatalf("POST /_core/oauth/token status=%d body=%s", httpRec.Code, httpRec.Body.String())
	}
	var exHTTP jwt.TokenExchangeResponse
	if err := json.Unmarshal(httpRec.Body.Bytes(), &exHTTP); err != nil || exHTTP.Scope != "logs:read" {
		t.Fatalf("decoded /_core/oauth/token = %+v, err=%v", exHTTP, err)
	}

	// 2. Scoped Step-Up MFA/WebAuthn middleware on core.App (with CSRF delegated under /api/sudo for clean API test).
	app.DelegateCSRFForPrefix("/api/sudo")
	app.Router.Handle(http.MethodPost, "/api/sudo/login", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("user:lead-eng")
		w.WriteHeader(http.StatusOK)
	}))
	app.Router.Handle(http.MethodPost, "/api/sudo/elevate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		if _, sErr := s.ElevateStepUp(r.Context(), session.StepUpGrantOptions{
			Scope:             "prod:promote",
			AssuranceLevel:    session.AssuranceAAL3,
			AMR:               []string{"webauthn"},
			TTL:               5 * time.Minute,
			OneTime:           true,
			BindClientNetwork: true,
		}); sErr != nil {
			http.Error(w, sErr.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	app.Router.Handle(http.MethodPost, "/api/sudo/promote",
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("PROMOTED"))
		}),
		app.RequireScopedStepUp(session.StepUpRequirement{
			Scope:            "prod:promote",
			MinAssurance:     session.AssuranceAAL3,
			AnyRequiredAMR:   []string{"webauthn"},
			EnforceIPBinding: true,
			ConsumeOneTime:   true,
		}),
	)

	wLogin := httptest.NewRecorder()
	rLogin := httptest.NewRequest(http.MethodPost, "/api/sudo/login", nil)
	rLogin.RemoteAddr = "198.51.100.20:50000"
	app.Handler().ServeHTTP(wLogin, rLogin)
	ck := wLogin.Result().Cookies()[0]

	// Without step-up -> 403 challenge.
	wBefore := httptest.NewRecorder()
	rBefore := httptest.NewRequest(http.MethodPost, "/api/sudo/promote", nil)
	rBefore.RemoteAddr = "198.51.100.20:50001"
	rBefore.AddCookie(ck)
	app.Handler().ServeHTTP(wBefore, rBefore)
	if wBefore.Code != http.StatusForbidden || wBefore.Header().Get("X-Session-StepUp-Scope") != "prod:promote" {
		t.Fatalf("expected 403 step-up challenge before elevate, got %d (%v)", wBefore.Code, wBefore.Header())
	}

	// Elevate AAL3 WebAuthn -> one-time promote succeeds once, then second replay is blocked!
	wElev := httptest.NewRecorder()
	rElev := httptest.NewRequest(http.MethodPost, "/api/sudo/elevate", nil)
	rElev.RemoteAddr = "198.51.100.20:50002"
	rElev.AddCookie(ck)
	app.Handler().ServeHTTP(wElev, rElev)
	if len(wElev.Result().Cookies()) > 0 {
		ck = wElev.Result().Cookies()[0]
	}

	wProm1 := httptest.NewRecorder()
	rProm1 := httptest.NewRequest(http.MethodPost, "/api/sudo/promote", nil)
	rProm1.RemoteAddr = "198.51.100.25:50003"
	rProm1.AddCookie(ck)
	app.Handler().ServeHTTP(wProm1, rProm1)
	if wProm1.Code != http.StatusOK || wProm1.Body.String() != "PROMOTED" {
		t.Fatalf("expected 200 PROMOTED after step-up, got %d %s", wProm1.Code, wProm1.Body.String())
	}
	if len(wProm1.Result().Cookies()) > 0 {
		ck = wProm1.Result().Cookies()[0]
	}

	wProm2 := httptest.NewRecorder()
	rProm2 := httptest.NewRequest(http.MethodPost, "/api/sudo/promote", nil)
	rProm2.RemoteAddr = "198.51.100.25:50004"
	rProm2.AddCookie(ck)
	app.Handler().ServeHTTP(wProm2, rProm2)
	if wProm2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on replay of consumed OneTime grant, got %d", wProm2.Code)
	}

	// 3. Deduplicated Batch Access & FilterAuthorizedIDs via zero-boxing TypedOperations.
	_ = app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "deployer",
		Permissions: []string{"service:deploy"},
	})
	_ = app.Access.AssignRole(ctx, access.RoleAssignment{
		SubjectID: "user:lead-eng",
		Role:      "deployer",
	})
	decs, err := core.ExecuteTypedOperation[core.CoreBatchAccessInput, []access.Decision](ctx, app, "core.access.batch_evaluate", core.CoreBatchAccessInput{
		Requests: []access.Request{
			{Subject: access.Subject{ID: "user:lead-eng"}, Action: "service:deploy", Resource: access.Resource{Type: "service", ID: "api"}},
			{Subject: access.Subject{ID: "user:lead-eng"}, Action: "service:deploy", Resource: access.Resource{Type: "service", ID: "api"}},
			{Subject: access.Subject{ID: "user:lead-eng"}, Action: "service:delete", Resource: access.Resource{Type: "service", ID: "api"}},
		},
		MaxWorkers: 4,
	})
	if err != nil || len(decs) != 3 || !decs[0].Allowed || !decs[1].Allowed || decs[2].Allowed {
		t.Fatalf("core.access.batch_evaluate = %+v, err=%v", decs, err)
	}
}
