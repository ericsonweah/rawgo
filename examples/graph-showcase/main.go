package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/graph"
)

func RunShowcase() (string, error) {
	eng := graph.NewEngine()
	_, _ = eng.UpsertNode(graph.Node{ID: "user:alice", Labels: []string{"User"}, Properties: map[string]any{"name": "Alice", "score": 95}})
	_, _ = eng.UpsertNode(graph.Node{ID: "user:bob", Labels: []string{"User"}, Properties: map[string]any{"name": "Bob", "score": 88}})
	_, _ = eng.UpsertNode(graph.Node{ID: "user:carol", Labels: []string{"User"}, Properties: map[string]any{"name": "Carol", "score": 92}})

	_, _ = eng.UpsertEdge(graph.Edge{From: "user:alice", To: "user:bob", Type: "FOLLOWS", Weight: 1.0})
	_, _ = eng.UpsertEdge(graph.Edge{From: "user:bob", To: "user:carol", Type: "FOLLOWS", Weight: 1.5})

	res, err := eng.ExecuteCypher(context.Background(), `MATCH (a:User {name: "Alice"})-[:FOLLOWS*1..2]->(b:User) WHERE b.score >= 85 RETURN b.id, b.name ORDER BY b.score DESC`)
	if err != nil {
		return "", err
	}
	path, err := eng.ShortestPathDijkstra("user:alice", "user:carol", "FOLLOWS")
	if err != nil {
		return "", err
	}
	ranks := eng.PageRank(graph.PageRankOptions{DampingFactor: 0.85})
	return fmt.Sprintf("cypher_rows=%d path_hops=%d carol_rank=%.3f", len(res.Rows), path.Hops, ranks["user:carol"]), nil
}

func main() {
	summary, err := RunShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(summary)
}
