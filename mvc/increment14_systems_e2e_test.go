package mvc_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/queue"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	rawpg "github.com/ericsonweah/rawgo/primitives/sql/postgres"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func newIncrement14TestApp(t *testing.T) (*mvc.App, *httptest.Server) {
	t.Helper()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "Increment14SystemsE2E")
	cfg.Set("APP_SECRET", "increment14-systems-secret-key-0123456789abcdef")
	cfg.Set("FEDERATION_ENTITY_ID", "https://rawgo.local")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	t.Cleanup(func() {
		_ = app.Shutdown(context.Background())
	})
	srv := httptest.NewServer(app.Router)
	t.Cleanup(srv.Close)
	return app, srv
}

func TestIncrement14WorkflowA_SQLPGOutputAndCausalReplicaRouterMVC(t *testing.T) {
	ctx := context.Background()
	app, _ := newIncrement14TestApp(t)

	// 1. Verify IntegratedPrimitives() exposes all 6 Increment 14 versions.
	gotVers := make(map[string]string)
	for _, p := range mvc.IntegratedPrimitives() {
		gotVers[p.Name] = p.Version
	}
	wantVers := map[string]string{
		"sql":     "v0.4.0",
		"iam":     "v0.2.0",
		"access":  "v0.3.0",
		"deploy":  "v0.7.0",
		"unified": "v0.12.0",
		"queue":   "v0.3.0",
	}
	for k, want := range wantVers {
		if gotVers[k] != want {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", k, gotVers[k], want)
		}
	}

	// 2. PostgreSQL logical replication pgoutput v1/v2 stream decoder via MVC helper.
	lsn, err := rawpg.ParseLSN("0/16B3748")
	if err != nil || rawpg.FormatLSN(lsn) != "0/16B3748" {
		t.Fatalf("ParseLSN/FormatLSN mismatch: lsn=%d err=%v", lsn, err)
	}
	dec := app.NewPGOutputStreamDecoder(rawpg.PGOutputDecoderConfig{})
	relFrame, err := rawpg.EncodePGOutputRelation(rawpg.PGOutputRelation{
		RelationID:      7,
		Namespace:       "public",
		Name:            "ledger_transfers",
		ReplicaIdentity: 'd',
		Columns: []rawpg.PGOutputColumn{
			{Flags: 1, Name: "id", DataTypeOID: rawpg.OIDInt8, TypeModifier: -1},
			{Flags: 0, Name: "amount_cents", DataTypeOID: rawpg.OIDInt8, TypeModifier: -1},
			{Flags: 0, Name: "currency", DataTypeOID: rawpg.OIDText, TypeModifier: -1},
		},
	})
	if err != nil {
		t.Fatalf("EncodePGOutputRelation: %v", err)
	}
	if _, err := dec.DecodePayload(relFrame); err != nil {
		t.Fatalf("DecodePayload(Relation): %v", err)
	}
	xlogIns, err := rawpg.EncodePGOutputInsert(rawpg.PGOutputInsert{
		RelationID: 7,
		NewTuple: rawpg.TupleData{
			Columns: []rawpg.TupleColumn{
				{Kind: 't', Data: []byte("9001")},
				{Kind: 't', Data: []byte("250000")},
				{Kind: 't', Data: []byte("USD")},
			},
		},
	})
	if err != nil {
		t.Fatalf("EncodePGOutputInsert: %v", err)
	}
	xlogWrap, err := rawpg.EncodeXLogDataFrame(rawpg.XLogDataFrame{
		WALStart:   lsn,
		WALEnd:     lsn + 64,
		ServerTime: time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC),
		Payload:    xlogIns,
	})
	if err != nil {
		t.Fatalf("EncodeXLogDataFrame: %v", err)
	}
	ev, err := dec.DecodeXLogData(xlogWrap)
	if err != nil || ev.Values["currency"] != "USD" || ev.WALStart != lsn {
		t.Fatalf("DecodeXLogData unexpected result: err=%v ev=%+v", err, ev)
	}

	// 3. Causal Read-Your-Writes Primary/Replica Router via app.NewSQLReplicaRouter.
	primStd, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("sqlite primary: %v", err)
	}
	defer primStd.Close()
	repStd, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("sqlite replica: %v", err)
	}
	defer repStd.Close()

	primDB, err := rawsql.OpenDB(primStd, rawsql.SQLite)
	if err != nil {
		t.Fatalf("OpenDB primary: %v", err)
	}
	repDB, err := rawsql.OpenDB(repStd, rawsql.SQLite)
	if err != nil {
		t.Fatalf("OpenDB replica: %v", err)
	}
	_, _ = primDB.Exec(ctx, "CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT)")
	_, _ = repDB.Exec(ctx, "CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT)")
	_, _ = primDB.Exec(ctx, "INSERT INTO orders (id, status) VALUES (1, 'settled')")
	_, _ = repDB.Exec(ctx, "INSERT INTO orders (id, status) VALUES (1, 'pending')")

	rr, err := app.NewSQLReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary:  primDB,
		Replicas: []rawsql.ReplicaEndpoint{{Name: "replica-a", DB: repDB, Weight: 2, AppliedLSN: 10}},
	})
	if err != nil {
		t.Fatalf("NewSQLReplicaRouter: %v", err)
	}

	// Causal token 11 > replica AppliedLSN 10 => must route to Primary ("settled"), zero stale read!
	writeTok := rr.AdvancePrimaryToken()
	rows, err := rr.Query(rawsql.WithCausalToken(ctx, writeTok), "SELECT status FROM orders WHERE id = 1")
	if err != nil {
		t.Fatalf("causal Query fallback to primary: %v", err)
	}
	var st string
	if rows.Next() {
		_ = rows.Scan(&st)
	}
	_ = rows.Close()
	if st != "settled" {
		t.Fatalf("expected Read-Your-Writes 'settled' from primary, got %q", st)
	}

	// Once replica catches up to writeTok, reads route to replica!
	_, _ = repDB.Exec(ctx, "UPDATE orders SET status = 'settled-on-replica' WHERE id = 1")
	rr.UpdateReplicaToken("replica-a", writeTok)
	rows2, err := rr.Query(rawsql.WithCausalToken(ctx, writeTok), "SELECT status FROM orders WHERE id = 1")
	if err != nil {
		t.Fatalf("causal Query on caught-up replica: %v", err)
	}
	if rows2.Next() {
		_ = rows2.Scan(&st)
	}
	_ = rows2.Close()
	if st != "settled-on-replica" {
		t.Fatalf("expected 'settled-on-replica' from caught-up replica, got %q", st)
	}
}

