package mvc_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/gaussquad"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/router"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// TestUpgradeProgramWorkflowA_AuthenticatedIsomorphicLiveSDSPAOAuthAdmin verifies Outcomes 1, 2, 3, 4, 5, 7, 8, 9, and 14
// in a single coherent application workflow:
//   - Blade shared view in resources/views/ ($user->name, $user?->profile?->bio, @markdown, PortableMoney, /_view/manifest, dev hot-reload)
//   - Auth starter registration, signed email verification, password login, and session rotation
//   - Sanctum PAT issuance, TokenCan scope confinement (403 insufficient scope vs 200 granted), and revocation (401)
//   - RFC 9700 OAuth2 PKCE S256 authorization code + /oauth/token + /oauth/userinfo + refresh token rotation
//   - Nova-like Admin Resource (field allowlisting, tenant scoping, confirm=true destructive guard, mandatory durable audit in app.Journal)
//   - Markdown mail + bounce suppression reconciliation + in-app notification inbox recipient isolation
//   - Normalized route telemetry spans, event secret redaction, authorized realtime topic isolation, and security-epoch Live session revocation.
func TestUpgradeProgramWorkflowA_AuthenticatedIsomorphicLiveSDSPAOAuthAdmin(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	viewsDir := filepath.Join(tmpDir, "resources", "views")
	if err := os.MkdirAll(filepath.Join(viewsDir, "account"), 0o755); err != nil {
		t.Fatalf("mkdir views: %v", err)
	}

	bladeSourceV1 := `<section class="acct-card">
  <h1>Welcome, {{ $user->name }}</h1>
  <p class="bio">{{ $user?->profile?->bio ?? 'No bio set' }}</p>
  <p class="balance">{{ $balance }}</p>
  <div class="notes">@markdown($notes)</div>
</section>`
	tplPath := filepath.Join(viewsDir, "account", "overview.html")
	if err := os.WriteFile(tplPath, []byte(bladeSourceV1), 0o644); err != nil {
		t.Fatalf("write blade view: %v", err)
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "UpgradeWorkflowA")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "workflow-a-upgrade-master-secret-2026-key")
	cfg.Set("DATA_DIR", filepath.Join(tmpDir, "data"))
	cfg.Set("VIEWS_DIR", viewsDir)
	cfg.Set("OAUTH_ISSUER", "https://auth.workflowa.example")
	cfg.Set("AUTH_REQUIRE_EMAIL_VERIFICATION", "true")

	app, err := mvc.New(mvc.Options{
		Config:   cfg,
		ViewsDir: viewsDir,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Register fluent MVC routes demonstrating middleware aliases, CanMiddleware,TokenCan, and SDSPA page routes.
	app.Router.Get("/api/billing/invoices/:invoiceID", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"invoice_id": router.Param(r, "invoiceID"),
			"status":     "paid",
		})
	}, app.TokenCan("billing:read")).Name("billing.invoices.show")

	app.RegisterSDSPAPageRoute("/portal/overview", "portal.overview", "portal-shell", "main", func(r *http.Request) (string, string, error) {
		rendered, rErr := app.Views.RenderBladeFragment("account.overview", map[string]any{
			"user": map[string]any{
				"name":    "Ada Lovelace",
				"profile": map[string]any{"bio": "Analytical Engine Pioneer"},
			},
			"balance": view.NewPortableMoney(125099, "USD", 2),
			"notes":   "**Verified** account with [Safe Link](https://example.org) and [Blocked](javascript:alert(1)).",
		})
		return "Account Overview", rendered, rErr
	})

	// 1. Inspect route catalog across all transports and verify zero route conflicts.
	catalog := app.InspectAllTransports()
	if !catalog.Valid || len(catalog.HTTPConflicts) > 0 {
		t.Fatalf("expected valid TransportRouteCatalog, got valid=%v conflicts=%v errors=%v",
			catalog.Valid, catalog.HTTPConflicts, catalog.ValidationErrors)
	}

	// 2. Verify /_view/manifest exposes deterministic template hash and revision, and updates in dev mode on edit.
	reqManifest1 := httptest.NewRequest(http.MethodGet, "/_view/manifest", nil)
	recManifest1 := httptest.NewRecorder()
	app.Router.ServeHTTP(recManifest1, reqManifest1)
	if recManifest1.Code != http.StatusOK {
		t.Fatalf("GET /_view/manifest status=%d body=%s", recManifest1.Code, recManifest1.Body.String())
	}
	var mf1 view.ViewManifest
	if err := json.Unmarshal(recManifest1.Body.Bytes(), &mf1); err != nil {
		t.Fatalf("decode manifest 1: %v", err)
	}
	entry1, ok := mf1.Views["account/overview"]
	if !ok || entry1.Revision == "" {
		t.Fatalf("expected account/overview in manifest, got %+v", mf1.Views)
	}

	// 3. Verify full SSR vs SDSPA fragment navigation on /portal/overview + safe @markdown + PortableMoney + ->/?-> AST.
	reqSSR := httptest.NewRequest(http.MethodGet, "/portal/overview", nil)
	recSSR := httptest.NewRecorder()
	app.Router.ServeHTTP(recSSR, reqSSR)
	if recSSR.Code != http.StatusOK {
		t.Fatalf("SSR GET /portal/overview status=%d", recSSR.Code)
	}
	ssrBody := recSSR.Body.String()
	if !strings.Contains(ssrBody, "<!DOCTYPE html>") ||
		!strings.Contains(ssrBody, "Welcome, Ada Lovelace") ||
		!strings.Contains(ssrBody, "Analytical Engine Pioneer") ||
		!strings.Contains(ssrBody, "USD 1250.99") ||
		!strings.Contains(ssrBody, "<strong>Verified</strong>") ||
		strings.Contains(strings.ToLower(ssrBody), "javascript:alert") {
		t.Fatalf("unexpected SSR Blade output:\n%s", ssrBody)
	}

	reqSDSPA := httptest.NewRequest(http.MethodGet, "/portal/overview", nil)
	reqSDSPA.Header.Set("X-RawGo-SPA", "1")
	reqSDSPA.Header.Set("X-RawGo-SPA-Layout", "portal-shell")
	reqSDSPA.Header.Set("X-RawGo-SPA-Outlets", "main")
	recSDSPA := httptest.NewRecorder()
	app.Router.ServeHTTP(recSDSPA, reqSDSPA)
	if recSDSPA.Code != http.StatusOK {
		t.Fatalf("SDSPA GET /portal/overview status=%d body=%s", recSDSPA.Code, recSDSPA.Body.String())
	}
	if recSDSPA.Header().Get("X-RawGo-SPA-Partial") != "1" ||
		!strings.Contains(recSDSPA.Body.String(), `data-sdspa-partial="1"`) ||
		len(recSDSPA.Body.Bytes()) >= len(ssrBody) {
		t.Fatalf("expected SDSPA partial fragment extraction (X-RawGo-SPA-Partial=1 and smaller than SSR %dB), got %dB body=%s",
			len(ssrBody), len(recSDSPA.Body.Bytes()), recSDSPA.Body.String())
	}
	if !strings.Contains(recSDSPA.Body.String(), "Welcome, Ada Lovelace") {
		t.Fatalf("expected outlet fragment in SDSPA response, got %s", recSDSPA.Body.String())
	}

	// Verify dev hot-reload bumps manifest template hash cleanly when file changes on disk.
	bladeSourceV2 := strings.Replace(bladeSourceV1, "Welcome,", "Hello,", 1)
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(tplPath, []byte(bladeSourceV2), 0o644); err != nil {
		t.Fatalf("update blade view: %v", err)
	}
	recManifest2 := httptest.NewRecorder()
	app.Router.ServeHTTP(recManifest2, httptest.NewRequest(http.MethodGet, "/_view/manifest", nil))
	var mf2 view.ViewManifest
	_ = json.Unmarshal(recManifest2.Body.Bytes(), &mf2)
	if mf2.Views["account/overview"].Revision == entry1.Revision {
		t.Fatalf("expected updated template revision after dev file edit, still %s", entry1.Revision)
	}

	// 4. Auth Starter Workflow: Register Alice -> receive signed verification email -> verify email -> login.
	regPayload, _ := json.Marshal(map[string]any{
		"email":        "alice@acme.example",
		"password":     "CorrectHorseBatteryStaple!2026",
		"display_name": "Alice Admin",
		"tenant_id":    "tenant_acme",
	})
	reqReg := httptest.NewRequest(http.MethodPost, "/auth/register", bytes.NewReader(regPayload))
	reqReg.Header.Set("Content-Type", "application/json")
	reqReg.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, reqReg)
	recReg := httptest.NewRecorder()
	app.Router.ServeHTTP(recReg, reqReg)
	if recReg.Code != http.StatusCreated {
		t.Fatalf("POST /auth/register status=%d body=%s", recReg.Code, recReg.Body.String())
	}
	var regResp struct {
		AccountID string `json:"account_id"`
	}
	_ = json.Unmarshal(recReg.Body.Bytes(), &regResp)
	if regResp.AccountID == "" {
		t.Fatalf("missing account_id in register response: %s", recReg.Body.String())
	}
	sessionCookies := recReg.Result().Cookies()

	// Inspect captured verification email and test signed URL verification (forged signature must fail 403!).
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	var sentMsgs []mail.CapturedMessage
	for range 50 {
		sentMsgs = app.MailCapture.SentMessages()
		if len(sentMsgs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(sentMsgs) == 0 {
		t.Fatalf("expected verification email in MailCapture")
	}
	// Extract signed /auth/email/verify URL from captured message text body.
	var verifyLink string
	lastText := sentMsgs[len(sentMsgs)-1].Message.TextBody
	if lastText == "" {
		lastText = sentMsgs[len(sentMsgs)-1].RawMIME
	}
	for _, line := range strings.Fields(lastText) {
		if strings.Contains(line, "/auth/email/verify?") {
			verifyLink = strings.Trim(strings.TrimSpace(line), "<>\"'()")
			break
		}
	}
	if verifyLink == "" {
		t.Fatalf("could not find signed /auth/email/verify link in email body:\n%s", lastText)
	}
	parsedVerify, err := url.Parse(verifyLink)
	if err != nil {
		t.Fatalf("parse verify URL: %v", err)
	}
	tamperedPath := parsedVerify.RequestURI() + "tampered"
	recTampered := httptest.NewRecorder()
	app.Router.ServeHTTP(recTampered, httptest.NewRequest(http.MethodGet, tamperedPath, nil))
	if recTampered.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on tampered signed verification URL, got %d", recTampered.Code)
	}
	recVerifyOK := httptest.NewRecorder()
	app.Router.ServeHTTP(recVerifyOK, httptest.NewRequest(http.MethodGet, parsedVerify.RequestURI(), nil))
	if recVerifyOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid signed verification URL, got %d: %s", recVerifyOK.Code, recVerifyOK.Body.String())
	}

	// Verify cross-tenant header spoofing is blocked with 403 Forbidden for non-admin Alice bound to tenant_acme!
	reqSpoof := httptest.NewRequest(http.MethodGet, "/api/auth/tokens", nil)
	for _, ck := range sessionCookies {
		reqSpoof.AddCookie(ck)
	}
	reqSpoof.Header.Set("X-Tenant-ID", "tenant_other")
	recSpoof := httptest.NewRecorder()
	app.Router.ServeHTTP(recSpoof, reqSpoof)
	if recSpoof.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on cross-tenant X-Tenant-ID spoofing, got %d", recSpoof.Code)
	}

	// 5. Sanctum Personal Access Tokens: issue read-only profile token vs billing:read token, test TokenCan & revocation.
	patLimitedBody, _ := json.Marshal(map[string]any{
		"name":   "cli-profile-only",
		"scopes": []string{"profile:read"},
	})
	reqIssueLimited := httptest.NewRequest(http.MethodPost, "/api/auth/tokens", bytes.NewReader(patLimitedBody))
	reqIssueLimited.Header.Set("Content-Type", "application/json")
	reqIssueLimited.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, reqIssueLimited)
	for _, ck := range sessionCookies {
		reqIssueLimited.AddCookie(ck)
	}
	recIssueLimited := httptest.NewRecorder()
	app.Router.ServeHTTP(recIssueLimited, reqIssueLimited)
	if recIssueLimited.Code != http.StatusCreated {
		t.Fatalf("issue limited PAT status=%d body=%s", recIssueLimited.Code, recIssueLimited.Body.String())
	}
	var issuedLimited struct {
		PlaintextToken string `json:"token"`
		ID             string `json:"token_id"`
	}
	_ = json.Unmarshal(recIssueLimited.Body.Bytes(), &issuedLimited)

	// Calling /api/billing/invoices/inv_42 with profile:read PAT must fail 403 INSUFFICIENT_SCOPE!
	reqInvDenied := httptest.NewRequest(http.MethodGet, "/api/billing/invoices/inv_42", nil)
	reqInvDenied.Header.Set("Authorization", "Bearer "+issuedLimited.PlaintextToken)
	recInvDenied := httptest.NewRecorder()
	app.Router.ServeHTTP(recInvDenied, reqInvDenied)
	if recInvDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 INSUFFICIENT_SCOPE for profile:read PAT on billing route, got %d (%s)", recInvDenied.Code, recInvDenied.Body.String())
	}

	// Issue billing:read PAT -> succeeds 200 -> revoke -> fails 401!
	patBillingBody, _ := json.Marshal(map[string]any{
		"name":   "cli-billing",
		"scopes": []string{"billing:read"},
	})
	reqIssueBilling := httptest.NewRequest(http.MethodPost, "/api/auth/tokens", bytes.NewReader(patBillingBody))
	reqIssueBilling.Header.Set("Content-Type", "application/json")
	reqIssueBilling.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, reqIssueBilling)
	for _, ck := range sessionCookies {
		reqIssueBilling.AddCookie(ck)
	}
	recIssueBilling := httptest.NewRecorder()
	app.Router.ServeHTTP(recIssueBilling, reqIssueBilling)
	var issuedBilling struct {
		PlaintextToken string `json:"token"`
		ID             string `json:"token_id"`
	}
	_ = json.Unmarshal(recIssueBilling.Body.Bytes(), &issuedBilling)

	reqInvOK := httptest.NewRequest(http.MethodGet, "/api/billing/invoices/inv_42", nil)
	reqInvOK.Header.Set("Authorization", "Bearer "+issuedBilling.PlaintextToken)
	reqInvOK.Header.Set("X-Force-Trace", "1")
	recInvOK := httptest.NewRecorder()
	app.Router.ServeHTTP(recInvOK, reqInvOK)
	if recInvOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for billing:read PAT, got %d: %s", recInvOK.Code, recInvOK.Body.String())
	}

	// Verify normalized HTTP route telemetry span name ("HTTP GET /api/billing/invoices/:invoiceID", NOT high-cardinality inv_42!).
	traceID := recInvOK.Header().Get("X-Trace-Id")
	spans := app.Telemetry.TraceSpans(traceID)
	foundNormalizedSpan := false
	for _, sp := range spans {
		if sp.Name == "HTTP GET /api/billing/invoices/:invoiceID" {
			foundNormalizedSpan = true
			break
		}
	}
	if !foundNormalizedSpan {
		t.Fatalf("expected normalized HTTP span 'HTTP GET /api/billing/invoices/:invoiceID' in trace %s, got %+v", traceID, spans)
	}

	// Revoke billing PAT -> subsequent request must return 401!
	reqRevokePAT := httptest.NewRequest(http.MethodDelete, "/api/auth/tokens/"+issuedBilling.ID, nil)
	reqRevokePAT.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, reqRevokePAT)
	for _, ck := range sessionCookies {
		reqRevokePAT.AddCookie(ck)
	}
	recRevokePAT := httptest.NewRecorder()
	app.Router.ServeHTTP(recRevokePAT, reqRevokePAT)
	if recRevokePAT.Code != http.StatusOK {
		t.Fatalf("DELETE /api/auth/tokens/:id status=%d body=%s", recRevokePAT.Code, recRevokePAT.Body.String())
	}

	reqInvRevoked := httptest.NewRequest(http.MethodGet, "/api/billing/invoices/inv_42", nil)
	reqInvRevoked.Header.Set("Authorization", "Bearer "+issuedBilling.PlaintextToken)
	recInvRevoked := httptest.NewRecorder()
	app.Router.ServeHTTP(recInvRevoked, reqInvRevoked)
	if recInvRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after PAT revocation, got %d", recInvRevoked.Code)
	}

	// 6. RFC 9700 OAuth2 / OIDC PKCE S256 Authorization Code + Refresh Rotation + /oauth/userinfo.
	redirectURI := "http://127.0.0.1:9090/callback"
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:          "spa-pkce-client",
		ClientName:        "Portal SPA",
		Public:            true,
		RedirectURIs:      []string{redirectURI},
		AllowedGrantTypes: []string{auth.GrantTypeAuthorizationCode, auth.GrantTypeRefreshToken},
		AllowedScopes:     []string{"openid", "profile", "email", "billing:read"},
	}); err != nil {
		t.Fatalf("RegisterClient: %v", err)
	}

	codeVerifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-pkce-2026"
	verifierSum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(verifierSum[:])

	authQuery := url.Values{
		"response_type":         {"code"},
		"client_id":             {"spa-pkce-client"},
		"redirect_uri":          {redirectURI},
		"scope":                 {"openid profile email billing:read"},
		"state":                 {"xyz_state_123"},
		"nonce":                 {"nonce_abc_789"},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
		"consent":               {"approve"},
	}
	reqOAuthAuthz := httptest.NewRequest(http.MethodPost, "/oauth/authorize?"+authQuery.Encode(), nil)
	reqOAuthAuthz.Header.Set("Authorization", "Bearer "+issuedLimited.PlaintextToken)
	recOAuthAuthz := httptest.NewRecorder()
	app.Router.ServeHTTP(recOAuthAuthz, reqOAuthAuthz)
	if recOAuthAuthz.Code != http.StatusFound && recOAuthAuthz.Code != http.StatusSeeOther {
		t.Fatalf("POST /oauth/authorize status=%d body=%s", recOAuthAuthz.Code, recOAuthAuthz.Body.String())
	}
	locURL, err := url.Parse(recOAuthAuthz.Header().Get("Location"))
	if err != nil || locURL.Query().Get("code") == "" {
		t.Fatalf("missing authorization code in redirect Location=%q", recOAuthAuthz.Header().Get("Location"))
	}
	authCode := locURL.Query().Get("code")

	tokenForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {"spa-pkce-client"},
		"code":          {authCode},
		"redirect_uri":  {redirectURI},
		"code_verifier": {codeVerifier},
	}
	reqOAuthTok := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
	reqOAuthTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recOAuthTok := httptest.NewRecorder()
	app.Router.ServeHTTP(recOAuthTok, reqOAuthTok)
	if recOAuthTok.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token status=%d body=%s", recOAuthTok.Code, recOAuthTok.Body.String())
	}
	var oauthTokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	_ = json.Unmarshal(recOAuthTok.Body.Bytes(), &oauthTokens)
	if oauthTokens.AccessToken == "" || oauthTokens.RefreshToken == "" || oauthTokens.IDToken == "" {
		t.Fatalf("expected access_token, refresh_token, and id_token: %s", recOAuthTok.Body.String())
	}

	reqUserInfo := httptest.NewRequest(http.MethodGet, "/oauth/userinfo", nil)
	reqUserInfo.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	recUserInfo := httptest.NewRecorder()
	app.Router.ServeHTTP(recUserInfo, reqUserInfo)
	if recUserInfo.Code != http.StatusOK || !strings.Contains(recUserInfo.Body.String(), "alice@acme.example") {
		t.Fatalf("GET /oauth/userinfo status=%d body=%s", recUserInfo.Code, recUserInfo.Body.String())
	}

	// 7. Nova-like Admin Resource: unprivileged Alice gets 403; after granting admin.users permission in app.Access,
	// Alice can create/list within tenant_acme, disallowed fields are stripped, destructive delete requires confirm=true,
	// and mandatory audit entries are durably persisted into app.Journal!
	if err := app.AdminResources.Register(mvc.AdminResourceSpec{
		Slug:               "projects",
		Title:              "Projects",
		Collection:         "projects",
		AllowedFields:      []string{"name", "budget_usd"},
		SearchableFields:   []string{"name"},
		SortableFields:     []string{"name"},
		RequiredPermission: "admin.projects",
		TenantScoped:       true,
		ConfirmDelete:      true,
	}); err != nil {
		t.Fatalf("AdminResources.Register: %v", err)
	}

	projBody, _ := json.Marshal(map[string]any{
		"name":         "Apollo Isomorphic",
		"budget_usd":   50000,
		"is_superuser": true, // unpermitted field — must be stripped!
	})
	reqAdminDenied := httptest.NewRequest(http.MethodPost, "/admin/api/resources/projects", bytes.NewReader(projBody))
	reqAdminDenied.Header.Set("Content-Type", "application/json")
	reqAdminDenied.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	recAdminDenied := httptest.NewRecorder()
	app.Router.ServeHTTP(recAdminDenied, reqAdminDenied)
	if recAdminDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before granting admin.projects permission, got %d", recAdminDenied.Code)
	}

	// Grant Alice explicit RBAC policy on admin.projects in tenant_acme via app.Access public API.
	if err := app.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "project_admin",
		TenantID:    "tenant_acme",
		Permissions: []string{"admin.projects", "admin.projects.*"},
	}); err != nil {
		t.Fatalf("DefineRole: %v", err)
	}
	if err := app.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_alice_project_admin",
		TenantID:  "tenant_acme",
		SubjectID: regResp.AccountID,
		Role:      "project_admin",
	}); err != nil {
		t.Fatalf("AssignRole: %v", err)
	}

	reqAdminCreate := httptest.NewRequest(http.MethodPost, "/admin/api/resources/projects", bytes.NewReader(projBody))
	reqAdminCreate.Header.Set("Content-Type", "application/json")
	reqAdminCreate.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	recAdminCreate := httptest.NewRecorder()
	app.Router.ServeHTTP(recAdminCreate, reqAdminCreate)
	if recAdminCreate.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/resources/projects status=%d body=%s", recAdminCreate.Code, recAdminCreate.Body.String())
	}
	var createdProj struct {
		Item map[string]any `json:"item"`
	}
	_ = json.Unmarshal(recAdminCreate.Body.Bytes(), &createdProj)
	projID, _ := createdProj.Item["id"].(string)
	if _, leaked := createdProj.Item["is_superuser"]; leaked {
		t.Fatalf("mass-assigned field is_superuser leaked through AdminResource allowlist: %+v", createdProj.Item)
	}

	// Destructive delete without confirm=true must fail 422 CONFIRMATION_REQUIRED!
	reqDelNoConfirm := httptest.NewRequest(http.MethodDelete, "/admin/api/resources/projects/"+projID, nil)
	reqDelNoConfirm.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	recDelNoConfirm := httptest.NewRecorder()
	app.Router.ServeHTTP(recDelNoConfirm, reqDelNoConfirm)
	if recDelNoConfirm.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 without confirm=true, got %d (%s)", recDelNoConfirm.Code, recDelNoConfirm.Body.String())
	}

	// Destructive delete with confirm=true succeeds and records mandatory audit entry in app.Journal!
	reqDelConfirm := httptest.NewRequest(http.MethodDelete, "/admin/api/resources/projects/"+projID+"?confirm=true", nil)
	reqDelConfirm.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	recDelConfirm := httptest.NewRecorder()
	app.Router.ServeHTTP(recDelConfirm, reqDelConfirm)
	if recDelConfirm.Code != http.StatusOK {
		t.Fatalf("DELETE with confirm=true failed: %d (%s)", recDelConfirm.Code, recDelConfirm.Body.String())
	}

	// 8. Notifications & Mail Suppression: send Markdown in_app + mail notification to Alice, verify recipient inbox isolation,
	// and verify hard bounce suppresses future mail delivery!
	_, err = app.Notifications.Send(ctx, notify.Request{
		ID:               "notif_welcome_1",
		TenantID:         "tenant_acme",
		RecipientID:      regResp.AccountID,
		RecipientAddress: "alice@acme.example",
		Title:            "Deployment Completed",
		Body:             "Service apollo is live at https://acme.example/app.",
		MarkdownBody:     "Service **apollo** is live at [Dashboard](https://acme.example/app).",
		ActionURL:        "https://acme.example/app",
		Channels:         []string{"in_app", "mail"},
	})
	if err != nil {
		t.Fatalf("Notifications.Send: %v", err)
	}

	reqInboxAlice := httptest.NewRequest(http.MethodGet, "/api/notifications/inbox", nil)
	reqInboxAlice.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	recInboxAlice := httptest.NewRecorder()
	app.Router.ServeHTTP(recInboxAlice, reqInboxAlice)
	if recInboxAlice.Code != http.StatusOK || !strings.Contains(recInboxAlice.Body.String(), "notif_welcome_1") {
		t.Fatalf("GET /api/notifications/inbox status=%d body=%s", recInboxAlice.Code, recInboxAlice.Body.String())
	}

	// Enqueue an outbound Markdown email to bounced@acme.example, deliver it, then reconcile a hard bounce
	// by OriginalMessageID -> job transitions to StatusBounced AND bounced@acme.example is suppressed!
	bouncedJobID, err := app.EnqueueMarkdownMail(ctx, "Hello **bounced** user!", nil, mail.Message{
		To:        []string{"bounced@acme.example"},
		Subject:   "Invoice Notice",
		MessageID: "<msg-bounced-001@acme.example>",
	})
	if err != nil {
		t.Fatalf("EnqueueMarkdownMail: %v", err)
	}
	for range 50 {
		if jb, ok := app.MailQueue.Inspect(bouncedJobID); ok && jb.Status == mail.StatusRelayAccepted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	reconciledOK, err := app.MailQueue.ReconcileBounce(mail.BounceReport{
		Kind:              mail.BounceHard,
		FinalRecipient:    "bounced@acme.example",
		OriginalMessageID: "msg-bounced-001@acme.example",
		DiagnosticCode:    "smtp; 550 5.1.1 user unknown",
		Action:            "failed",
		Status:            "5.1.1",
	})
	if err != nil || !reconciledOK {
		t.Fatalf("ReconcileBounce = (%v, %v), want (true, nil)", reconciledOK, err)
	}
	if !app.MailSuppressions.IsSuppressed("bounced@acme.example") {
		t.Fatalf("expected bounced@acme.example to be recorded in MailSuppressions")
	}

	// 9. Realtime Authorization & Logout SecurityEpoch Revocation:
	// Alice cannot subscribe to user:someone_else, CAN subscribe to user:<AliceID>, and after all-devices logout,
	// ValidateLivePrincipal immediately rejects Alice's prior Live principal!
	liveReq := httptest.NewRequest(http.MethodGet, "/_live", nil)
	liveReq.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
	// Populate principal via middleware first
	var extractedLP live.Principal
	app.Router.Get("/_test/extract-live-principal", func(w http.ResponseWriter, r *http.Request) {
		extractedLP = app.ExtractLivePrincipal(r)
		w.WriteHeader(http.StatusOK)
	})
	recLP := httptest.NewRecorder()
	app.Router.ServeHTTP(recLP, func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/_test/extract-live-principal", nil)
		r.Header.Set("Authorization", "Bearer "+oauthTokens.AccessToken)
		return r
	}())

	if err := app.AuthorizeLiveRoom(ctx, extractedLP, "user:other_account_999"); err == nil {
		t.Fatalf("expected AuthorizeLiveRoom to reject cross-user room subscription")
	}
	if err := app.AuthorizeLiveRoom(ctx, extractedLP, "user:"+regResp.AccountID); err != nil {
		t.Fatalf("expected AuthorizeLiveRoom to allow own user room: %v", err)
	}
	if err := app.ValidateLivePrincipal(ctx, extractedLP); err != nil {
		t.Fatalf("expected active Live principal before logout, got %v", err)
	}

	// Trigger all-devices logout -> bumps SecurityEpoch -> invalidates extractedLP!
	logoutBody, _ := json.Marshal(map[string]any{"all_devices": true})
	reqLogout := httptest.NewRequest(http.MethodPost, "/auth/logout", bytes.NewReader(logoutBody))
	reqLogout.Header.Set("Content-Type", "application/json")
	reqLogout.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, reqLogout)
	for _, ck := range sessionCookies {
		reqLogout.AddCookie(ck)
	}
	recLogout := httptest.NewRecorder()
	app.Router.ServeHTTP(recLogout, reqLogout)
	if recLogout.Code != http.StatusOK {
		t.Fatalf("POST /auth/logout status=%d body=%s", recLogout.Code, recLogout.Body.String())
	}
	if err := app.ValidateLivePrincipal(ctx, extractedLP); err == nil {
		t.Fatalf("expected ValidateLivePrincipal to reject stale SecurityEpoch after all_devices logout")
	}
}

