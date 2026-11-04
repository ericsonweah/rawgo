package access

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type failingStore struct {
	epoch uint64
	err   error
}

func (f *failingStore) Epoch(_ context.Context) (uint64, error) {
	if f.err != nil {
		return 0, f.err
	}
	return f.epoch, nil
}

func (f *failingStore) Snapshot(_ context.Context, tenantID string) (*TenantSnapshot, uint64, error) {
	if f.err != nil {
		return nil, 0, f.err
	}
	return newEmptyTenantSnapshot(tenantID, f.epoch), f.epoch, nil
}

func TestNegativeAndFailClosed_UnauthenticatedMalformedStoreFailureAndContext(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	// 1. Malformed policy documents are rejected before deployment
	malformedDocs := []string{
		`{invalid-json`,
		`{"version": "2026-11", "rules": [{"id": "", "effect": "allow", "actions": ["read"]}]}`,
		`{"version": "2026-11", "rules": [{"id": "r1", "effect": "maybe", "actions": ["read"]}]}`,
		`{"version": "2026-11", "rules": [{"id": "r1", "effect": "allow", "actions": []}]}`,
		`{"version": "2026-11", "rules": [{"id": "r1", "effect": "allow", "actions": ["read"]}, {"id": "r1", "effect": "deny", "actions": ["read"]}]}`,
		`{"version": "2026-11", "rules": [{"id": "r1", "effect": "allow", "actions": ["read"], "conditions": [{"field": "invalid.field", "op": "eq", "value": "x"}]}]}`,
	}
	for i, raw := range malformedDocs {
		if _, err := ParsePolicyDocument([]byte(raw)); !errors.Is(err, ErrPolicyMalformed) {
			t.Fatalf("case %d: expected ErrPolicyMalformed for %s, got %v", i, raw, err)
		}
	}

	// 2. Unauthenticated or invalid requests fail closed, and panicking AuditHook is recovered
	eng := NewEngine(Config{
		Store:       store,
		EnableCache: true,
		AuditHook: func(_ context.Context, _ Decision) {
			// Intentional panic in AuditHook to verify Engine recovers safely and still enforces the decision
			panic("audit hook boom")
		},
	})

	decAnon := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: ""},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "1"},
	})
	if decAnon.Allowed || decAnon.Reason != ReasonDeniedUnauthenticated || !errors.Is(decAnon.Err, ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated, got dec=%+v", decAnon)
	}

	decMissingAction := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "usr_1"},
		Action:   "",
		Resource: Resource{Type: "doc", ID: "1"},
	})
	if decMissingAction.Allowed || decMissingAction.Reason != ReasonEvaluationError || !errors.Is(decMissingAction.Err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on empty action, got dec=%+v", decMissingAction)
	}

	// 3. Canceled context fails closed before evaluation
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	decCanceled := eng.Evaluate(canceledCtx, Request{
		Subject:  Subject{ID: "usr_1"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "1"},
	})
	if decCanceled.Allowed || decCanceled.Reason != ReasonEvaluationError || decCanceled.Err == nil {
		t.Fatalf("expected fail-closed on canceled context, got dec=%+v", decCanceled)
	}

	// 4. Failing store fails closed and NEVER caches errors
	fStore := &failingStore{epoch: 1, err: errors.New("db connection refused")}
	failEngine := NewEngine(Config{
		Store:       fStore,
		EnableCache: true,
	})
	decStoreErr := failEngine.Evaluate(ctx, Request{
		Subject:  Subject{ID: "usr_1"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "1"},
	})
	if decStoreErr.Allowed || decStoreErr.Reason != ReasonEvaluationError || !errors.Is(decStoreErr.Err, ErrStoreUnavailable) {
		t.Fatalf("expected ErrStoreUnavailable on store failure, got dec=%+v", decStoreErr)
	}
	if stats := failEngine.CacheStats(); stats.Hits != 0 {
		t.Fatalf("expected 0 cache hits after store error, got %+v", stats)
	}

	// 5. Custom PolicyFunc error fails closed and is not cached
	eng.RegisterPolicy("doc", "doc.read", func(_ context.Context, _ Request) (Effect, string, error) {
		return EffectError, "", errors.New("external attribute provider timeout")
	})
	decPolicyErr := eng.Evaluate(ctx, Request{
		Subject:  Subject{ID: "usr_1"},
		Action:   "doc.read",
		Resource: Resource{Type: "doc", ID: "1"},
	})
	if decPolicyErr.Allowed || decPolicyErr.Reason != ReasonEvaluationError || !errors.Is(decPolicyErr.Err, ErrEvaluationFailed) {
		t.Fatalf("expected ErrEvaluationFailed on policy error, got dec=%+v", decPolicyErr)
	}
}