func TestIncrement14WorkflowB_OpenIDFederationAttestationAndCaveatedLeopardMVC(t *testing.T) {
	ctx := context.Background()
	app, srv := newIncrement14TestApp(t)
	client := srv.Client()

	// 1. OpenID Federation 1.0 live endpoints on MVC App.Router (/.well-known/openid-federation, /federation/resolve, /federation/trust_mark_status).
	rpPub, rpPriv, _ := ed25519.GenerateKey(rand.Reader)
	rpJWK, _ := iam.NewFederationJWKFromEd25519("rp-key-1", rpPub)
	now := time.Now().UTC()

	tmJWT, err := app.IAM.FederationServer.IssueAndRecordTrustMark(iam.TrustMarkClaims{
		TrustMarkID: "https://rawgo.local/trust-marks/fapi-certified",
		Sub:         "https://wallet.partner.example",
		Iat:         now.Unix(),
		Exp:         now.Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("IssueAndRecordTrustMark: %v", err)
	}

	leafJWT, err := iam.SignEntityStatement(iam.EntityStatementClaims{
		Iss:            "https://wallet.partner.example",
		Sub:            "https://wallet.partner.example",
		Iat:            now.Unix(),
		Exp:            now.Add(time.Hour).Unix(),
		JWKS:           iam.FederationJWKS{Keys: []iam.FederationJWK{rpJWK}},
		AuthorityHints: []string{"https://rawgo.local"},
		TrustMarks: []iam.TrustMarkAttachment{
			{TrustMarkID: "https://rawgo.local/trust-marks/fapi-certified", TrustMark: tmJWT},
		},
		Metadata: map[string]map[string]any{
			"openid_relying_party": {
				"grant_types":                []any{"authorization_code"},
				"token_endpoint_auth_method": "private_key_jwt",
			},
		},
	}, "rp-key-1", rpPriv)
	if err != nil {
		t.Fatalf("SignEntityStatement(leaf): %v", err)
	}

	if _, err := app.IAM.FederationServer.RegisterSubordinate(iam.EntityStatementClaims{
		Sub:  "https://wallet.partner.example",
		Iat:  now.Unix(),
		Exp:  now.Add(time.Hour).Unix(),
		JWKS: iam.FederationJWKS{Keys: []iam.FederationJWK{rpJWK}},
		MetadataPolicy: iam.MetadataPolicy{
			"openid_relying_party": {
				"grant_types":      {SubsetOf: []any{"authorization_code", "refresh_token"}, Essential: iam.BoolPtr(true)},
				"application_type": {Default: "web"},
			},
		},
	}, []string{"openid_relying_party"}, []string{"https://rawgo.local/trust-marks/fapi-certified"}, leafJWT); err != nil {
		t.Fatalf("RegisterSubordinate: %v", err)
	}

	wkResp, err := client.Get(srv.URL + "/.well-known/openid-federation")
	if err != nil || wkResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /.well-known/openid-federation failed: err=%v status=%v", err, wkResp)
	}
	wkBytes, _ := io.ReadAll(wkResp.Body)
	_ = wkResp.Body.Close()
	if _, err := iam.ParseAndVerifyEntityStatement(string(wkBytes), iam.FederationJWKS{Keys: []iam.FederationJWK{app.IAM.FederationPublicJWK}}, now); err != nil {
		t.Fatalf("ParseAndVerifyEntityStatement(well-known): %v", err)
	}

	resResp, err := client.Get(srv.URL + "/federation/resolve?sub=https://wallet.partner.example&anchor=https://rawgo.local")
	if err != nil || resResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /federation/resolve failed: err=%v status=%v", err, resResp)
	}
	resBytes, _ := io.ReadAll(resResp.Body)
	_ = resResp.Body.Close()
	resolved, err := iam.ParseAndVerifyResolveResponse(string(resBytes), iam.FederationJWKS{Keys: []iam.FederationJWK{app.IAM.FederationPublicJWK}}, now)
	if err != nil || resolved.Metadata["openid_relying_party"]["application_type"] != "web" {
		t.Fatalf("ParseAndVerifyResolveResponse mismatch: err=%v resolved=%+v", err, resolved)
	}

	// 2. OAuth 2.0 Attestation-Based Client Authentication + replay strike defense over HTTP.
	attPub, attPriv, _ := ed25519.GenerateKey(rand.Reader)
	instPub, instPriv, _ := ed25519.GenerateKey(rand.Reader)
	attJWK, _ := iam.NewFederationJWKFromEd25519("att-1", attPub)
	instJWK, _ := iam.NewFederationJWKFromEd25519("inst-1", instPub)
	app.IAM.AttestationVerifier.AddTrustedAttester("https://mdm.enterprise.example", iam.FederationJWKS{Keys: []iam.FederationJWK{attJWK}})

	chalResp, err := client.Get(srv.URL + "/api/iam/attestation/challenge")
	if err != nil || chalResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/iam/attestation/challenge failed: err=%v", err)
	}
	var chalBody struct {
		Challenge string `json:"challenge"`
	}
	_ = json.NewDecoder(chalResp.Body).Decode(&chalBody)
	_ = chalResp.Body.Close()

	attJWT, err := iam.IssueClientAttestation(iam.ClientAttestationClaims{
		Iss:     "https://mdm.enterprise.example",
		Sub:     "mobile-wallet-ios",
		Iat:     now.Unix(),
		Exp:     now.Add(10 * time.Minute).Unix(),
		Cnf:     iam.AttestationConfirmation{JWK: instJWK},
		Posture: map[string]any{"secure_enclave": true},
	}, "att-1", attPriv)
	if err != nil {
		t.Fatalf("IssueClientAttestation: %v", err)
	}
	popJWT, err := iam.CreateClientAttestationPoP(iam.ClientAttestationPoPClaims{
		Iss:       "mobile-wallet-ios",
		Aud:       "https://rawgo.local",
		Jti:       "pop-jti-unique-001",
		Iat:       now.Unix(),
		Challenge: chalBody.Challenge,
	}, "inst-1", instPriv)
	if err != nil {
		t.Fatalf("CreateClientAttestationPoP: %v", err)
	}

	makeAttReq := func() *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/iam/attestation/verify?challenge="+chalBody.Challenge, nil)
		requesttest.AddCSRF(t, app.CSRF, req)
		req.Header.Set("OAuth-Client-Attestation", attJWT)
		req.Header.Set("OAuth-Client-Attestation-PoP", popJWT)
		resp, reqErr := client.Do(req)
		if reqErr != nil {
			t.Fatalf("POST /api/iam/attestation/verify: %v", reqErr)
		}
		return resp
	}
	r1 := makeAttReq()
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("first client attestation verify expected 200, got %d", r1.StatusCode)
	}
	r2 := makeAttReq()
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed PoP jti expected 401 Unauthorized, got %d", r2.StatusCode)
	}

	// 3. Access v0.3.0: Caveated Zanzibar + LeopardGroupIndex + LookupAccessibleResources / LookupResourceSubjects via MVC.
	if err := app.RegisterAccessCaveat(access.CaveatDefinition{
		Name:     "corp_cidr_and_ticket",
		TenantID: "acme",
		ParamTypes: map[string]access.CaveatParamType{
			"ip":           access.CaveatParamString,
			"allowed_cidr": access.CaveatParamIPCIDR,
			"has_ticket":   access.CaveatParamBool,
		},
		Expression: "(ip ip_in_cidr allowed_cidr) && has_ticket == true",
	}); err != nil {
		t.Fatalf("RegisterAccessCaveat: %v", err)
	}
	if err := app.Access.Transact(ctx, func(tx *access.MutationTx) error {
		_ = tx.WriteTuple(access.RelationshipTuple{
			TenantID: "acme", ResourceType: "group", ResourceID: "sre-tier1", Relation: "member", SubjectType: "user", SubjectID: "usr_dana",
		})
		_ = tx.WriteTuple(access.RelationshipTuple{
			TenantID: "acme", ResourceType: "group", ResourceID: "sre-prod", Relation: "member", SubjectType: "group", SubjectID: "sre-tier1", SubjectRelation: "member",
		})
		return tx.WriteTuple(access.RelationshipTuple{
			TenantID:      "acme",
			ResourceType:  "cluster",
			ResourceID:    "prod-us-east",
			Relation:      "operate",
			SubjectType:   "group",
			SubjectID:     "sre-prod",
			CaveatName:    "corp_cidr_and_ticket",
			CaveatContext: map[string]any{"allowed_cidr": "10.99.0.0/16"},
		})
	}); err != nil {
		t.Fatalf("Access.Transact: %v", err)
	}

	danaCtx := access.WithSubject(ctx, access.Subject{ID: "usr_dana", TenantID: "acme"})
	clusterRes := access.Resource{Type: "cluster", ID: "prod-us-east", TenantID: "acme"}

	if dec := app.EvaluateAccessWithEnv(danaCtx, "operate", clusterRes, map[string]any{"ip": "203.0.113.5", "has_ticket": true}); dec.Allowed {
		t.Fatalf("expected outside-CIDR request to be denied")
	}
	if dec := app.EvaluateAccessWithEnv(danaCtx, "operate", clusterRes, map[string]any{"ip": "10.99.4.12", "has_ticket": true}); !dec.Allowed {
		t.Fatalf("expected inside-CIDR + ticket request to be allowed, got %s", dec.SafeExplanation())
	}

	page, err := app.LookupAccessibleResources(danaCtx, "operate", "cluster", map[string]any{"ip": "10.99.4.12", "has_ticket": true}, 10, "")
	if err != nil || len(page.ResourceIDs) != 1 || page.ResourceIDs[0] != "prod-us-east" {
		t.Fatalf("LookupAccessibleResources unexpected result: err=%v page=%+v", err, page)
	}
	subjs, err := app.LookupResourceSubjects(danaCtx, clusterRes, "operate", "user", map[string]any{"ip": "10.99.4.12", "has_ticket": true})
	if err != nil || len(subjs.SubjectIDs) != 1 || subjs.SubjectIDs[0] != "usr_dana" {
		t.Fatalf("LookupResourceSubjects unexpected result: err=%v subjs=%+v", err, subjs)
	}
}

