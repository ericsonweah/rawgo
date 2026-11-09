package graph

import (
	"context"
	"math"
	"testing"
)

func TestGraphEngineCypherGremlinDijkstraAStarPageRankAndCommunities(t *testing.T) {
	eng := NewEngine()

	// 1. Upsert labeled property nodes
	users := []Node{
		{ID: "u-alice", Labels: []string{"User", "Engineer"}, Properties: map[string]any{"name": "Alice", "role": "staff", "score": 95, "x": 0.0, "y": 0.0}},
		{ID: "u-bob", Labels: []string{"User", "Engineer"}, Properties: map[string]any{"name": "Bob", "role": "senior", "score": 82, "x": 1.0, "y": 1.0}},
		{ID: "u-carol", Labels: []string{"User", "Engineer"}, Properties: map[string]any{"name": "Carol", "role": "principal", "score": 98, "x": 2.0, "y": 2.0}},
		{ID: "u-dave", Labels: []string{"User", "Security"}, Properties: map[string]any{"name": "Dave", "role": "secops", "score": 77, "x": 5.0, "y": 5.0}},
		{ID: "u-erin", Labels: []string{"User", "Security"}, Properties: map[string]any{"name": "Erin", "role": "secops", "score": 88, "x": 6.0, "y": 6.0}},
	}
	for _, u := range users {
		if _, err := eng.UpsertNode(u); err != nil {
			t.Fatalf("UpsertNode(%s) failed: %v", u.ID, err)
		}
	}

	// 2. Upsert directed weighted edges (two communities with a bridge)
	edges := []Edge{
		{From: "u-alice", To: "u-bob", Type: "FOLLOWS", Weight: 1.0},
		{From: "u-bob", To: "u-alice", Type: "FOLLOWS", Weight: 1.0},
		{From: "u-bob", To: "u-carol", Type: "FOLLOWS", Weight: 1.5},
		{From: "u-carol", To: "u-alice", Type: "FOLLOWS", Weight: 1.0},
		{From: "u-alice", To: "u-carol", Type: "FOLLOWS", Weight: 10.0}, // expensive direct edge so Dijkstra prefers u-alice -> u-bob -> u-carol
		{From: "u-carol", To: "u-dave", Type: "REVIEWS", Weight: 0.5},
		{From: "u-dave", To: "u-erin", Type: "FOLLOWS", Weight: 1.0},
		{From: "u-erin", To: "u-dave", Type: "FOLLOWS", Weight: 1.0},
	}
	for _, e := range edges {
		if _, err := eng.UpsertEdge(e); err != nil {
			t.Fatalf("UpsertEdge(%s->%s) failed: %v", e.From, e.To, err)
		}
	}

	// 3. Verify Cypher variable-length pattern matching + WHERE + ORDER BY + LIMIT
	cypher := `MATCH (a:User {name: "Alice"})-[:FOLLOWS*1..2]->(b:User) WHERE b.score >= 80 AND a.id <> b.id RETURN a.id, b.id, b.name, path ORDER BY b.score DESC LIMIT 5`
	res, err := eng.ExecuteCypher(context.Background(), cypher)
	if err != nil {
		t.Fatalf("ExecuteCypher failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 Cypher rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["b.id"] != "u-carol" || res.Rows[1]["b.id"] != "u-bob" {
		t.Fatalf("expected [u-carol, u-bob] ordered by score DESC, got %+v", res.Rows)
	}

	// 4. Verify Gremlin-style fluent traversal DSL
	names := eng.V("u-alice").Out("FOLLOWS").Out("FOLLOWS").HasLabel("Engineer").Dedup().Values("name")
	if len(names) == 0 {
		t.Fatalf("expected non-empty Gremlin traversal values")
	}

	// 5. Verify Weighted Dijkstra & Heuristic A* shortest paths
	dijkstraPath, err := eng.ShortestPathDijkstra("u-alice", "u-carol", "FOLLOWS")
	if err != nil {
		t.Fatalf("ShortestPathDijkstra failed: %v", err)
	}
	if len(dijkstraPath.NodeIDs) != 3 || dijkstraPath.NodeIDs[1] != "u-bob" || math.Abs(dijkstraPath.TotalWeight-2.5) > 1e-6 {
		t.Fatalf("expected path [u-alice u-bob u-carol] with weight 2.5, got %+v", dijkstraPath)
	}

	aStarPath, err := eng.ShortestPathAStar("u-alice", "u-carol", func(cur, goal Node) float64 {
		cx, _ := toFloat64(cur.Properties["x"])
		cy, _ := toFloat64(cur.Properties["y"])
		gx, _ := toFloat64(goal.Properties["x"])
		gy, _ := toFloat64(goal.Properties["y"])
		return math.Hypot(gx-cx, gy-cy) * 0.1
	}, "FOLLOWS")
	if err != nil {
		t.Fatalf("ShortestPathAStar failed: %v", err)
	}
	if len(aStarPath.NodeIDs) != 3 || aStarPath.NodeIDs[2] != "u-carol" {
		t.Fatalf("unexpected A* path: %+v", aStarPath)
	}

	// 6. Verify PageRank & Label Propagation community detection
	ranks := eng.PageRank(PageRankOptions{DampingFactor: 0.85, MaxIterations: 100, Tolerance: 1e-7})
	if len(ranks) != 5 {
		t.Fatalf("expected 5 PageRank scores, got %d", len(ranks))
	}
	sum := 0.0
	for _, r := range ranks {
		sum += r
	}
	if math.Abs(sum-1.0) > 1e-4 {
		t.Fatalf("expected PageRank scores to sum to 1.0, got %.6f", sum)
	}

	communities := eng.DetectCommunities(20)
	if communities["u-alice"] != communities["u-bob"] || communities["u-dave"] != communities["u-erin"] {
		t.Fatalf("expected Alice/Bob in same community and Dave/Erin in same community: %+v", communities)
	}
	if communities["u-alice"] == communities["u-dave"] {
		t.Fatalf("expected Engineer cluster and Security cluster to have distinct communities: %+v", communities)
	}

	// 7. Verify SnapshotJSON & RestoreJSON
	snapBytes, err := eng.SnapshotJSON()
	if err != nil {
		t.Fatalf("SnapshotJSON failed: %v", err)
	}
	cloned := NewEngine()
	if err := cloned.RestoreJSON(snapBytes); err != nil {
		t.Fatalf("RestoreJSON failed: %v", err)
	}
	if len(cloned.AllNodes()) != 5 || len(cloned.AllEdges()) != len(edges) {
		t.Fatalf("restored graph counts mismatch: nodes=%d edges=%d", len(cloned.AllNodes()), len(cloned.AllEdges()))
	}
}