func TestDeclarativePolicyDocumentAndABACConditions(t *testing.T) {
	ctx := context.Background()
	eng := DefaultEngine()

	docJSON := []byte(`{
		"version": "2026-11",
		"tenant_id": "acme",
		"rules": [
			{
				"id": "allow-dept-matching-docs",
				"effect": "allow",
				"roles": ["analyst"],
				"actions": ["report.read"],
				"resource_types": ["report"],
				"conditions": [
					{"field": "resource.department", "op": "eq_subject_attr", "value": "department"},
					{"field": "resource.classification", "op": "in", "values": ["public", "internal"]}
				]
			},
			{
				"id": "deny-embargoed-reports",
				"effect": "deny",
				"actions": ["report.*"],
				"resource_types": ["report"],
				"conditions": [
					{"field": "resource.embargoed", "op": "eq", "value": "true"}
				]
			}
		]
	}`)
	doc, err := ParsePolicyDocument(docJSON)
	if err != nil {
		t.Fatalf("ParsePolicyDocument failed: %v", err)
	}
	if err := eng.SetPolicyDocument(ctx, *doc); err != nil {
		t.Fatalf("SetPolicyDocument failed: %v", err)
	}

	analystFinance := Subject{
		ID:       "usr_fin",
		TenantID: "acme",
		Roles:    []string{"analyst"},
		Attributes: map[string]string{
			"department": "finance",
		},
	}

	// 1. Matching department ("finance") + classification ("internal") -> Allowed
	finReport := Resource{
		Type:     "report",
		ID:       "rep_q3",
		TenantID: "acme",
		Attributes: map[string]string{
			"department":     "finance",
			"classification": "internal",
		},
	}
	decAllow := eng.Evaluate(ctx, Request{
		Subject:  analystFinance,
		Action:   "report.read",
		Resource: finReport,
	})
	if !decAllow.Allowed || decAllow.Reason != ReasonAllowedByPolicy || decAllow.MatchedRule != "policy_rule:allow:allow-dept-matching-docs" {
		t.Fatalf("expected ABAC allow rule to match, got %s", decAllow)
	}

	// 2. Embargoed report -> Explicit deny overrides allow rule!
	embargoedReport := Resource{
		Type:     "report",
		ID:       "rep_mna",
		TenantID: "acme",
		Attributes: map[string]string{
			"department":     "finance",
			"classification": "internal",
			"embargoed":      "true",
		},
	}
	decEmbargo := eng.Evaluate(ctx, Request{
		Subject:  analystFinance,
		Action:   "report.read",
		Resource: embargoedReport,
	})
	if decEmbargo.Allowed || decEmbargo.Reason != ReasonDeniedByExplicitRule || decEmbargo.MatchedRule != "policy_rule:deny:deny-embargoed-reports" {
		t.Fatalf("expected embargo deny rule to override allow, got %s", decEmbargo)
	}

	// 3. Missing attribute ("department" omitted on resource) -> fails closed
	missingAttrReport := Resource{
		Type:     "report",
		ID:       "rep_unknown",
		TenantID: "acme",
		Attributes: map[string]string{
			"classification": "internal",
		},
	}
	if eng.Can(ctx, analystFinance, "report.read", missingAttrReport) {
		t.Fatalf("expected missing required attribute to fail closed")
	}
}