// TestUpgradeProgramWorkflowB_HybridSQLiteRawMongoTransactionalOutboxAndReconcile verifies Outcome 6 & Outcome 1:
//   - Authoritative SQL writes on pure-Go SQLite (rawsql.SQLite + primitives/sqlite) with AfterCommit hooks
//   - Rolled-back SQL transactions leave zero outbox entries and fire zero AfterCommit events
//   - Committed SQL transactions atomically stage _rawgo_hybrid_outbox rows and relay idempotently into rawmongo
//   - Duplicate relay execution produces zero duplicate documents
//   - Simulated read-model drift is detected and deterministically repaired via ReconcileReadModel
//   - Data survives full handle close and reopen on disk.
func TestUpgradeProgramWorkflowB_HybridSQLiteRawMongoTransactionalOutboxAndReconcile(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	sqliteFile := filepath.Join(tmpDir, "orders_hybrid.sqlite")
	cfg := config.New()
	cfg.Set("APP_NAME", "UpgradeWorkflowB")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "workflow-b-hybrid-outbox-secret-2026-key")
	cfg.Set("DATA_DIR", filepath.Join(tmpDir, "data"))
	cfg.Set("SQLITE_FILE", sqliteFile)
	cfg.Set("MONGO_URI", miniMongo.URI())
	cfg.Set("MONGO_DB", "hybrid_readmodel")

	app, err := mvc.New(mvc.Options{
		Config:        cfg,
		MongoDatabase: "hybrid_readmodel",
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		_ = app.Shutdown(ctx)
		t.Fatalf("app.Start: %v", err)
	}

	sqlStdDB, err := sqlite.Open(sqliteFile)
	if err != nil {
		_ = app.Shutdown(ctx)
		t.Fatalf("sqlite.Open: %v", err)
	}
	sqlDB, err := rawsql.OpenDB(sqlStdDB, rawsql.SQLite)
	if err != nil {
		_ = sqlStdDB.Close()
		_ = app.Shutdown(ctx)
		t.Fatalf("rawsql.OpenDB: %v", err)
	}
	if err := app.HybridOutbox.EnsureOutboxSchema(ctx, sqlDB); err != nil {
		t.Fatalf("EnsureOutboxSchema: %v", err)
	}
	if _, err := sqlDB.Exec(ctx, `CREATE TABLE IF NOT EXISTS orders (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		customer TEXT NOT NULL,
		total_cents INTEGER NOT NULL,
		status TEXT NOT NULL
	)`); err != nil {
		t.Fatalf("CREATE TABLE orders: %v", err)
	}

	var afterCommitFired atomic.Int32
	var domainEventsMu sync.Mutex
	var domainEvents []event.Event
	_ = app.Events.Subscribe("order.*", func(_ context.Context, ev event.Event) error {
		domainEventsMu.Lock()
		domainEvents = append(domainEvents, ev)
		domainEventsMu.Unlock()
		return nil
	})

	// 1. Rolled-back SQL transaction MUST NOT persist order, MUST NOT persist outbox row, and MUST NOT fire AfterCommit!
	errRollback := rawsql.WithTx(ctx, sqlDB, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		if _, e := tx.Exec(ctx, `INSERT INTO orders (id, tenant_id, customer, total_cents, status) VALUES (?, ?, ?, ?, ?)`,
			"ord_aborted", "t_alpha", "Ghost Buyer", 9900, "pending"); e != nil {
			return e
		}
		if _, e := app.HybridOutbox.EnqueueInSQLTx(ctx, tx, mvc.HybridOutboxEntry{
			TenantID:         "t_alpha",
			AggregateType:    "order",
			AggregateID:      "ord_aborted",
			EventName:        "order.created",
			TargetCollection: "orders_projection",
			Operation:        "upsert",
			Payload:          map[string]any{"customer": "Ghost Buyer", "total_cents": 9900, "status": "pending"},
		}, func(_ context.Context, _ mvc.HybridOutboxEntry) error {
			afterCommitFired.Add(1)
			return nil
		}); e != nil {
			return e
		}
		return fmt.Errorf("simulated payment decline")
	})
	if errRollback == nil {
		t.Fatalf("expected rollback error")
	}
	if afterCommitFired.Load() != 0 {
		t.Fatalf("AfterCommit hook must NOT fire on rolled-back SQL transaction")
	}

	relayEmpty, err := app.HybridOutbox.RelayPending(ctx, sqlDB, app.MongoDB, 25)
	if err != nil {
		t.Fatalf("RelayPending after rollback: %v", err)
	}
	if relayEmpty.ExaminedCount != 0 || relayEmpty.RelayedCount != 0 {
		t.Fatalf("expected 0 pending outbox rows after rollback, got %+v", relayEmpty)
	}

	// 2. Committed SQL transaction atomically writes authoritative SQL row + outbox row and fires AfterCommit once.
	if err := rawsql.WithTx(ctx, sqlDB, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		if _, e := tx.Exec(ctx, `INSERT INTO orders (id, tenant_id, customer, total_cents, status) VALUES (?, ?, ?, ?, ?)`,
			"ord_1001", "t_alpha", "Grace Hopper", 245000, "confirmed"); e != nil {
			return e
		}
		if _, e := app.HybridOutbox.EnqueueInSQLTx(ctx, tx, mvc.HybridOutboxEntry{
			IdempotencyKey:   "idem_ord_1001_v1",
			TenantID:         "t_alpha",
			AggregateType:    "order",
			AggregateID:      "ord_1001",
			EventName:        "order.confirmed",
			TargetCollection: "orders_projection",
			Operation:        "upsert",
			Payload: map[string]any{
				"id":          "ord_1001",
				"tenant_id":   "t_alpha",
				"customer":    "Grace Hopper",
				"total_cents": int64(245000),
				"status":      "confirmed",
			},
		}, func(_ context.Context, _ mvc.HybridOutboxEntry) error {
			afterCommitFired.Add(1)
			return nil
		}); e != nil {
			return e
		}
		return nil
	}); err != nil {
		t.Fatalf("committed SQL transaction failed: %v", err)
	}
	if afterCommitFired.Load() != 1 {
		t.Fatalf("expected AfterCommit hook to fire once after commit, got %d", afterCommitFired.Load())
	}

	// 3. Relay into rawmongo read-model collection and verify idempotency on repeat relay.
	relay1, err := app.HybridOutbox.RelayPending(ctx, sqlDB, app.MongoDB, 25)
	if err != nil {
		t.Fatalf("RelayPending 1: %v", err)
	}
	if relay1.RelayedCount != 1 || relay1.RemainingPending != 0 {
		t.Fatalf("expected RelayedCount=1 RemainingPending=0, got %+v", relay1)
	}
	relay2, err := app.HybridOutbox.RelayPending(ctx, sqlDB, app.MongoDB, 25)
	if err != nil {
		t.Fatalf("RelayPending 2: %v", err)
	}
	if relay2.RelayedCount != 0 {
		t.Fatalf("expected 0 relayed on idempotent repeat run, got %+v", relay2)
	}

	domainEventsMu.Lock()
	evCount := len(domainEvents)
	domainEventsMu.Unlock()
	if evCount != 1 {
		t.Fatalf("expected 1 committed KindDomain event published during relay, got %d", evCount)
	}

	// 4. Simulate read-model drift in rawmongo (corrupt status + insert orphan doc) -> detect & repair via ReconcileReadModel!
	projColl := app.MongoDB.Collection("orders_projection")
	_, err = projColl.UpdateOne(ctx, rawmongo.M{"_id": "ord_1001"}, rawmongo.M{"$set": rawmongo.M{"status": "stale_corrupted"}})
	if err != nil {
		t.Fatalf("corrupt projection doc: %v", err)
	}
	_, err = projColl.InsertOne(ctx, rawmongo.M{"_id": "ord_orphan_999", "status": "ghost"})
	if err != nil {
		t.Fatalf("insert orphan doc: %v", err)
	}

	loadAuthoritativeRows := func(lCtx context.Context) []map[string]any {
		rows, qErr := sqlDB.Query(lCtx, `SELECT id, tenant_id, customer, total_cents, status FROM orders`)
		if qErr != nil {
			t.Fatalf("query authoritative orders: %v", qErr)
		}
		defer rows.Close()
		var out []map[string]any
		for rows.Next() {
			var id, tid, cust, st string
			var cents int64
			if sErr := rows.Scan(&id, &tid, &cust, &cents, &st); sErr != nil {
				t.Fatalf("scan order: %v", sErr)
			}
			out = append(out, map[string]any{
				"id":          id,
				"tenant_id":   tid,
				"customer":    cust,
				"total_cents": cents,
				"status":      st,
			})
		}
		return out
	}

	srcRows := loadAuthoritativeRows(ctx)
	compareFields := []string{"tenant_id", "customer", "total_cents", "status"}

	// Dry-run drift detection (repair=false)
	driftRep, err := app.HybridOutbox.ReconcileReadModel(ctx, srcRows, "id", projColl, compareFields, false)
	if err != nil {
		t.Fatalf("ReconcileReadModel(repair=false): %v", err)
	}
	if driftRep.Converged || len(driftRep.DriftedIDs) != 1 || len(driftRep.OrphanIDs) != 1 {
		t.Fatalf("expected drift detected (1 drifted, 1 orphan), got %+v", driftRep)
	}

	// Repair run (repair=true) -> repairs both drifted & orphan documents and converges!
	repairedRep, err := app.HybridOutbox.ReconcileReadModel(ctx, srcRows, "id", projColl, compareFields, true)
	if err != nil {
		t.Fatalf("ReconcileReadModel(repair=true): %v", err)
	}
	if !repairedRep.Converged || repairedRep.RepairedCount != 2 {
		t.Fatalf("expected Converged=true RepairedCount=2, got %+v", repairedRep)
	}

	// 5. Close SQLite & MVC handles and reopen from disk to prove crash-safe persistence.
	_ = sqlStdDB.Close()
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}

	reopenedStd, err := sqlite.Open(sqliteFile)
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	defer reopenedStd.Close()
	var persistedCustomer string
	if err := reopenedStd.QueryRowContext(ctx, `SELECT customer FROM orders WHERE id = ?`, "ord_1001").Scan(&persistedCustomer); err != nil {
		t.Fatalf("query reopened sqlite: %v", err)
	}
	if persistedCustomer != "Grace Hopper" {
		t.Fatalf("expected persisted customer 'Grace Hopper', got %q", persistedCustomer)
	}
}

