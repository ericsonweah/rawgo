package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/router"
)

func TestIncrement11AndWave6MVCEndToEnd(t *testing.T) {
	// 1. Verify IntegratedPrimitives() reports exact upgraded versions for all 17 Wave 6 primitives.
	wantVersions := map[string]string{
		"sqlite":    "v0.17.1",
		"auth":      "v0.16.1",
		"ledger":    "v0.14.0",
		"gentzen":   "v0.11.0",
		"quic":      "v0.3.1",
		"crdt":      "v0.3.1",
		"cdc":       "v0.2.1",
		"dkg":       "v0.2.0",
		"mpc":       "v0.2.1",
		"fhe":       "v0.2.1",
		"ipa":       "v0.2.0",
		"mcp":       "v0.2.0",
		"vector":    "v0.2.0",
		"absinterp": "v0.2.1",
		"buchi":     "v0.2.1",
		"dg":        "v0.2.0",
		"parareal":  "v0.2.0",
	}
	gotVersions := make(map[string]string)
	for _, p := range IntegratedPrimitives() {
		gotVersions[p.Name] = p.Version
	}
	for name, want := range wantVersions {
		if got := gotVersions[name]; got != want {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", name, got, want)
		}
	}

	// Warm sync.OnceValues dev keys once and verify Wave 6 integration (SCIM + SSF + routes)
	// spawns strictly ZERO background goroutines.
	_, _ = cachedDevSSFEd25519Key()
	_, _ = cachedDevPQHybridKeyPair()
	_, _ = cachedDevFallbackP256Key()
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	beforeWave6G := runtime.NumGoroutine()
	probeApp := &App{Router: router.New()}
	if err := probeApp.configureIncrement11AndWave6Integration([]byte("0123456789abcdef0123456789abcdef")); err != nil {
		t.Fatalf("configureIncrement11AndWave6Integration probe failed: %v", err)
	}
	afterWave6G := runtime.NumGoroutine()
	if afterWave6G > beforeWave6G {
		t.Fatalf("expected zero background goroutines spawned by Wave 6 SCIM/SSF initialization (before=%d after=%d)", beforeWave6G, afterWave6G)
	}

	beforeG := runtime.NumGoroutine()

	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Wave6-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.SCIM == nil || app.SSF == nil {
		t.Fatalf("expected non-nil app.SCIM (%v) and app.SSF (%v)", app.SCIM, app.SSF)
	}

	// =========================================================================
	// 2. RFC 7643 / RFC 7644 SCIM 2.0 + OpenID SSF/RISC 1.0 End-to-End
	// =========================================================================
	for _, discPath := range []string{"/scim/v2/ServiceProviderConfig", "/scim/v2/Schemas", "/scim/v2/ResourceTypes"} {
		req := httptest.NewRequest(http.MethodGet, discPath, nil)
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", discPath, rec.Code, rec.Body.String())
		}
	}

	// 2a. Provision user via POST /scim/v2/Users
	createBody := []byte(`{
		"schemas": ["urn:ietf:params:scim:schemas:core:2.0:User", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],
		"userName": "clara.quant@rawgo.internal",
		"displayName": "Clara Quant",
		"active": true,
		"emails": [{"value": "clara.quant@rawgo.internal", "type": "work", "primary": true}],
		"roles": [{"value": "treasury.approver", "primary": true}],
		"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User": {
			"department": "G10-Rates-Risk",
			"organization": "RawGo Treasury"
		}
	}`)
	createReq := httptest.NewRequest(http.MethodPost, "/scim/v2/Users", bytes.NewReader(createBody))
	createReq.Header.Set("Content-Type", auth.SCIMMediaType)
	createRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /scim/v2/Users status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	etag1 := createRec.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `W/"`) {
		t.Fatalf("expected weak SHA-256 ETag on SCIM User create, got %q", etag1)
	}
	var createdUser auth.SCIMUser
	if err := json.Unmarshal(createRec.Body.Bytes(), &createdUser); err != nil {
		t.Fatalf("decode created SCIMUser: %v", err)
	}

	// 2b. RFC 7644 recursive-descent Filter AST query on /scim/v2/Users
	filterExpr := `userName eq "clara.quant@rawgo.internal" and active eq true`
	filterReq := httptest.NewRequest(http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(filterExpr), nil)
	filterRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, filterRec, filterReq)
	if filterRec.Code != http.StatusOK {
		t.Fatalf("GET /scim/v2/Users?filter=... status=%d body=%s", filterRec.Code, filterRec.Body.String())
	}
	var listResp auth.SCIMListResponse
	if err := json.Unmarshal(filterRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode SCIMListResponse: %v", err)
	}
	if listResp.TotalResults != 1 || len(listResp.Resources) != 1 {
		t.Fatalf("expected 1 filtered SCIM user, got total=%d len=%d", listResp.TotalResults, len(listResp.Resources))
	}

	// 2c. Bulk provisioning cross-reference (/scim/v2/Bulk)
	bulkPayload := []byte(`{
		"schemas": ["urn:ietf:params:scim:api:messages:2.0:BulkRequest"],
		"failOnErrors": 1,
		"Operations": [
			{
				"method": "POST",
				"path": "/Users",
				"bulkId": "u-bulk-1",
				"data": {"schemas": ["urn:ietf:params:scim:schemas:core:2.0:User"], "userName": "marco@rawgo.internal", "active": true}
			},
			{
				"method": "POST",
				"path": "/Groups",
				"bulkId": "g-bulk-1",
				"data": {
					"schemas": ["urn:ietf:params:scim:schemas:core:2.0:Group"],
					"displayName": "FRTB-Risk-Committee",
					"members": [{"value": "bulkId:u-bulk-1"}]
				}
			}
		]
	}`)
	bulkReq := httptest.NewRequest(http.MethodPost, "/scim/v2/Bulk", bytes.NewReader(bulkPayload))
	bulkReq.Header.Set("Content-Type", auth.SCIMMediaType)
	bulkRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, bulkRec, bulkReq)
	if bulkRec.Code != http.StatusOK {
		t.Fatalf("POST /scim/v2/Bulk status=%d body=%s", bulkRec.Code, bulkRec.Body.String())
	}
	var bulkResp auth.SCIMBulkResponse
	if err := json.Unmarshal(bulkRec.Body.Bytes(), &bulkResp); err != nil || len(bulkResp.Operations) != 2 || bulkResp.Operations[0].Status != "201" || bulkResp.Operations[1].Status != "201" {
		t.Fatalf("unexpected SCIM BulkResponse: %+v err=%v", bulkResp, err)
	}

	// 2d. Stale If-Match weak ETag -> 412 Precondition Failed
	deactivatePatch := []byte(`{
		"schemas": ["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations": [{"op": "replace", "path": "active", "value": false}]
	}`)
	staleReq := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/"+createdUser.ID, bytes.NewReader(deactivatePatch))
	staleReq.Header.Set("Content-Type", auth.SCIMMediaType)
	staleReq.Header.Set("If-Match", `W/"deadbeef0000staleetag"`)
	staleRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, staleRec, staleReq)
	if staleRec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 Precondition Failed for stale If-Match, got %d (%s)", staleRec.Code, staleRec.Body.String())
	}

	// 2e. Valid If-Match PatchOp deactivating user -> 200 OK + emits SSF RISC/CAEP session-revoked SET!
	patchReq := httptest.NewRequest(http.MethodPatch, "/scim/v2/Users/"+createdUser.ID, bytes.NewReader(deactivatePatch))
	patchReq.Header.Set("Content-Type", auth.SCIMMediaType)
	patchReq.Header.Set("If-Match", etag1)
	patchRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /scim/v2/Users/:id status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}

	// 2f. OpenID SSF Discovery + JWKS + Poll for session-revoked SET + Push SET delivery
	ssfDiscReq := httptest.NewRequest(http.MethodGet, "/.well-known/ssf-configuration", nil)
	ssfDiscRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, ssfDiscRec, ssfDiscReq)
	if ssfDiscRec.Code != http.StatusOK || !strings.Contains(ssfDiscRec.Body.String(), "/ssf/jwks.json") {
		t.Fatalf("GET /.well-known/ssf-configuration status=%d body=%s", ssfDiscRec.Code, ssfDiscRec.Body.String())
	}

	pollReq := httptest.NewRequest(http.MethodPost, "/ssf/poll", strings.NewReader(`{"returnImmediately":true}`))
	pollReq.Header.Set("Content-Type", "application/json")
	pollRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, pollRec, pollReq)
	if pollRec.Code != http.StatusOK {
		t.Fatalf("POST /ssf/poll status=%d body=%s", pollRec.Code, pollRec.Body.String())
	}
	var pollResp auth.SSFPollResponse
	if err := json.Unmarshal(pollRec.Body.Bytes(), &pollResp); err != nil || len(pollResp.Sets) == 0 {
		t.Fatalf("expected non-empty SSF poll sets after SCIM deactivation, got %+v err=%v", pollResp, err)
	}
	foundSessionRevoked := false
	for jti, rawJWT := range pollResp.Sets {
		verifiedSET, err := app.SSF.VerifySET(rawJWT, false)
		if err != nil {
			t.Fatalf("VerifySET(%s) failed: %v", jti, err)
		}
		if _, hasRevoked := verifiedSET.Events[auth.CAEPEventSessionRevoked]; hasRevoked {
			if _, hasDisabled := verifiedSET.Events[auth.RISCEventAccountDisabled]; hasDisabled {
				foundSessionRevoked = true
			}
		}
	}
	if !foundSessionRevoked {
		t.Fatalf("expected polled SET to carry both CAEP session-revoked and RISC account-disabled")
	}

	// RFC 8935 Push Delivery to POST /ssf/events
	pushSET, _, err := app.SSF.IssueSET(auth.SSFIssueRequest{
		SubjectID: auth.SETSubjectID{Format: "email", Email: "clara.quant@rawgo.internal"},
		Events: map[string]map[string]any{
			auth.CAEPEventSessionRevoked: {"initiating_entity": "policy"},
		},
	})
	if err != nil {
		t.Fatalf("IssueSET failed: %v", err)
	}
	pushReq := httptest.NewRequest(http.MethodPost, "/ssf/events", strings.NewReader(pushSET))
	pushReq.Header.Set("Content-Type", auth.SecurityEventTokenMediaType)
	pushRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, pushRec, pushReq)
	if pushRec.Code != http.StatusAccepted {
		t.Fatalf("POST /ssf/events status=%d body=%s", pushRec.Code, pushRec.Body.String())
	}

	// =========================================================================
	// 3. Treasury FRTB Pillar-1 (SBM + DRC + RRAO) & ISO 20022 camt.054 Intraday
	// =========================================================================
	p1Req := httptest.NewRequest(http.MethodPost, "/api/treasury/frtb-pillar1", strings.NewReader(`{}`))
	p1Req.Header.Set("Content-Type", "application/json")
	p1Rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, p1Rec, p1Req)
	if p1Rec.Code != http.StatusOK {
		t.Fatalf("POST /api/treasury/frtb-pillar1 status=%d body=%s", p1Rec.Code, p1Rec.Body.String())
	}
	var p1Out struct {
		OK     bool                      `json:"ok"`
		Report *ledger.FRTBPillar1Report `json:"report"`
	}
	if err := json.Unmarshal(p1Rec.Body.Bytes(), &p1Out); err != nil || !p1Out.OK || p1Out.Report == nil {
		t.Fatalf("decode frtb-pillar1: %+v err=%v", p1Out, err)
	}
	if p1Out.Report.SBMCapitalMinor <= 0 || p1Out.Report.DRCCapitalMinor <= 0 || p1Out.Report.RRAOCapitalMinor <= 0 ||
		p1Out.Report.TotalPillar1CapitalMinor != p1Out.Report.SBMCapitalMinor+p1Out.Report.DRCCapitalMinor+p1Out.Report.RRAOCapitalMinor {
		t.Fatalf("invalid Pillar-1 capital sum: %+v", p1Out.Report)
	}

	camtReq := httptest.NewRequest(http.MethodPost, "/api/treasury/camt054-intraday", strings.NewReader(`{}`))
	camtReq.Header.Set("Content-Type", "application/json")
	camtRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, camtRec, camtReq)
	if camtRec.Code != http.StatusOK {
		t.Fatalf("POST /api/treasury/camt054-intraday status=%d body=%s", camtRec.Code, camtRec.Body.String())
	}
	var camtOut struct {
		OK             bool                                `json:"ok"`
		Camt054XML     string                              `json:"camt054_xml"`
		IntradayLadder *ledger.BCBS248IntradayLadderReport `json:"intraday_ladder"`
	}
	if err := json.Unmarshal(camtRec.Body.Bytes(), &camtOut); err != nil || !camtOut.OK || camtOut.IntradayLadder == nil {
		t.Fatalf("decode camt054-intraday: %+v err=%v", camtOut, err)
	}
	if !strings.Contains(camtOut.Camt054XML, "camt.054.001.08") || len(camtOut.IntradayLadder.HourlyWindows) != 10 || camtOut.IntradayLadder.MaxIntradayLiquidityUsageMinor <= 0 {
		t.Fatalf("unexpected camt.054 intraday output: %+v", camtOut.IntradayLadder)
	}

	// =========================================================================
	// 4. Wave 6 Domain-Pack Root Endpoints (Quant, Data, AI, SciComp)
	// =========================================================================
	// 4a. POST /api/quant/pillar1-frost-fhe
	quantReq := httptest.NewRequest(http.MethodPost, "/api/quant/pillar1-frost-fhe", nil)
	quantRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, quantRec, quantReq)
	if quantRec.Code != http.StatusOK {
		t.Fatalf("POST /api/quant/pillar1-frost-fhe status=%d body=%s", quantRec.Code, quantRec.Body.String())
	}
	var quantRep commercepack.FRTBPillar1FROSTSPDZBFVRiskReport
	if err := json.Unmarshal(quantRec.Body.Bytes(), &quantRep); err != nil || !quantRep.AllCertified {
		t.Fatalf("quant pillar1-frost-fhe failed: %+v err=%v", quantRep, err)
	}

	// 4b. POST /api/data/sqlite-v013-cdc-crdt
	dataReq := httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v013-cdc-crdt", nil)
	dataRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, dataRec, dataReq)
	if dataRec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v013-cdc-crdt status=%d body=%s", dataRec.Code, dataRec.Body.String())
	}
	var dataRep datapack.SQLiteV013CDCAndPeritextReport
	if err := json.Unmarshal(dataRec.Body.Bytes(), &dataRep); err != nil || !dataRep.AllVerified {
		t.Fatalf("data sqlite-v013-cdc-crdt failed: %+v err=%v", dataRep, err)
	}

	// 4c. POST /api/ai/directed-octagon-buchi
	aiReq := httptest.NewRequest(http.MethodPost, "/api/ai/directed-octagon-buchi", nil)
	aiRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, aiRec, aiReq)
	if aiRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ai/directed-octagon-buchi status=%d body=%s", aiRec.Code, aiRec.Body.String())
	}
	var aiRep aipack.DirectedHoTTOctagonBuchiRAGReport
	if err := json.Unmarshal(aiRec.Body.Bytes(), &aiRep); err != nil || !aiRep.AllCertified {
		t.Fatalf("ai directed-octagon-buchi failed: %+v err=%v", aiRep, err)
	}

	// 4d. POST /api/scicomp/nodal-dg-mgrit
	sciReq := httptest.NewRequest(http.MethodPost, "/api/scicomp/nodal-dg-mgrit", nil)
	sciRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, sciRec, sciReq)
	if sciRec.Code != http.StatusOK {
		t.Fatalf("POST /api/scicomp/nodal-dg-mgrit status=%d body=%s", sciRec.Code, sciRec.Body.String())
	}
	var sciRep scicomppack.NodalDGMGRITPipelineReport
	if err := json.Unmarshal(sciRec.Body.Bytes(), &sciRep); err != nil || !sciRep.AllVerified {
		t.Fatalf("scicomp nodal-dg-mgrit failed: %+v err=%v", sciRep, err)
	}

	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("app.Shutdown failed: %v", err)
	}
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	if afterShutdownG := runtime.NumGoroutine(); afterShutdownG > beforeG+1 {
		t.Fatalf("expected zero leaked goroutines after app.Shutdown (before=%d afterShutdown=%d)", beforeG, afterShutdownG)
	}
}
