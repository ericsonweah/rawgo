package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/access"
)

func TestStandaloneShowcaseEndToEnd(t *testing.T) {
	app, err := NewShowcaseApp()
	if err != nil {
		t.Fatalf("NewShowcaseApp failed: %v", err)
	}
	h := app.Handler()

	// 1. Alice (editor in org:acme/project:alpha + owner of doc_beta_alice_owned) lists documents
	reqAliceList := httptest.NewRequest(http.MethodGet, "/api/documents", nil)
	reqAliceList.Header.Set("X-User-ID", "usr_alice")
	reqAliceList.Header.Set("X-Tenant-ID", "acme")
	recAliceList := httptest.NewRecorder()
	h.ServeHTTP(recAliceList, reqAliceList)
	if recAliceList.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for Alice list, got %d (%s)", recAliceList.Code, recAliceList.Body.String())
	}
	var aliceResp struct {
		Count     int        `json:"count"`
		Documents []Document `json:"documents"`
	}
	if err := json.Unmarshal(recAliceList.Body.Bytes(), &aliceResp); err != nil {
		t.Fatalf("decode Alice response: %v", err)
	}
	// Alice should see doc_alpha (scoped role) and doc_beta_alice_owned (ownership), but NOT doc_shared or doc_globex
	if aliceResp.Count != 2 {
		t.Fatalf("expected Alice to see 2 documents, got %d (%+v)", aliceResp.Count, aliceResp.Documents)
	}

	// 2. Bob (viewer on folder_architecture via ReBAC) lists documents
	reqBobList := httptest.NewRequest(http.MethodGet, "/api/documents", nil)
	reqBobList.Header.Set("X-User-ID", "usr_bob")
	reqBobList.Header.Set("X-Tenant-ID", "acme")
	recBobList := httptest.NewRecorder()
	h.ServeHTTP(recBobList, reqBobList)
	if recBobList.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for Bob list, got %d", recBobList.Code)
	}
	var bobResp struct {
		Count     int        `json:"count"`
		Documents []Document `json:"documents"`
	}
	_ = json.Unmarshal(recBobList.Body.Bytes(), &bobResp)
	if bobResp.Count != 1 || bobResp.Documents[0].ID != "doc_shared" {
		t.Fatalf("expected Bob to see only doc_shared via ReBAC folder relation, got %+v", bobResp.Documents)
	}

	// 3. Bob attempts to write to doc_shared -> 403 Forbidden (only viewer)
	reqBobWrite := httptest.NewRequest(http.MethodPost, "/api/documents/doc_shared/write", nil)
	reqBobWrite.Header.Set("X-User-ID", "usr_bob")
	reqBobWrite.Header.Set("X-Tenant-ID", "acme")
	recBobWrite := httptest.NewRecorder()
	h.ServeHTTP(recBobWrite, reqBobWrite)
	if recBobWrite.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for Bob write, got %d", recBobWrite.Code)
	}

	// 4. Alice attempts admin grant endpoint -> 403 Forbidden; Admin succeeds -> 201 Created
	grantBody, _ := json.Marshal(access.PermissionGrant{
		ID:           "grant-bob-write-shared",
		TenantID:     "acme",
		SubjectID:    "usr_bob",
		Permission:   "document.write",
		Effect:       access.EffectAllow,
		ResourceType: "document",
		ResourceID:   "doc_shared",
	})
	reqAliceAdmin := httptest.NewRequest(http.MethodPost, "/api/admin/grants?tenant_id=acme", bytes.NewReader(grantBody))
	reqAliceAdmin.Header.Set("X-User-ID", "usr_alice")
	reqAliceAdmin.Header.Set("X-Tenant-ID", "acme")
	recAliceAdmin := httptest.NewRecorder()
	h.ServeHTTP(recAliceAdmin, reqAliceAdmin)
	if recAliceAdmin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for Alice on admin route, got %d", recAliceAdmin.Code)
	}

	reqAdminGrant := httptest.NewRequest(http.MethodPost, "/api/admin/grants?tenant_id=acme", bytes.NewReader(grantBody))
	reqAdminGrant.Header.Set("X-User-ID", "usr_admin")
	reqAdminGrant.Header.Set("X-Tenant-ID", "acme")
	recAdminGrant := httptest.NewRecorder()
	h.ServeHTTP(recAdminGrant, reqAdminGrant)
	if recAdminGrant.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for usr_admin grant, got %d (%s)", recAdminGrant.Code, recAdminGrant.Body.String())
	}

	// Now Bob can write to doc_shared
	reqBobWriteAfter := httptest.NewRequest(http.MethodPost, "/api/documents/doc_shared/write", nil)
	reqBobWriteAfter.Header.Set("X-User-ID", "usr_bob")
	reqBobWriteAfter.Header.Set("X-Tenant-ID", "acme")
	recBobWriteAfter := httptest.NewRecorder()
	h.ServeHTTP(recBobWriteAfter, reqBobWriteAfter)
	if recBobWriteAfter.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for Bob write after direct grant, got %d (%s)", recBobWriteAfter.Code, recBobWriteAfter.Body.String())
	}

	// 5. Verify shared OperationGuard for background job enqueue + worker revocation check
	ctx := context.Background()
	aliceSub := access.Subject{ID: "usr_alice", TenantID: "acme"}
	alphaDocRes := app.docResource(app.documents["doc_alpha"])

	jobAccess, err := app.Guard.AuthorizeEnqueue(ctx, aliceSub, "document.export", alphaDocRes)
	if err != nil {
		t.Fatalf("AuthorizeEnqueue failed: %v", err)
	}

	// Revoke Alice's editor role before the worker runs
	_ = app.Engine.RevokeRole(ctx, "acme", "usr_alice", "editor", "org:acme/project:alpha")

	err = app.Guard.AuthorizeAndRunWorker(ctx, jobAccess, func(_ context.Context, tenantID, subjectID string) (access.Subject, error) {
		return access.Subject{ID: subjectID, TenantID: tenantID}, nil
	}, func(_ context.Context, _ access.Decision) error {
		t.Fatalf("worker should not execute after Alice's role was revoked")
		return nil
	})
	if err == nil {
		t.Fatalf("expected AuthorizeAndRunWorker to fail after role revocation")
	}
}