func TestBatchAndCollectionFiltering(t *testing.T) {
	ctx := context.Background()
	eng := DefaultEngine()

	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "project-viewer",
		TenantID:    "acme",
		Permissions: []string{"doc.read"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-alice-alpha",
		TenantID:  "acme",
		SubjectID: "usr_alice",
		Role:      "project-viewer",
		Scope:     "org:acme/project:alpha",
	})
	_ = eng.AllowOwnerActions("doc", "doc.read", "doc.write")

	type DocRecord struct {
		ID       string
		TenantID string
		Scope    string
		OwnerID  string
		Secret   string
	}

	records := []DocRecord{
		{ID: "doc_alpha_1", TenantID: "acme", Scope: "org:acme/project:alpha", OwnerID: "usr_other", Secret: "visible-alpha"},
		{ID: "doc_beta_1", TenantID: "acme", Scope: "org:acme/project:beta", OwnerID: "usr_other", Secret: "hidden-beta"},
		{ID: "doc_owned_beta", TenantID: "acme", Scope: "org:acme/project:beta", OwnerID: "usr_alice", Secret: "visible-owned"},
		{ID: "doc_other_tenant", TenantID: "globex", Scope: "org:globex/project:alpha", OwnerID: "usr_alice", Secret: "hidden-tenant"},
	}

	alice := Subject{ID: "usr_alice", TenantID: "acme"}
	visible, err := FilterAuthorized(ctx, eng, alice, "doc.read", records, func(d DocRecord) Resource {
		return Resource{
			Type:     "doc",
			ID:       d.ID,
			TenantID: d.TenantID,
			Scope:    d.Scope,
			OwnerID:  d.OwnerID,
		}
	})
	if err != nil {
		t.Fatalf("FilterAuthorized failed: %v", err)
	}
	if len(visible) != 2 || visible[0].ID != "doc_alpha_1" || visible[1].ID != "doc_owned_beta" {
		t.Fatalf("expected exactly [doc_alpha_1, doc_owned_beta], got %+v", visible)
	}

	// Verify EvaluateBatch preserves order and decisions
	reqs := make([]Request, len(records))
	for i, r := range records {
		reqs[i] = Request{
			Subject: alice,
			Action:  "doc.read",
			Resource: Resource{
				Type:     "doc",
				ID:       r.ID,
				TenantID: r.TenantID,
				Scope:    r.Scope,
				OwnerID:  r.OwnerID,
			},
		}
	}
	batchDecs, err := eng.EvaluateBatch(ctx, reqs)
	if err != nil {
		t.Fatalf("EvaluateBatch failed: %v", err)
	}
	if len(batchDecs) != 4 || !batchDecs[0].Allowed || batchDecs[1].Allowed || !batchDecs[2].Allowed || batchDecs[3].Allowed {
		t.Fatalf("unexpected EvaluateBatch results: %+v", batchDecs)
	}
}

func TestHTTPMiddleware_AuthenticationVsAuthorizationAndAdminProtection(t *testing.T) {
	ctx := context.Background()
	eng := DefaultEngine()

	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "billing-viewer",
		TenantID:    "acme",
		Permissions: []string{"invoice.read"},
	})
	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "security-admin",
		TenantID:    "acme",
		Permissions: []string{"access.admin", "invoice.*"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-viewer",
		TenantID:  "acme",
		SubjectID: "usr_viewer",
		Role:      "billing-viewer",
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-admin",
		TenantID:  "acme",
		SubjectID: "usr_admin",
		Role:      "security-admin",
	})

	subjectExtractor := func(r *http.Request) (Subject, bool) {
		uid := r.Header.Get("X-User-ID")
		if uid == "" {
			return Subject{}, false
		}
		return Subject{
			ID:       uid,
			TenantID: r.Header.Get("X-Tenant-ID"),
		}, true
	}

	mux := http.NewServeMux()
	mux.Handle("DELETE /invoices/{id}", RequireActionMiddleware(
		eng,
		"invoice.delete",
		func(r *http.Request) (Resource, error) {
			return Resource{
				Type:     "invoice",
				ID:       r.PathValue("id"),
				TenantID: r.Header.Get("X-Tenant-ID"),
			}, nil
		},
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subj := MustSubjectFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":     "deleted",
			"deleted_by": subj.ID,
		})
	})))

	mux.Handle("POST /admin/roles", RequireAdminMiddleware(
		eng,
		"access.admin",
	)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})))

	handler := SubjectMiddleware(subjectExtractor)(mux)

	// 1. Unauthenticated request -> 401 Unauthorized
	reqUnauth := httptest.NewRequest(http.MethodDelete, "/invoices/inv_1", nil)
	recUnauth := httptest.NewRecorder()
	handler.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated request, got %d (%s)", recUnauth.Code, recUnauth.Body.String())
	}

	// 2. Authenticated viewer attempting DELETE -> 403 Forbidden with safe JSON explanation
	reqForbidden := httptest.NewRequest(http.MethodDelete, "/invoices/inv_1", nil)
	reqForbidden.Header.Set("X-User-ID", "usr_viewer")
	reqForbidden.Header.Set("X-Tenant-ID", "acme")
	recForbidden := httptest.NewRecorder()
	handler.ServeHTTP(recForbidden, reqForbidden)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized viewer, got %d (%s)", recForbidden.Code, recForbidden.Body.String())
	}
	var errResp map[string]any
	if err := json.Unmarshal(recForbidden.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("failed to decode error JSON: %v", err)
	}
	if errResp["allowed"] != false || errResp["reason"] != string(ReasonDeniedByDefault) {
		t.Fatalf("unexpected error JSON response: %+v", errResp)
	}

	// 3. Authenticated viewer attempting admin route -> 403 Forbidden
	reqAdminDenied := httptest.NewRequest(http.MethodPost, "/admin/roles?tenant_id=acme", nil)
	reqAdminDenied.Header.Set("X-User-ID", "usr_viewer")
	reqAdminDenied.Header.Set("X-Tenant-ID", "acme")
	recAdminDenied := httptest.NewRecorder()
	handler.ServeHTTP(recAdminDenied, reqAdminDenied)
	if recAdminDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on admin route for viewer, got %d", recAdminDenied.Code)
	}

	// 4. Authenticated security-admin attempting DELETE and admin route -> 200 OK & 201 Created
	reqAllowed := httptest.NewRequest(http.MethodDelete, "/invoices/inv_1", nil)
	reqAllowed.Header.Set("X-User-ID", "usr_admin")
	reqAllowed.Header.Set("X-Tenant-ID", "acme")
	recAllowed := httptest.NewRecorder()
	handler.ServeHTTP(recAllowed, reqAllowed)
	if recAllowed.Code != http.StatusOK {
		t.Fatalf("expected 200 for security-admin delete, got %d (%s)", recAllowed.Code, recAllowed.Body.String())
	}

	reqAdminAllowed := httptest.NewRequest(http.MethodPost, "/admin/roles?tenant_id=acme", nil)
	reqAdminAllowed.Header.Set("X-User-ID", "usr_admin")
	reqAdminAllowed.Header.Set("X-Tenant-ID", "acme")
	recAdminAllowed := httptest.NewRecorder()
	handler.ServeHTTP(recAdminAllowed, reqAdminAllowed)
	if recAdminAllowed.Code != http.StatusCreated {
		t.Fatalf("expected 201 for security-admin on admin route, got %d", recAdminAllowed.Code)
	}
}

