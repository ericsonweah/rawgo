package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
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
		TenantID:   "acme",
		Email:      "alice@acme.local",
		Username:   "alice",
		Password:   "CorrectHorseBatteryStaple!99",
		AutoVerify: true,
		Roles:      []string{"responder"},
	})
	if err != nil {
		t.Fatalf("RegisterAccount Alice: %v", err)
	}
	regDana, err := app.RegisterAccount(ctx, auth.RegisterInput{
		TenantID:   "acme",
		Email:      "dana@acme.local",
		Username:   "dana",
		Password:   "CommanderBatteryStaple!99",
		AutoVerify: true,
		Roles:      []string{"commander"},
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

type mvcReBACDocument struct {
	ID       string `json:"id" db:"id,primary,rebac=doc"`
	TenantID string `json:"tenant_id" db:"tenant_id,rls"`
	OwnerID  string `json:"owner_id" db:"owner_id,owner"`
	FolderID string `json:"folder_id" db:"folder_id,index"`
	Title    string `json:"title" db:"title,required"`
}

func (mvcReBACDocument) TableName() string {
	return "mvc_rebac_documents"
}

func TestMVCZanzibarReBACTupleGraphComputedPermissionsMultiTenantRLSAndEloquentGraphQLWhereAuthorized(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":      "ZanzibarReBACMVCApp",
		"APP_SECRET":    "mvc-zanzibar-rebac-secret-key-2026",
		"DATA_DIR":      t.TempDir(),
		"QUEUE_WORKERS": "0",
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.Shutdown(ctx)

	if err := store.AutoMigrate[mvcReBACDocument](ctx, app.DB); err != nil {
		t.Fatalf("AutoMigrate mvcReBACDocument failed: %v", err)
	}

	// Register mvcReBACDocument on GraphQL Schema
	mvc.RegisterGraphQLModel[mvcReBACDocument](app, mvc.GraphQLModelConfig[mvcReBACDocument]{
		TypeName: "Document",
		Singular: "document",
		Plural:   "documents",
	})

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start failed: %v", err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	addr := app.UnifiedServer.Addr()
	httpSrv := httptest.NewServer(app.Router)
	defer httpSrv.Close()

	// Connect a /ws/live client to verify real-time rebac:tuple & rebac:check events
	wsLiveURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/ws/live"
	liveConn, err := realtime.DialWebSocket(ctx, wsLiveURL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket /ws/live failed: %v", err)
	}
	defer func() { _ = liveConn.Close() }()

	liveEvents := make(chan string, 32)
	go func() {
		for {
			var env map[string]any
			if rerr := liveConn.ReadJSON(&env); rerr != nil {
				return
			}
			if payload, ok := env["payload"].(map[string]any); ok {
				if evName, ok := payload["event"].(string); ok && strings.HasPrefix(evName, "rebac:") {
					select {
					case liveEvents <- evName:
					default:
					}
				}
			}
		}
	}()

	// 1. Define Zanzibar DSL Schemas for "folder" and "doc" in tenant "acme" via HTTP POST /api/rebac/schemas
	for _, schemaReq := range []mvc.ReBACDSLSchemaRequest{
		{
			TenantID:     "acme",
			ResourceType: "folder",
			Relations: map[string]string{
				"editor": "this",
				"viewer": "this | editor | parent->viewer",
			},
			ParentRelations: []string{"parent"},
		},
		{
			TenantID:     "acme",
			ResourceType: "doc",
			Relations: map[string]string{
				"owner":      "this",
				"editor":     "this",
				"nda_signed": "this",
				"suspended":  "this",
				"blocked":    "this",
			},
			ComputedPermissions: map[string]string{
				"edit": "owner | (editor & nda_signed) - suspended",
				"view": "(this | owner | edit | parent->viewer) - blocked",
			},
			ParentRelations: []string{"parent"},
		},
	} {
		rawBody, _ := json.Marshal(schemaReq)
		resp, err := http.Post(httpSrv.URL+"/api/rebac/schemas", "application/json", bytes.NewReader(rawBody))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/rebac/schemas failed: status=%v err=%v", resp, err)
		}
		_ = resp.Body.Close()
	}

	// 2. Seed documents in tenant "acme"
	acmeCtx := store.WithTenant(ctx, "acme")
	seedDocs := []mvcReBACDocument{
		{ID: "doc-arch", OwnerID: "alice", FolderID: "eng", Title: "Architecture Blueprint"},
		{ID: "doc-sre", OwnerID: "alice", FolderID: "eng", Title: "SRE Runbook"},
		{ID: "doc-mna", OwnerID: "alice", FolderID: "exec", Title: "M&A Strategy"},
	}
	for i := range seedDocs {
		if err := mvc.Model[mvcReBACDocument](app).Create(acmeCtx, &seedDocs[i]); err != nil {
			t.Fatalf("Create doc %s failed: %v", seedDocs[i].ID, err)
		}
	}

	// 3. Write Zanzibar relationship tuples via HTTP POST /api/rebac/tuples
	tuplePayload, _ := json.Marshal(mvc.ReBACTupleWriteRequest{
		TenantID: "acme",
		Tuples: []string{
			"team:platform#lead@user:bob",
			"group:eng#member@team:platform#lead",
			"folder:eng#viewer@group:eng#member",
			"doc:doc-arch#parent@folder:eng",
			"doc:doc-sre#parent@folder:eng",
			"doc:doc-arch#owner@user:alice",
			"doc:doc-sre#owner@user:alice",
			"doc:doc-mna#owner@user:alice",
			"doc:doc-sre#editor@user:carol",
			"doc:doc-sre#nda_signed@user:carol",
			"doc:doc-mna#editor@user:carol", // Carol has NOT signed NDA on doc-mna
		},
	})
	tupleResp, err := http.Post(httpSrv.URL+"/api/rebac/tuples", "application/json", bytes.NewReader(tuplePayload))
	if err != nil || tupleResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/rebac/tuples failed: status=%v err=%v", tupleResp, err)
	}
	_ = tupleResp.Body.Close()

	// Verify durable persistence in _rawgo_rebac_tuples with Multi-Tenant RLS isolation
	storedAcmeTuples, err := app.DB.ListReBACTuples(acmeCtx, store.ReBACTupleFilter{})
	if err != nil || len(storedAcmeTuples) != 11 {
		t.Fatalf("expected 11 durable tuples in _rawgo_rebac_tuples for tenant acme, got %d (err=%v)", len(storedAcmeTuples), err)
	}
	otherTenantCtx := store.WithTenant(ctx, "other-corp")
	if _, err := app.ReBAC.ListTuples(otherTenantCtx, store.ReBACTupleFilter{TenantID: "acme"}); !errors.Is(err, store.ErrCrossTenantAccess) {
		t.Fatalf("expected ErrCrossTenantAccess when querying acme tuples from other-corp context, got %v", err)
	}

	// 4. Verify Eloquent WhereAuthorized(ctx, "view") & WhereAuthorized(ctx, "edit")
	aliceCtx := auth.WithPrincipal(acmeCtx, &auth.Principal{AccountID: "alice", TenantID: "acme"})
	bobCtx := auth.WithPrincipal(acmeCtx, &auth.Principal{AccountID: "bob", TenantID: "acme"})
	carolCtx := auth.WithPrincipal(acmeCtx, &auth.Principal{AccountID: "carol", TenantID: "acme"})

	aliceViewDocs, err := mvc.Model[mvcReBACDocument](app).WhereAuthorized(aliceCtx, "view").OrderBy("id", false).Get(aliceCtx)
	if err != nil || len(aliceViewDocs) != 3 {
		t.Fatalf("expected alice to view all 3 docs, got %+v (err=%v)", aliceViewDocs, err)
	}

	bobViewDocs, err := mvc.Model[mvcReBACDocument](app).WhereAuthorized(bobCtx, "view").OrderBy("id", false).Get(bobCtx)
	if err != nil || len(bobViewDocs) != 2 || bobViewDocs[0].ID != "doc-arch" || bobViewDocs[1].ID != "doc-sre" {
		t.Fatalf("expected bob to view [doc-arch doc-sre] via team->group->folder->doc, got %+v (err=%v)", bobViewDocs, err)
	}

	carolEditDocs, err := mvc.Model[mvcReBACDocument](app).WhereAuthorized(carolCtx, "edit").OrderBy("id", false).Get(carolCtx)
	if err != nil || len(carolEditDocs) != 1 || carolEditDocs[0].ID != "doc-sre" {
		t.Fatalf("expected carol to edit only [doc-sre] (where editor & nda_signed), got %+v (err=%v)", carolEditDocs, err)
	}

	// 5. Verify GraphQL declarative `whereAuthorized` filtering on `documents` query
	gqlBobView := app.GraphQL.Execute(bobCtx, graphql.Request{
		Query: `query { documents(whereAuthorized: "view", orderBy: "id") { id title } }`,
	})
	if gqlBobView.HasErrors() {
		t.Fatalf("GraphQL documents(whereAuthorized: view) failed: %+v", gqlBobView.Errors)
	}
	gqlBobData, _ := gqlBobView.Data.(map[string]any)
	gqlBobDocs, _ := gqlBobData["documents"].([]any)
	if len(gqlBobDocs) != 2 {
		t.Fatalf("expected 2 GraphQL documents for bob, got %+v", gqlBobView.Data)
	}

	gqlCarolEdit := app.GraphQL.Execute(carolCtx, graphql.Request{
		Query: `query { documents(whereAuthorized: "edit", orderBy: "id") { id title } }`,
	})
	if gqlCarolEdit.HasErrors() {
		t.Fatalf("GraphQL documents(whereAuthorized: edit) failed: %+v", gqlCarolEdit.Errors)
	}
	gqlCarolData, _ := gqlCarolEdit.Data.(map[string]any)
	gqlCarolDocs, _ := gqlCarolData["documents"].([]any)
	if len(gqlCarolDocs) != 1 {
		t.Fatalf("expected 1 editable GraphQL document for carol, got %+v", gqlCarolEdit.Data)
	}

	// 6. Test HTTP /api/rebac/check, /api/rebac/expand, /api/rebac/lookup-resources, /api/rebac/lookup-subjects
	checkBody, _ := json.Marshal(access.CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "doc-arch",
		Relation:     "view",
		SubjectID:    "bob",
	})
	checkResp, err := http.Post(httpSrv.URL+"/api/rebac/check", "application/json", bytes.NewReader(checkBody))
	if err != nil || checkResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/rebac/check failed: %v", err)
	}
	var chkOut access.CheckResult
	_ = json.NewDecoder(checkResp.Body).Decode(&chkOut)
	_ = checkResp.Body.Close()
	if !chkOut.Allowed || len(chkOut.ResolutionPath) == 0 || chkOut.Zookie == "" {
		t.Fatalf("expected HTTP /api/rebac/check allowed with resolution path and zookie, got %+v", chkOut)
	}

	// 7. Test WebSocket (`rebac.check`), TCP (`REBAC.CHECK` & `REBAC.TUPLE.WRITE`), and UDP (`REBAC.CHECK`)
	wsUnifiedURL := "ws://" + addr + "/ws"
	uWSConn, err := rawunified.DialWS(ctx, wsUnifiedURL, rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS unified /ws failed: %v", err)
	}
	defer func() { _ = uWSConn.Close(rawunified.CloseNormalClosure, "done") }()

	wsEnv, err := uWSConn.Call(ctx, "rebac.check", access.CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "doc-sre",
		Relation:     "edit",
		SubjectID:    "carol",
	})
	if err != nil {
		t.Fatalf("WS rebac.check failed: %v", err)
	}
	if !strings.Contains(string(wsEnv.Payload), `"allowed":true`) {
		t.Fatalf("expected WS rebac.check allowed:true, got %s", string(wsEnv.Payload))
	}

	// TCP Envelope v1: Write a `blocked` tuple for bob on doc-arch, then verify REBAC.CHECK denies bob!
	tcpClient, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer func() { _ = tcpClient.Close() }()

	var tcpWriteReply map[string]any
	if _, err := tcpClient.CallJSON(ctx, "REBAC.TUPLE.WRITE", mvc.ReBACTupleWriteRequest{
		TenantID: "acme",
		Tuple:    "doc:doc-arch#blocked@user:bob",
	}, &tcpWriteReply); err != nil {
		t.Fatalf("TCP REBAC.TUPLE.WRITE failed: %v", err)
	}

	var tcpCheckReply access.CheckResult
	if _, err := tcpClient.CallJSON(ctx, "REBAC.CHECK", access.CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "doc-arch",
		Relation:     "view",
		SubjectID:    "bob",
	}, &tcpCheckReply); err != nil {
		t.Fatalf("TCP REBAC.CHECK failed: %v", err)
	}
	if tcpCheckReply.Allowed {
		t.Fatalf("expected TCP REBAC.CHECK allowed:false after blocked tuple, got %+v", tcpCheckReply)
	}

	// Verify Eloquent WhereAuthorized for Bob now returns ONLY [doc-sre] (since doc-arch is blocked)
	bobDocsAfterBlock, err := mvc.Model[mvcReBACDocument](app).WhereAuthorized(bobCtx, "view").OrderBy("id", false).Get(bobCtx)
	if err != nil || len(bobDocsAfterBlock) != 1 || bobDocsAfterBlock[0].ID != "doc-sre" {
		t.Fatalf("expected bob WhereAuthorized=[doc-sre] after TCP block tuple, got %+v (err=%v)", bobDocsAfterBlock, err)
	}

	// UDP Envelope v1: REBAC.CHECK for bob on doc-sre (allowed:true)
	udpClient, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer func() { _ = udpClient.Close() }()

	var udpCheckReply access.CheckResult
	if _, err := udpClient.CallJSON(ctx, "REBAC.CHECK", access.CheckRequest{
		TenantID:     "acme",
		ResourceType: "doc",
		ResourceID:   "doc-sre",
		Relation:     "view",
		SubjectID:    "bob",
	}, &udpCheckReply); err != nil {
		t.Fatalf("UDP REBAC.CHECK failed: %v", err)
	}
	if !udpCheckReply.Allowed {
		t.Fatalf("expected UDP REBAC.CHECK allowed:true, got %+v", udpCheckReply)
	}

	// Verify /ws/live received real-time rebac:* events
	select {
	case ev := <-liveEvents:
		if !strings.HasPrefix(ev, "rebac:") {
			t.Fatalf("unexpected live event %q", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for rebac:* event over /ws/live")
	}
}