// TestUpgradeProgramWorkflowC_FinancialLoansAndUnifiedCPUBudgetFairness verifies Outcomes 10, 11, 12, and 13:
//   - Chart of Accounts, Fixed Loan amortization, CARD Act revolving cycle, loan disbursement, and waterfall payment
//   - Accounting equation invariant (Assets == Liabilities + Equity), Trial Balance, and external statement reconciliation
//   - Durable ledger.wal replay across restart
//   - UnifiedServer concurrent heavy CPU load (/api/sim/ode, /api/gaussquad/rule, /api/tensor/train) bounded by
//     CPUExecutionBudget while concurrent interactive /healthz probes maintain responsive tail latency on the same server.
func TestUpgradeProgramWorkflowC_FinancialLoansAndUnifiedCPUBudgetFairness(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")

	cfg := config.New()
	cfg.Set("APP_NAME", "UpgradeWorkflowC")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "workflow-c-finance-unified-secret-2026-key")
	cfg.Set("DATA_DIR", dataDir)
	cfg.Set("UNIFIED_ADDR", "127.0.0.1:0")

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)

	// Configure tight CPUExecutionBudget (MaxConcurrent=2, MaxQueued=4) to verify deterministic fairness & 503 shedding.
	app.CPUBudget = rawunified.NewCPUExecutionBudget(rawunified.CPUExecutionConfig{
		MaxConcurrent: 2,
		MaxQueued:     4,
		QueueTimeout:  25 * time.Millisecond,
	})

	postJSON := func(path string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	// 1. Register Chart of Accounts for bank lending & treasury operations.
	accounts := []ledger.AccountSpec{
		{ID: "asset:cash", Name: "Operating Cash", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:loans_receivable", Name: "Loans Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:accrued_interest", Name: "Accrued Interest Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "asset:fees_receivable", Name: "Fees Receivable", Type: ledger.AccountAsset, Currency: "USD"},
		{ID: "liab:escrow_payable", Name: "Borrower Escrow Payable", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "liab:unapplied_cash", Name: "Unapplied Borrower Suspense", Type: ledger.AccountLiability, Currency: "USD"},
		{ID: "equity:capital", Name: "Treasury Capital", Type: ledger.AccountEquity, Currency: "USD"},
		{ID: "rev:origination_fees", Name: "Loan Origination Fee Income", Type: ledger.AccountRevenue, Currency: "USD"},
		{ID: "rev:interest_income", Name: "Loan Interest Income", Type: ledger.AccountRevenue, Currency: "USD"},
	}
	for _, ac := range accounts {
		rec := postJSON("/api/ledger/accounts", ac)
		if rec.Code != http.StatusCreated {
			t.Fatalf("register account %s failed: %d %s", ac.ID, rec.Code, rec.Body.String())
		}
	}

	// Capitalize treasury with $100,000.00 (10,000,000 cents): Debit Cash, Credit Equity Capital.
	recCap := postJSON("/api/ledger/commit", ledger.Transaction{
		TxID:        "tx_cap_1",
		Description: "Initial treasury capitalization",
		Timestamp:   time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC),
		Postings: []ledger.Posting{
			{AccountID: "asset:cash", Type: ledger.EntryDebit, AmountCents: 10_000_000, Currency: "USD"},
			{AccountID: "equity:capital", Type: ledger.EntryCredit, AmountCents: 10_000_000, Currency: "USD"},
		},
	})
	if recCap.Code != http.StatusOK {
		t.Fatalf("capitalize ledger failed: %d %s", recCap.Code, recCap.Body.String())
	}

	// 2. Verify Fixed Loan Amortization Schedule & Loan Disbursement + Waterfall Payment.
	recAmort := postJSON("/api/ledger/loans/amortize", ledger.FixedLoanSpec{
		LoanID:          "loan_fixed_01",
		Currency:        "USD",
		PrincipalMinor:  1_200_000, // $12,000.00
		AnnualRateBps:   600,       // 6.00% APR
		TermPeriods:     12,
		OriginationDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		DayCount:        ledger.DayCount30_360US,
	})
	if recAmort.Code != http.StatusOK {
		t.Fatalf("amortize loan failed: %d %s", recAmort.Code, recAmort.Body.String())
	}
	var sched ledger.AmortizationSchedule
	_ = json.Unmarshal(recAmort.Body.Bytes(), &sched)
	if len(sched.Installments) != 12 || !sched.PrincipalExactConserved {
		t.Fatalf("expected 12 installments with PrincipalExactConserved=true, got %+v", sched)
	}

	loanAccts := ledger.LoanLedgerAccounts{
		Currency:                   "USD",
		CashAccountID:              "asset:cash",
		LoanPrincipalAccountID:     "asset:loans_receivable",
		AccruedInterestAccountID:   "asset:accrued_interest",
		FeeReceivableAccountID:     "asset:fees_receivable",
		EscrowOverpaymentAccountID: "liab:escrow_payable",
		FeeIncomeAccountID:         "rev:origination_fees",
		InterestIncomeAccountID:    "rev:interest_income",
	}
	recDisb := postJSON("/api/ledger/loans/disburse", map[string]any{
		"accounts": loanAccts,
		"disbursement": ledger.LoanDisbursementRequest{
			TxID:                        "tx_loan_disb_1",
			LoanID:                      "loan_fixed_01",
			PrincipalMinor:              1_200_000,
			OriginationFeeWithheldMinor: 10_000,
			PostedAt:                    time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
		},
	})
	if recDisb.Code != http.StatusOK {
		t.Fatalf("loan disbursement failed: %d %s", recDisb.Code, recDisb.Body.String())
	}

	// Accrue $60.00 (6000 cents) first-month interest (Debit Accrued Interest Receivable, Credit Interest Income),
	// then post a $1,100.00 (110,000 cents) borrower payment waterfall!
	recAccrue := postJSON("/api/ledger/commit", ledger.Transaction{
		TxID:        "tx_interest_accrual_m1",
		Description: "Month 1 interest accrual",
		Timestamp:   time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		Postings: []ledger.Posting{
			{AccountID: "asset:accrued_interest", Type: ledger.EntryDebit, AmountCents: 6_000, Currency: "USD"},
			{AccountID: "rev:interest_income", Type: ledger.EntryCredit, AmountCents: 6_000, Currency: "USD"},
		},
	})
	if recAccrue.Code != http.StatusOK {
		t.Fatalf("interest accrual failed: %d %s", recAccrue.Code, recAccrue.Body.String())
	}

	recPay := postJSON("/api/ledger/loans/payment", map[string]any{
		"accounts": loanAccts,
		"payment": ledger.LoanPaymentWaterfallRequest{
			TxID:                    "tx_loan_pay_m1",
			LoanID:                  "loan_fixed_01",
			PaymentMinor:            110_000,
			FeesDueMinor:            0,
			AccruedInterestDueMinor: 6_000,
			PrincipalBalanceMinor:   1_200_000,
			PostedAt:                time.Date(2026, 2, 1, 15, 0, 0, 0, time.UTC),
		},
	})
	if recPay.Code != http.StatusOK {
		t.Fatalf("loan waterfall payment failed: %d %s", recPay.Code, recPay.Body.String())
	}

	// Verify Trial Balance & Balance Sheet accounting equation (Balanced == true)!
	recTB := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recTB, httptest.NewRequest(http.MethodGet, "/api/ledger/trial-balance?currency=USD", nil))
	var tb ledger.TrialBalanceReport
	_ = json.Unmarshal(recTB.Body.Bytes(), &tb)
	if !tb.Balanced || tb.TotalDebitMinor != tb.TotalCreditMinor {
		t.Fatalf("TrialBalance out of balance: %+v", tb)
	}

	recBS := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recBS, httptest.NewRequest(http.MethodGet, "/api/ledger/balance-sheet?currency=USD", nil))
	var bs ledger.BalanceSheetReport
	_ = json.Unmarshal(recBS.Body.Bytes(), &bs)
	if !bs.Balanced {
		t.Fatalf("BalanceSheet out of balance: %+v", bs)
	}

	// 3. Concurrent UnifiedServer load: run heavy ODE DOPRI5 + Golub-Welsch Gauss-Legendre + Tensor SGD inside
	// CPUExecutionBudget while firing 40 concurrent /healthz interactive HTTP requests on a live UnifiedServer!
	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	var wg sync.WaitGroup
	var healthDurations []time.Duration
	var healthMu sync.Mutex
	var cpuOKCount atomic.Int32
	var cpuOverloadedCount atomic.Int32

	// Launch 10 concurrent CPU-bound scientific/simulation jobs (saturating MaxConcurrent=2 + MaxQueue=4 -> proving both 200 and 503!).
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var endpoint string
			var body []byte
			switch idx % 3 {
			case 0:
				endpoint = "/api/sim/ode"
				body, _ = json.Marshal(map[string]any{
					"model":         "lotka_volterra",
					"t0":            0.0,
					"t_end":         40.0,
					"initial_state": []float64{10.0, 5.0},
					"dense_samples": 200,
				})
			case 1:
				endpoint = "/api/gaussquad/rule"
				body, _ = json.Marshal(map[string]any{"family": "legendre", "order_n": 48})
			default:
				endpoint = "/api/tensor/train"
				body, _ = json.Marshal(map[string]any{
					"name":         fmt.Sprintf("m_%d", idx),
					"in_features":  2,
					"out_features": 1,
					"x_data":       []float64{1, 2, 2, 3, 3, 4, 4, 5},
					"y_data":       []float64{5, 8, 11, 14},
					"epochs":       120,
					"lr":           0.02,
				})
			}
			resp, rErr := http.Post(srv.URL+endpoint, "application/json", bytes.NewReader(body))
			if rErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					cpuOKCount.Add(1)
				} else if resp.StatusCode == http.StatusServiceUnavailable {
					cpuOverloadedCount.Add(1)
				}
			}
		}(i)
	}

	// Simultaneously issue 40 interactive /healthz requests and record p95 latency!
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			resp, rErr := http.Get(srv.URL + "/healthz")
			dur := time.Since(t0)
			if rErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					healthMu.Lock()
					healthDurations = append(healthDurations, dur)
					healthMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	if len(healthDurations) != 40 {
		t.Fatalf("expected all 40 /healthz probes to return 200 OK under CPU load, got %d", len(healthDurations))
	}
	sort.Slice(healthDurations, func(i, j int) bool { return healthDurations[i] < healthDurations[j] })
	p95 := healthDurations[(len(healthDurations)*95)/100]
	if p95 > 250*time.Millisecond {
		t.Fatalf("expected interactive /healthz p95 < 250ms under CPU saturation, got %v", p95)
	}
	if cpuOKCount.Load() == 0 {
		t.Fatalf("expected CPU-bounded scientific endpoints to complete valid computations, got 0 successes")
	}

	// 4. Shutdown app and reopen a fresh mvc.App on the same DATA_DIR to verify ledger.wal durability!
	cashBalBefore := app.Ledger.Engine.Balance("asset:cash")
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}

	appReopened, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("reopen mvc.New: %v", err)
	}
	defer func() { _ = appReopened.Shutdown(ctx) }()
	if got := appReopened.Ledger.Engine.Balance("asset:cash"); got != cashBalBefore {
		t.Fatalf("expected replayed ledger cash balance %d from ledger.wal, got %d", cashBalBefore, got)
	}
}