func TestWorkflows_OperationGuardQueuedJobAndStreamRevocation(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(Config{
		Store:       NewMemoryStore(),
		EnableCache: true,
		CacheTTL:    30 * time.Second,
	})

	_ = eng.DefineRole(ctx, RoleDefinition{
		Name:        "ops-engineer",
		TenantID:    "acme",
		Permissions: []string{"deployment.trigger", "telemetry.stream"},
	})
	_ = eng.AssignRole(ctx, RoleAssignment{
		ID:        "ra-ops",
		TenantID:  "acme",
		SubjectID: "usr_ops",
		Role:      "ops-engineer",
	})

	opsSub := Subject{ID: "usr_ops", TenantID: "acme"}
	deployRes := Resource{Type: "deployment", ID: "dep_prod_1", TenantID: "acme"}

	// Live loader resolves Subject from current store state
	liveLoader := func(_ context.Context, tenantID, subjectID string) (Subject, error) {
		return Subject{ID: subjectID, TenantID: tenantID}, nil
	}

	// 1. OperationGuard protects service/CLI operation
	guard := NewOperationGuard(eng)
	executed := false
	err := guard.Execute(ctx, Request{
		Subject:  opsSub,
		Action:   "deployment.trigger",
		Resource: deployRes,
	}, func(_ context.Context, dec Decision) error {
		executed = dec.Allowed
		return nil
	})
	if err != nil || !executed {
		t.Fatalf("expected OperationGuard.Execute to succeed, got executed=%v err=%v", executed, err)
	}

	// 2. QueuedJobAccess: authorize at enqueue time, then revoke before worker execution
	jobAccess, err := guard.AuthorizeEnqueue(ctx, opsSub, "deployment.trigger", deployRes)
	if err != nil {
		t.Fatalf("AuthorizeEnqueue failed: %v", err)
	}

	// Open a long-lived telemetry stream before revocation
	streamRes := Resource{Type: "telemetry", ID: "cluster_main", TenantID: "acme"}
	stream, err := OpenStream(ctx, eng, opsSub, "telemetry.stream", streamRes, liveLoader)
	if err != nil {
		t.Fatalf("OpenStream failed: %v", err)
	}
	if err := stream.Revalidate(ctx); err != nil {
		t.Fatalf("initial stream.Revalidate failed: %v", err)
	}

	// Now revoke ops-engineer role from usr_ops
	if err := eng.RevokeRole(ctx, "acme", "usr_ops", "ops-engineer", "*"); err != nil {
		t.Fatalf("RevokeRole failed: %v", err)
	}

	// Background worker must re-verify and refuse to run the queued job!
	workerRan := false
	err = guard.AuthorizeAndRunWorker(ctx, jobAccess, liveLoader, func(_ context.Context, _ Decision) error {
		workerRan = true
		return nil
	})
	if !errors.Is(err, ErrAccessDenied) || workerRan {
		t.Fatalf("expected background worker to fail closed after role revocation, got workerRan=%v err=%v", workerRan, err)
	}

	// Long-lived stream Revalidate must immediately fail closed!
	if err := stream.Revalidate(ctx); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected stream.Revalidate to fail with ErrAccessDenied after role revocation, got %v", err)
	}
}
