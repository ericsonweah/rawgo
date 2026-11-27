package geodb

import (
	"errors"
	"strings"
	"testing"
)

func TestGeoRouterDataSovereigntyLatencySplittingAndCausalReadYourOwnWrites(t *testing.T) {
	router := NewGeoRouter("eu-coord")

	// Register EU-ONLY primary + two EU-ONLY read replicas, and a US-ONLY primary + replica
	router.RegisterNode(RegionNode{
		NodeID: "eu-frankfurt-primary", Region: "eu-central-1", Zone: ZoneEUOnly,
		Role: RolePrimary, Healthy: true, LatencyMs: 14.0, AppliedLSN: 100,
		AppliedHLC: HLCTimestamp{WallTimeMs: 1700000000000, Logical: 1, NodeID: "eu-frankfurt-primary"},
	})
	router.RegisterNode(RegionNode{
		NodeID: "eu-dublin-replica", Region: "eu-west-1", Zone: ZoneEUOnly,
		Role: RoleReplica, Healthy: true, LatencyMs: 4.2, AppliedLSN: 100,
		AppliedHLC: HLCTimestamp{WallTimeMs: 1700000000000, Logical: 1, NodeID: "eu-frankfurt-primary"},
	})
	router.RegisterNode(RegionNode{
		NodeID: "eu-paris-replica", Region: "eu-west-3", Zone: ZoneEUOnly,
		Role: RoleReplica, Healthy: true, LatencyMs: 8.5, AppliedLSN: 100,
		AppliedHLC: HLCTimestamp{WallTimeMs: 1700000000000, Logical: 1, NodeID: "eu-frankfurt-primary"},
	})
	router.RegisterNode(RegionNode{
		NodeID: "us-virginia-primary", Region: "us-east-1", Zone: ZoneUSOnly,
		Role: RolePrimary, Healthy: true, LatencyMs: 2.0, AppliedLSN: 200,
		AppliedHLC: HLCTimestamp{WallTimeMs: 1700000000000, Logical: 1, NodeID: "us-virginia-primary"},
	})

	// Pin "eu_citizens" table to EU-ONLY sovereignty zone
	router.SetTablePolicy(TableResidencyPolicy{
		Table:                      "eu_citizens",
		RequiredZone:               ZoneEUOnly,
		AllowCrossZoneReadReplicas: false,
	})

	// 1. Attempt to query "eu_citizens" with US-ONLY residency override -> must fail at compilation time!
	_, err := router.CompileAndRoute(QueryIntent{
		SQL:          "SELECT id, email FROM eu_citizens WHERE id = 'usr-1'",
		Table:        "eu_citizens",
		RequiredZone: ZoneUSOnly,
	})
	if !errors.Is(err, ErrDataSovereigntyViolation) {
		t.Fatalf("expected ErrDataSovereigntyViolation for US-ONLY query on EU-ONLY table, got %v", err)
	}

	// 2. Compile a write on "eu_citizens" -> must route to "eu-frankfurt-primary" (even though US primary has lower latency)
	writePlan, err := router.CompileAndRoute(QueryIntent{
		SQL:   "INSERT INTO eu_citizens (id, email) VALUES ('usr-101', 'hanna@berlin.de')",
		Table: "eu_citizens",
	})
	if err != nil {
		t.Fatalf("CompileAndRoute write failed: %v", err)
	}
	if !writePlan.IsWrite || writePlan.SelectedNode.NodeID != "eu-frankfurt-primary" || writePlan.EnforcedZone != ZoneEUOnly {
		t.Fatalf("expected write routed to eu-frankfurt-primary in EU-ONLY, got %+v", writePlan)
	}

	// 3. Record write commit at LSN=105 on "eu-frankfurt-primary" and obtain CausalToken
	tok, encodedTok, err := router.RecordWriteCommit("eu-frankfurt-primary", "usr-101", 105, 1700000005000)
	if err != nil || tok.MinLSN != 105 {
		t.Fatalf("RecordWriteCommit failed: tok=%+v err=%v", tok, err)
	}

	// 4. Immediately issue Read-Your-Own-Writes SELECT with CausalToken while both EU replicas are still at LSN=100:
	// Both replicas must be fenced (FencedStaleReplicas=2) and the query must fall back to "eu-frankfurt-primary"!
	ryowPlan, err := router.CompileAndRoute(QueryIntent{
		SQL:         "SELECT id, email FROM eu_citizens WHERE id = 'usr-101'",
		Table:       "eu_citizens",
		CausalToken: encodedTok,
	})
	if err != nil {
		t.Fatalf("CompileAndRoute RYOW failed: %v", err)
	}
	if !ryowPlan.UsedCausalFallbackToPrimary || ryowPlan.FencedStaleReplicas != 2 || ryowPlan.SelectedNode.NodeID != "eu-frankfurt-primary" {
		t.Fatalf("expected causal fallback to eu-frankfurt-primary with 2 fenced replicas, got %+v", ryowPlan)
	}

	// 5. Advance "eu-paris-replica" (latency 8.5ms) to LSN=105 while "eu-dublin-replica" (4.2ms) lags at LSN=100:
	// Router must fence Dublin and select Paris!
	router.UpdateNodeState("eu-paris-replica", true, 8.5, 105, tok.MinHLC)
	caughtUpPlan, err := router.CompileAndRoute(QueryIntent{
		SQL:         "SELECT id, email FROM eu_citizens WHERE id = 'usr-101'",
		Table:       "eu_citizens",
		CausalToken: encodedTok,
	})
	if err != nil {
		t.Fatalf("CompileAndRoute after Paris caught up failed: %v", err)
	}
	if caughtUpPlan.UsedCausalFallbackToPrimary || caughtUpPlan.FencedStaleReplicas != 1 || caughtUpPlan.SelectedNode.NodeID != "eu-paris-replica" {
		t.Fatalf("expected caught-up eu-paris-replica with 1 fenced replica (Dublin), got %+v", caughtUpPlan)
	}
	if !strings.Contains(caughtUpPlan.CompiledSQL, "zone=EU-ONLY") {
		t.Fatalf("expected residency comment in CompiledSQL, got %s", caughtUpPlan.CompiledSQL)
	}
}
