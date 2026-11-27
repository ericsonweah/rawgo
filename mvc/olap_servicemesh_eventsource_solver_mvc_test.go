package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	"github.com/ericsonweah/rawgo/primitives/solver"
)

func TestMVCOLAPPlannerServiceMeshSidecarEventSourcingTimeTravelAndConstraintSolverEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-OLAP-ServiceMesh-EventSource-Solver")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)
	app, err := New(Options{
		DataDir: tmpDir,
		Config:  cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	if len(IntegratedPrimitives()) < 92 {
		t.Fatalf("expected >= 92 IntegratedPrimitives, got %d", len(IntegratedPrimitives()))
	}

	// =========================================================================
	// 1. Columnar OLAP SQL Query Planner, CBO & Vectorized Execution Engine
	// =========================================================================
	for _, r := range []map[string]any{
		{"id": "o1", "cust_id": "c1", "region": "us", "amount": 120.0},
		{"id": "o2", "cust_id": "c1", "region": "us", "amount": 180.0},
		{"id": "o3", "cust_id": "c2", "region": "eu", "amount": 250.0},
		{"id": "o4", "cust_id": "c3", "region": "us", "amount": 90.0},
	} {
		if err := app.Analytics.Upsert("orders", r); err != nil {
			t.Fatalf("Analytics.Upsert orders failed: %v", err)
		}
	}
	for _, c := range []map[string]any{
		{"id": "c1", "segment": "enterprise"},
		{"id": "c2", "segment": "enterprise"},
		{"id": "c3", "segment": "smb"},
	} {
		if err := app.Analytics.Upsert("customers", c); err != nil {
			t.Fatalf("Analytics.Upsert customers failed: %v", err)
		}
	}

	olapReqBody, _ := json.Marshal(map[string]any{
		"sync_analytics": true,
		"query": olap.QuerySpec{
			FromTable: "orders",
			Joins: []olap.JoinClause{
				{RightTable: "customers", LeftCol: "cust_id", RightCol: "id", JoinType: "INNER"},
			},
			Where: []olap.Predicate{
				{Table: "customers", Column: "segment", Op: "=", Value: "enterprise"},
			},
			GroupBy:   []string{"region"},
			GroupMode: olap.GroupRollup,
			Aggregates: []olap.AggSpec{
				{Func: "SUM", Column: "amount", Alias: "total_amount"},
			},
			Windows: []olap.WindowFuncSpec{
				{Func: "RANK", OrderBy: "total_amount", OrderDesc: true, Alias: "rev_rank"},
			},
			OrderBy:   "total_amount",
			OrderDesc: true,
		},
	})
	olapReq := httptest.NewRequest(http.MethodPost, "/api/olap/query", bytes.NewReader(olapReqBody))
	olapReq.Header.Set("Content-Type", "application/json")
	olapRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, olapRec, olapReq)
	if olapRec.Code != http.StatusOK {
		t.Fatalf("POST /api/olap/query status=%d body=%s", olapRec.Code, olapRec.Body.String())
	}
	var olapResp struct {
		OK    bool              `json:"ok"`
		Count int               `json:"count"`
		Plan  olap.PhysicalPlan `json:"plan"`
		Rows  []olap.Row        `json:"rows"`
	}
	if err := json.Unmarshal(olapRec.Body.Bytes(), &olapResp); err != nil {
		t.Fatalf("unmarshal OLAP response: %v", err)
	}
	// ROLLUP over {us (300), eu (250)} produces 3 rows including grand total (550)
	if !olapResp.OK || olapResp.Count != 3 || len(olapResp.Plan.PushedPredicates["customers"]) != 1 {
		t.Fatalf("unexpected OLAP response: %+v", olapResp)
	}
	if olapResp.Rows[0]["total_amount"] != 550.0 || olapResp.Rows[0]["rev_rank"] != 1.0 {
		t.Fatalf("expected grand total 550.0 with rank 1, got %+v", olapResp.Rows[0])
	}

	// =========================================================================
	// 2. Service Mesh Sidecar, xDS Control Plane & P2C/EWMA Load Balancer
	// =========================================================================
	validSnap := servicemesh.ResourceSnapshot{
		Version: "v1.0.0",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name: "checkout-v1",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "ep-1", Address: "10.0.1.11:8080", Weight: 100, Zone: "us-east-1a"},
					{ID: "ep-2", Address: "10.0.1.12:8080", Weight: 100, Zone: "us-east-1b"},
				},
				OutlierPolicy: servicemesh.OutlierPolicy{
					Consecutive5xx:   2,
					BaseEjectionTime: 30 * time.Second,
					MaxEjectionTime:  2 * time.Minute,
				},
			},
			{
				Name: "checkout-shadow",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "ep-shadow-1", Address: "10.0.9.99:8080", Weight: 100},
				},
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:          "checkout-route",
				PathPrefix:    "/checkout",
				Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "checkout-v1", Weight: 100}},
				MirrorCluster: "checkout-shadow",
			},
		},
	}
	snapBody, _ := json.Marshal(validSnap)
	snapReq := httptest.NewRequest(http.MethodPost, "/api/servicemesh/snapshot", bytes.NewReader(snapBody))
	snapReq.Header.Set("Content-Type", "application/json")
	snapRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, snapRec, snapReq)
	if snapRec.Code != http.StatusOK {
		t.Fatalf("POST /api/servicemesh/snapshot status=%d body=%s", snapRec.Code, snapRec.Body.String())
	}

	// Eject ep-1 via consecutive 5xx outcomes so P2C routes exclusively to ep-2
	now := time.Now().UTC()
	app.ServiceMesh.Sidecar.RecordOutcome("checkout-v1", "ep-1", 503, 50*time.Millisecond, now)
	ejected := app.ServiceMesh.Sidecar.RecordOutcome("checkout-v1", "ep-1", 503, 50*time.Millisecond, now)
	if !ejected {
		t.Fatalf("expected ep-1 to be ejected after 2 consecutive 5xx responses")
	}

	routeBody, _ := json.Marshal(map[string]any{"path": "/checkout/pay"})
	routeReq := httptest.NewRequest(http.MethodPost, "/api/servicemesh/route", bytes.NewReader(routeBody))
	routeReq.Header.Set("Content-Type", "application/json")
	routeRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, routeRec, routeReq)
	if routeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/servicemesh/route status=%d body=%s", routeRec.Code, routeRec.Body.String())
	}
	var routeResp struct {
		OK         bool                      `json:"ok"`
		MTLSNodeID string                    `json:"mtls_node_id"`
		Decision   servicemesh.RouteDecision `json:"decision"`
	}
	if err := json.Unmarshal(routeRec.Body.Bytes(), &routeResp); err != nil {
		t.Fatalf("unmarshal servicemesh route: %v", err)
	}
	if routeResp.Decision.Endpoint.ID != "ep-2" || !routeResp.Decision.Mirrored || routeResp.MTLSNodeID == "" {
		t.Fatalf("expected P2C route to healthy ep-2 with shadow mirroring and mTLS node ID, got %+v", routeResp)
	}
	proxyBackends := app.ServiceMesh.ProxyBackendsForCluster("checkout-v1")
	if len(proxyBackends) != 2 {
		t.Fatalf("ProxyBackendsForCluster failed: len=%d", len(proxyBackends))
	}

	// =========================================================================
	// 3. Deterministic Event-Sourcing, CQRS Projections & Time-Travel Debugger
	// =========================================================================
	app.EventSourcing.Engine.RegisterUpcaster("WalletCredited", 1, 2, func(payload map[string]any) map[string]any {
		payload["currency"] = "USD"
		return payload
	})
	projectedBalances := make(map[string]float64)
	app.EventSourcing.Engine.RegisterProjection("wallet_balances", func(ev eventsource.DomainEvent) error {
		if d, ok := ev.Payload["delta_balance"].(float64); ok {
			projectedBalances[ev.StreamID] += d
		}
		return nil
	}, func() {
		projectedBalances = make(map[string]float64)
	})

	_, err = app.EventSourcing.AppendEvents(ctx, "wallet-77", 0,
		eventsource.DomainEvent{EventType: "WalletOpened", SchemaVersion: 1, Payload: map[string]any{"owner": "alice", "balance": 100.0}},
		eventsource.DomainEvent{EventType: "WalletCredited", SchemaVersion: 1, Payload: map[string]any{"delta_balance": 50.0}},
		eventsource.DomainEvent{EventType: "WalletDebited", SchemaVersion: 1, Payload: map[string]any{"delta_balance": -30.0}},
	)
	if err != nil {
		t.Fatalf("EventSourcing.AppendEvents failed: %v", err)
	}
	if _, err := app.EventSourcing.Engine.SaveSnapshot("wallet-77", 2); err != nil {
		t.Fatalf("SaveSnapshot failed: %v", err)
	}

	anonTTReq := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/eventsource/timetravel?stream_id=wallet-77&version=2&compare_to=3", nil)
	anonTTRec := httptest.NewRecorder()
	app.Router.ServeHTTP(anonTTRec, anonTTReq)
	if anonTTRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on anonymous /_rawgo/inspector/eventsource/timetravel, got %d", anonTTRec.Code)
	}

	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
	})
	esAdminTok, err := app.TokenSigner.Sign("es-admin", time.Minute, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	ttReq := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/eventsource/timetravel?stream_id=wallet-77&version=2&compare_to=3", nil)
	ttReq.Header.Set("Authorization", "Bearer "+esAdminTok)
	ttRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, ttRec, ttReq)
	if ttRec.Code != http.StatusOK {
		t.Fatalf("GET /_rawgo/inspector/eventsource/timetravel status=%d body=%s", ttRec.Code, ttRec.Body.String())
	}
	var ttResp struct {
		OK              bool                             `json:"ok"`
		PersistedEvents int                              `json:"persisted_events"`
		Inspection      eventsource.TimeTravelInspection `json:"inspection"`
		Diffs           []eventsource.StateDiffEntry     `json:"diffs"`
	}
	if err := json.Unmarshal(ttRec.Body.Bytes(), &ttResp); err != nil {
		t.Fatalf("unmarshal timetravel response: %v", err)
	}
	if !ttResp.OK || ttResp.PersistedEvents != 3 || ttResp.Inspection.State["balance"] != 150.0 || ttResp.Inspection.State["currency"] != "USD" {
		t.Fatalf("unexpected time-travel inspection at v2: %+v", ttResp)
	}
	if len(ttResp.Diffs) != 1 || ttResp.Diffs[0].Field != "balance" || ttResp.Diffs[0].After != 120.0 {
		t.Fatalf("expected balance diff 150 -> 120 between v2 and v3, got %+v", ttResp.Diffs)
	}

	// =========================================================================
	// 4. Constraint Satisfaction, MILP & SLA-Aware Resource Scheduler (`solver`)
	// =========================================================================
	milpBody, _ := json.Marshal(solver.LPModel{
		NumVars:     2,
		Objective:   []float64{5, 8},
		Maximize:    true,
		IntegerVars: []int{0, 1},
		Constraints: []solver.LinearConstraint{
			{Coeffs: []float64{1, 1}, Op: solver.OpLE, RHS: 6},
			{Coeffs: []float64{5, 9}, Op: solver.OpLE, RHS: 45},
		},
	})
	milpReq := httptest.NewRequest(http.MethodPost, "/api/solver/milp", bytes.NewReader(milpBody))
	milpReq.Header.Set("Content-Type", "application/json")
	milpRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, milpRec, milpReq)
	if milpRec.Code != http.StatusOK {
		t.Fatalf("POST /api/solver/milp status=%d body=%s", milpRec.Code, milpRec.Body.String())
	}
	var milpResp struct {
		OK       bool              `json:"ok"`
		Solution solver.LPSolution `json:"solution"`
	}
	if err := json.Unmarshal(milpRec.Body.Bytes(), &milpResp); err != nil {
		t.Fatalf("unmarshal MILP response: %v", err)
	}
	if !milpResp.OK || math.Abs(milpResp.Solution.ObjectiveValue-40.0) > 1e-4 {
		t.Fatalf("expected MILP objective 40.0, got %+v", milpResp)
	}

	placeBody, _ := json.Marshal(map[string]any{
		"nodes": []solver.NodeCapacity{
			{NodeID: "node-1", CPUMillis: 4000, MemoryMB: 8192, GPUs: 1, Labels: map[string]string{"tier": "gpu"}},
			{NodeID: "node-2", CPUMillis: 4000, MemoryMB: 8192, GPUs: 0, Labels: map[string]string{"tier": "cpu"}},
		},
		"workloads": []solver.WorkloadSpec{
			{WorkloadID: "job-ai", CPUMillis: 2000, MemoryMB: 4096, GPUs: 1, RequiredLabels: map[string]string{"tier": "gpu"}},
			{WorkloadID: "job-ha-1", CPUMillis: 1000, MemoryMB: 1024, AntiAffinityGroup: "ha-pair"},
			{WorkloadID: "job-ha-2", CPUMillis: 1000, MemoryMB: 1024, AntiAffinityGroup: "ha-pair"},
		},
	})
	placeReq := httptest.NewRequest(http.MethodPost, "/api/solver/placement", bytes.NewReader(placeBody))
	placeReq.Header.Set("Content-Type", "application/json")
	placeRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, placeRec, placeReq)
	if placeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/solver/placement status=%d body=%s", placeRec.Code, placeRec.Body.String())
	}
	var placeResp struct {
		OK                   bool                   `json:"ok"`
		Placement            solver.PlacementResult `json:"placement"`
		SchedulerAssignments map[string]string      `json:"scheduler_assignments"`
	}
	if err := json.Unmarshal(placeRec.Body.Bytes(), &placeResp); err != nil {
		t.Fatalf("unmarshal placement response: %v", err)
	}
	if placeResp.Placement.Assignments["job-ai"] != "node-1" ||
		placeResp.Placement.Assignments["job-ha-1"] == placeResp.Placement.Assignments["job-ha-2"] ||
		placeResp.SchedulerAssignments["job-ai"] != "node-1" {
		t.Fatalf("unexpected solver placement response: %+v", placeResp)
	}
}