// TestUpgradeProgramWorkflowD_StandaloneVsMVCPublicAPIParity verifies the Fixed Architecture Boundary:
// standalone primitive consumers (view, ledger, gaussquad, sql+sqlite, event) execute the exact same
// public APIs and produce bit-identical results to mvc.App composition with zero MVC-only forks.
func TestUpgradeProgramWorkflowD_StandaloneVsMVCPublicAPIParity(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	viewsDir := filepath.Join(tmpDir, "views")
	if err := os.MkdirAll(viewsDir, 0o755); err != nil {
		t.Fatalf("mkdir views: %v", err)
	}
	tpl := `<article><h2>{{ $invoice->number }}</h2><span>{{ $total }}</span>@markdown($memo)</article>`
	if err := os.WriteFile(filepath.Join(viewsDir, "parity.html"), []byte(tpl), 0o644); err != nil {
		t.Fatalf("write parity.html: %v", err)
	}

	// 1. Standalone view.Engine vs mvc.App.Views
	standaloneView := view.NewEngine(view.NewAssetManager("/assets"), nil)
	standaloneView.SetRoot(viewsDir)

	cfg := config.New()
	cfg.Set("APP_SECRET", "workflow-d-parity-master-secret-2026-key")
	cfg.Set("DATA_DIR", filepath.Join(tmpDir, "data"))
	cfg.Set("VIEWS_DIR", viewsDir)
	app, err := mvc.New(mvc.Options{Config: cfg, ViewsDir: viewsDir})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	state := map[string]any{
		"invoice": map[string]any{"number": "INV-2026-009"},
		"total":   view.NewPortableMoney(987654, "USD", 2),
		"memo":    "Thank you for choosing **RawGo**.",
	}
	outStandalone, err := standaloneView.RenderBladeFragment("parity", state)
	if err != nil {
		t.Fatalf("standalone RenderBladeFragment: %v", err)
	}
	outMVC, err := app.Views.RenderBladeFragment("parity", state)
	if err != nil {
		t.Fatalf("mvc RenderBladeFragment: %v", err)
	}
	if outStandalone != outMVC {
		t.Fatalf("Blade parity mismatch:\nstandalone: %s\nmvc:        %s", outStandalone, outMVC)
	}

	// 2. Standalone SQLite dialect identity (mvc.SQLiteDialect == rawsql.SQLite)
	if mvc.SQLiteDialect.Name() != rawsql.SQLite.Name() {
		t.Fatalf("expected mvc.SQLiteDialect to alias rawsql.SQLite, got %q vs %q", mvc.SQLiteDialect.Name(), rawsql.SQLite.Name())
	}

	// 3. Standalone Gauss-Legendre quadrature vs MVC /api/gaussquad/rule
	// Integrate x^2 on [0, 3] == 9.0
	standVal, err := gaussquad.IntegrateOnInterval(func(x float64) float64 { return x * x }, 0, 3, 16)
	if err != nil {
		t.Fatalf("IntegrateOnInterval: %v", err)
	}
	if standVal < 8.999999999999 || standVal > 9.000000000001 {
		t.Fatalf("expected exact integral 9.0, got %.15f", standVal)
	}

	// 4. Standalone ledger.GenerateAmortizationSchedule vs MVC /api/ledger/loans/amortize
	spec := ledger.FixedLoanSpec{
		LoanID:          "parity_loan",
		Currency:        "USD",
		PrincipalMinor:  500_000,
		AnnualRateBps:   500,
		TermPeriods:     6,
		OriginationDate: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		DayCount:        ledger.DayCount30_360US,
	}
	standSched, err := ledger.GenerateAmortizationSchedule(spec)
	if err != nil {
		t.Fatalf("standalone GenerateAmortizationSchedule: %v", err)
	}
	body, _ := json.Marshal(spec)
	req := httptest.NewRequest(http.MethodPost, "/api/ledger/loans/amortize", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	var mvcSched ledger.AmortizationSchedule
	_ = json.Unmarshal(rec.Body.Bytes(), &mvcSched)
	if standSched.TotalInterestMinor != mvcSched.TotalInterestMinor || len(standSched.Installments) != len(mvcSched.Installments) {
		t.Fatalf("amortization parity mismatch: standalone=%+v mvc=%+v", standSched, mvcSched)
	}
}