func TestIncrement14WorkflowC_BurnRateCanaryCoDelLifoAndCostAdmissionMVC(t *testing.T) {
	app, srv := newIncrement14TestApp(t)
	client := requesttest.WrapClient(t, app.TokenSigner, srv.Client())

	// 1. Deploy v0.7.0: TrafficSplitCanaryController + CanaryTrafficRouter via MVC.
	now := time.Date(2026, 11, 15, 23, 30, 0, 0, time.UTC)
	pol := deploy.DefaultMultiWindowBurnRatePolicy()
	pol.MinSamplesPerStep = 20
	canaryCtrl, err := app.Deploy.NewTrafficSplitCanary("checkout-v2", pol, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewTrafficSplitCanary: %v", err)
	}
	router := app.Deploy.NewCanaryTrafficRouter(canaryCtrl, deploy.CanaryRouterConfig{AllowHeaderOverride: true})
	splitHandler := router.Handler(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
	)

	// Healthy step promotion: 100 bps -> 500 bps!
	for i := 0; i < 25; i++ {
		rBase := httptest.NewRequest(http.MethodGet, "/checkout", nil)
		rBase.Header.Set("X-Canary-Cohort", "baseline")
		splitHandler.ServeHTTP(httptest.NewRecorder(), rBase)

		rCan := httptest.NewRequest(http.MethodGet, "/checkout", nil)
		rCan.Header.Set("X-Canary-Cohort", "canary")
		splitHandler.ServeHTTP(httptest.NewRecorder(), rCan)
	}

	evalBody, _ := json.Marshal(map[string]any{"name": "checkout-v2"})
	evalReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/deploy/traffic-canary/evaluate", bytes.NewReader(evalBody))
	evalReq.Header.Set("Content-Type", "application/json")
	evalReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, evalReq)
	evalResp, err := client.Do(evalReq)
	if err != nil || evalResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/deploy/traffic-canary/evaluate failed: err=%v status=%v", err, evalResp)
	}
	_ = evalResp.Body.Close()
	if canaryCtrl.CanaryWeightBps() != 500 {
		t.Fatalf("expected healthy canary step promotion to 500 bps, got %d", canaryCtrl.CanaryWeightBps())
	}

	// Inject fast error-budget burn -> immediate rollback to 0 bps!
	for i := 0; i < 30; i++ {
		canaryCtrl.RecordOutcome(deploy.CohortCanary, true, 15*time.Millisecond)
	}
	if _, err := canaryCtrl.Evaluate(); err != nil {
		t.Fatalf("canaryCtrl.Evaluate on fast burn: %v", err)
	}
	if canaryCtrl.State() != deploy.CanarySplitStateRolledBackFastBurn || canaryCtrl.CanaryWeightBps() != 0 {
		t.Fatalf("expected ROLLED_BACK_FAST_BURN at 0 bps, got state=%s weight=%d", canaryCtrl.State(), canaryCtrl.CanaryWeightBps())
	}

	// 2. Unified v0.12.0: CoDelLifoAdmissionController + CostWeightedTokenLimiter + MVC status endpoints.
	codel := app.NewCoDelLifoAdmission("api-edge", unified.DefaultCoDelLifoConfig())
	rel, err := codel.Acquire(context.Background())
	if err != nil {
		t.Fatalf("codel.Acquire: %v", err)
	}
	rel()

	costLim := app.NewCostWeightedLimiter("analytics-cost", unified.CostWeightedLimiterConfig{
		TokensPerSecond:        100,
		BurstTokens:            60,
		MaxInFlightCost:        60,
		InteractiveReserveCost: 10,
		HonorCostHeader:        true,
	})
	app.Router.Get("/api/test/cost-guarded", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}).Middleware(app.CostWeightedMiddleware("analytics-cost", costLim, nil))

	okReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/test/cost-guarded", nil)
	okReq.Header.Set("X-RawGo-Tenant-ID", "t-alpha")
	okReq.Header.Set("X-RawGo-Cost", "5")
	okResp, err := client.Do(okReq)
	if err != nil || okResp.StatusCode != http.StatusOK {
		t.Fatalf("cost=5 request expected 200, got err=%v resp=%v", err, okResp)
	}
	_ = okResp.Body.Close()

	overReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/test/cost-guarded", nil)
	overReq.Header.Set("X-RawGo-Tenant-ID", "t-alpha")
	overReq.Header.Set("X-RawGo-Cost", "55") // exceeds MaxInFlightCost - InteractiveReserveCost (50) for non-interactive burst!
	overResp, err := client.Do(overReq)
	if err != nil || overResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("cost=55 request violating interactive reserve expected 429, got err=%v status=%d", err, overResp.StatusCode)
	}
	_ = overResp.Body.Close()

	for _, statusPath := range []string{"/_rawgo/deploy/traffic-canary/status", "/_rawgo/unified/codel-status", "/_rawgo/unified/cost-limiter-status"} {
		stResp, stErr := client.Get(srv.URL + statusPath)
		if stErr != nil || stResp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: err=%v status=%v", statusPath, stErr, stResp)
		}
		_ = stResp.Body.Close()
	}
}

