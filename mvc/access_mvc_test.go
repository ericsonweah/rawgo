package mvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/mvc/testkit"
	"rawgo.local/primitives/access"
	"rawgo.local/primitives/auth"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/router"
	"rawgo.local/primitives/security"
)

func TestMVCAccessIntegrationWithAuthSessionsScopedAPIKeysAndOperations(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "AccessMVCApp",
		"APP_SECRET":    "mvc-access-integration-secret-key-2026",
		"DATA_DIR":      t.TempDir(),
		"QUEUE_WORKERS": "0",
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer app.Shutdown(ctx)

	// 1. Configure roles, scoped assignments, and ownership in app.Access
	if err := app.Access.AllowOwnerActions("incident", "incidents.read", "incidents.update"); err != nil {
		t.Fatalf("AllowOwnerActions: %v", err)
	}
	if err := app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "responder",
		TenantID:    "acme",
		Permissions: []string{"incidents.read", "incidents.ack"},
	}); err != nil {
		t.Fatalf("DefineRole responder: %v", err)
	}
	if err := app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "commander",
		TenantID:    "acme",
		Parents:     []string{"responder"},
		Permissions: []string{"incidents.resolve", "access.admin"},
	}); err != nil {
		t.Fatalf("DefineRole commander: %v", err)
	}

	// Register two accounts in app.Auth (in tenant "acme"): Alice (responder in project:alpha) and Dana (commander)
	regAlice, err := app.RegisterAccount(ctx, auth.RegisterInput{
		TenantID:    "acme",
		Email:       "alice@acme.local",
		Username:    "alice",
		Password:    "CorrectHorseBatteryStaple!99",
		AutoVerify:  true,
		Roles:       []string{"responder"},
	})
	if err != nil {
		t.Fatalf("RegisterAccount Alice: %v", err)
	}
	regDana, err := app.RegisterAccount(ctx, auth.RegisterInput{
		TenantID:    "acme",
		Email:       "dana@acme.local",
		Username:    "dana",
		Password:    "CommanderBatteryStaple!99",
		AutoVerify:  true,
		Roles:       []string{"commander"},
	})
	if err != nil {
		t.Fatalf("RegisterAccount Dana: %v", err)
	}

	// Register a shared MVC business operation protected by ExecuteAuthorizedOperation
	app.RegisterOperation("incident.resolve", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{
			"incident_id": input["id"],
			"status":      "resolved",
		}, nil
	})

	// Wire routes using app.AuthMiddleware + app.RequireAccess
	authMW := app.AuthMiddleware(true, "")
	resolveMW := app.RequireAccess("incidents.resolve", func(r *http.Request) (access.Resource, error) {
		return access.Resource{
			Type:     "incident",
			ID:       router.Param(r, "id"),
			TenantID: "acme",
		}, nil
	})
	updateMW := app.RequireAccess("incidents.update", func(r *http.Request) (access.Resource, error) {
		id := router.Param(r, "id")
		owner := ""
		if id == "inc-alice-owned" {
			owner = regAlice.Account.ID
		}
		return access.Resource{
			Type:     "incident",
			ID:       id,
			TenantID: "acme",
			OwnerID:  owner,
		}, nil
	})

	app.Router.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<form><input type="hidden" name="_csrf" value="` + security.CSRFTokenFromContext(r.Context()) + `"></form>`))
	})
	app.Router.Post("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		res, lerr := app.LoginWithPassword(w, r, auth.LoginInput{
			TenantID:   "acme",
			Identifier: r.FormValue("email"),
			Password:   r.FormValue("password"),
		})
		if lerr != nil || res.Stage != auth.StageAuthenticated {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	app.Router.Post("/api/incidents/:id/resolve", func(w http.ResponseWriter, r *http.Request) {
		id := router.Param(r, "id")
		out, opErr := app.ExecuteAuthorizedOperation(r.Context(), "incident.resolve", "incidents.resolve", access.Resource{
			Type:     "incident",
			ID:       id,
			TenantID: "acme",
		}, map[string]any{"id": id})
		if opErr != nil {
			http.Error(w, opErr.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}, authMW, resolveMW)

	app.Router.Post("/api/incidents/:id/update", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"updated":true}`))
	}, authMW, updateMW)

	// 2. Test Alice session login -> allowed to update her own incident (ownership), denied resolving incident
	clientAlice := testkit.NewClient(t, app)
	clientAlice.Get("/csrf")
	loginRes := clientAlice.PostForm("/auth/login", url.Values{
		"email":    {"alice@acme.local"},
		"password": {"CorrectHorseBatteryStaple!99"},
	}, true)
	if loginRes.Code != http.StatusOK {
		t.Fatalf("Alice login failed: %d %s", loginRes.Code, loginRes.Body)
	}

	ownUpdateRes := clientAlice.PostForm("/api/incidents/inc-alice-owned/update", url.Values{}, true)
	if ownUpdateRes.Code != http.StatusOK {
		t.Fatalf("expected Alice allowed to update her own incident, got %d (%s)", ownUpdateRes.Code, ownUpdateRes.Body)
	}

	otherUpdateRes := clientAlice.PostForm("/api/incidents/inc-other/update", url.Values{}, true)
	if otherUpdateRes.Code != http.StatusForbidden {
		t.Fatalf("expected Alice denied updating non-owned incident, got %d", otherUpdateRes.Code)
	}

	resolveDeniedRes := clientAlice.PostForm("/api/incidents/inc-100/resolve", url.Values{}, true)
	if resolveDeniedRes.Code != http.StatusForbidden {
		t.Fatalf("expected responder Alice denied incidents.resolve, got %d", resolveDeniedRes.Code)
	}

	// 3. Issue a scoped API key for commander Dana limited ONLY to "incidents.read"
	issuedKey, err := app.Auth.IssueAPIKey(ctx, regDana.Account.ID, "readonly-bot-key", []string{"incidents.read"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAPIKey: %v", err)
	}

	// Even though Dana has the "commander" role, the API key's ConstrainByScopes ceiling blocks "incidents.resolve"!
	reqScopedKey := httptest.NewRequest(http.MethodPost, "/api/incidents/inc-100/resolve", nil)
	reqScopedKey.Header.Set("Authorization", "Bearer "+issuedKey.RawKey)
	recScopedKey := httptest.NewRecorder()
	// Bypass CSRF using webhook or test direct handler invocation with AuthMiddleware
	authMW(resolveMW(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))).ServeHTTP(recScopedKey, reqScopedKey)
	if recScopedKey.Code != http.StatusForbidden || !strings.Contains(recScopedKey.Body.String(), string(access.ReasonDeniedByScopeConstraint)) {
		t.Fatalf("expected scoped API key to fail with ReasonDeniedByScopeConstraint, got %d (%s)", recScopedKey.Code, recScopedKey.Body.String())
	}

	// 4. Verify CLI/Service direct call to ExecuteAuthorizedOperation with Commander Dana succeeds
	danaCtx := auth.WithPrincipal(ctx, &auth.Principal{
		AccountID: regDana.Account.ID,
		TenantID:  "acme",
		Roles:     []string{"commander"},
	})
	opOut, err := app.ExecuteAuthorizedOperation(danaCtx, "incident.resolve", "incidents.resolve", access.Resource{
		Type:     "incident",
		ID:       "inc-100",
		TenantID: "acme",
	}, map[string]any{"id": "inc-100"})
	if err != nil {
		t.Fatalf("expected Commander Dana allowed via ExecuteAuthorizedOperation, got %v", err)
	}
	if opMap, ok := opOut.(map[string]any); !ok || opMap["status"] != "resolved" {
		t.Fatalf("unexpected operation output: %+v", opOut)
	}

	// Verify unauthorized CLI caller is rejected by ExecuteAuthorizedOperation
	aliceCtx := auth.WithPrincipal(ctx, &auth.Principal{
		AccountID: regAlice.Account.ID,
		TenantID:  "acme",
		Roles:     []string{"responder"},
	})
	if _, err := app.ExecuteAuthorizedOperation(aliceCtx, "incident.resolve", "incidents.resolve", access.Resource{
		Type:     "incident",
		ID:       "inc-100",
		TenantID: "acme",
	}, map[string]any{"id": "inc-100"}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied for responder Alice on ExecuteAuthorizedOperation, got %v", err)
	}

	// 5. Verify access.decision events and Prometheus counters were recorded on app.Events and app.Metrics
	if app.Metrics.Counter("rawgo_access_decisions_total").Value() < 4 {
		t.Fatalf("expected rawgo_access_decisions_total >= 4, got %d", app.Metrics.Counter("rawgo_access_decisions_total").Value())
	}
	if app.Metrics.Counter("rawgo_access_denied_total").Value() < 2 {
		t.Fatalf("expected rawgo_access_denied_total >= 2, got %d", app.Metrics.Counter("rawgo_access_denied_total").Value())
	}
	if len(app.Events.RecentByPattern("access.decision", 10)) == 0 {
		t.Fatalf("expected access.decision events in MVC Event Bus")
	}
}