func TestIncrement14WorkflowD_DurableQueueDiamondDAGAndRatePacingMVC(t *testing.T) {
	ctx := context.Background()
	app, _ := newIncrement14TestApp(t)

	// 1. Cycle detection rejects cyclic DAGs before persisting any job.
	if _, err := app.EnqueueJobDAG(ctx, []queue.DAGNodeSpec{
		{NodeKey: "a", Job: queue.Job{Type: "step.a", Queue: "dag-q"}, DependsOn: []string{"b"}},
		{NodeKey: "b", Job: queue.Job{Type: "step.b", Queue: "dag-q"}, DependsOn: []string{"a"}},
	}); err == nil {
		t.Fatalf("expected cyclic DAG to be rejected with ErrDependencyCycle")
	}

	// 2. Diamond DAG: extract -> [transform-a, transform-b] -> load.
	jobs, err := app.EnqueueJobDAG(ctx, []queue.DAGNodeSpec{
		{NodeKey: "extract", Job: queue.Job{Type: "etl.extract", Queue: "dag-q"}},
		{NodeKey: "transform-a", Job: queue.Job{Type: "etl.ta", Queue: "dag-q"}, DependsOn: []string{"extract"}},
		{NodeKey: "transform-b", Job: queue.Job{Type: "etl.tb", Queue: "dag-q"}, DependsOn: []string{"extract"}},
		{NodeKey: "load", Job: queue.Job{Type: "etl.load", Queue: "dag-q"}, DependsOn: []string{"transform-a", "transform-b"}},
	})
	if err != nil || len(jobs) != 4 {
		t.Fatalf("EnqueueJobDAG diamond failed: err=%v len=%d", err, len(jobs))
	}

	// Only "extract" is initially claimable!
	res1, ok, err := app.Queue.Reserve(ctx, "dag-q")
	if err != nil || !ok || res1.Job.Type != "etl.extract" {
		t.Fatalf("expected only etl.extract to be claimable initially, got ok=%v job=%+v err=%v", ok, res1.Job, err)
	}
	if _, more, _ := app.Queue.Reserve(ctx, "dag-q"); more {
		t.Fatalf("expected transform-a/b and load to remain blocked before extract Ack")
	}

	// Ack extract -> unblocks transform-a & transform-b (load still blocked until BOTH complete!).
	if _, err := app.Queue.Ack(ctx, res1.Receipt); err != nil {
		t.Fatalf("Ack(extract): %v", err)
	}
	resTA, okA, _ := app.Queue.Reserve(ctx, "dag-q")
	resTB, okB, _ := app.Queue.Reserve(ctx, "dag-q")
	if !okA || !okB {
		t.Fatalf("expected both transform-a and transform-b to unblock after extract Ack")
	}
	if _, more, _ := app.Queue.Reserve(ctx, "dag-q"); more {
		t.Fatalf("expected load to remain blocked while transform-a/b are running")
	}
	_, _ = app.Queue.Ack(ctx, resTA.Receipt)
	if _, more, _ := app.Queue.Reserve(ctx, "dag-q"); more {
		t.Fatalf("expected load to remain blocked when only 1 of 2 parents completed")
	}
	_, _ = app.Queue.Ack(ctx, resTB.Receipt)

	// Now fan-in barrier "load" is unblocked!
	resLoad, okLoad, err := app.Queue.Reserve(ctx, "dag-q")
	if err != nil || !okLoad || resLoad.Job.Type != "etl.load" {
		t.Fatalf("expected etl.load to unblock after both transforms Acked, got ok=%v err=%v", okLoad, err)
	}
	_, _ = app.Queue.Ack(ctx, resLoad.Receipt)

	// 3. Per-queue outbound rate pacing via app.SetQueueRateLimit.
	app.SetQueueRateLimit("webhook-paced", 10.0, 1)
	_, _ = app.Queue.Enqueue(ctx, queue.Job{Type: "wh.send", Queue: "webhook-paced"})
	_, _ = app.Queue.Enqueue(ctx, queue.Job{Type: "wh.send", Queue: "webhook-paced"})
	rFirst, ok1, _ := app.Queue.Reserve(ctx, "webhook-paced")
	if !ok1 {
		t.Fatalf("expected first burst job on webhook-paced to be reserved")
	}
	_, _ = app.Queue.Ack(ctx, rFirst.Receipt)
	if _, ok2, _ := app.Queue.Reserve(ctx, "webhook-paced"); ok2 {
		t.Fatalf("expected second job on webhook-paced to be rate-paced immediately after burst=1 exhausted")
	}
	if wait := app.Queue.NextReadyIn("webhook-paced"); wait <= 0 {
		t.Fatalf("expected positive NextReadyIn delay on exhausted rate-paced queue, got %v", wait)
	}
}
