# `github.com/ericsonweah/rawgo/primitives/graph`

Zero-dependency distributed property graph database, Cypher/Gremlin-style pattern query evaluator, shortest-path (Dijkstra & A*), PageRank, and label-propagation community detection engine for Go.

## Capabilities

- **Adjacency-List Property Graph Storage (`Engine`, `Node`, `Edge`)**:
  - Label-indexed nodes with arbitrary JSON-serializable property maps and monotonic versions.
  - Directed, weighted, typed edges with outgoing and incoming adjacency lists for $O(1)$ neighborhood lookup.
  - Snapshot and restore (`SnapshotJSON`, `RestoreJSON`) for durable replication.
- **Cypher-Style ASCII Pattern Matching (`ExecuteCypher`)**:
  - Parses and evaluates `MATCH (a:User)-[:FOLLOWS*1..3]->(b:User) WHERE ... RETURN ... ORDER BY ... LIMIT ...` queries.
  - Supports multi-hop variable-length paths (`*min..max`), inline property filters (`{role: "admin"}`), comparison predicates (`=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `CONTAINS`, `STARTS WITH`), `ORDER BY`, and `LIMIT`.
- **Gremlin-Style Fluent Traversal DSL (`V`, `HasLabel`, `Has`, `Out`, `In`, `Both`, `RepeatOut`, `Dedup`, `Values`)**:
  - Composable step pipeline for imperative/functional graph traversals.
- **Graph Analytics & Shortest Path (`ShortestPathDijkstra`, `ShortestPathAStar`, `PageRank`, `DetectCommunities`)**:
  - Weighted Dijkstra and heuristic A* shortest-path search.
  - Iterative power-method PageRank with sink redistribution and damping factor (`0.85`).
  - Deterministic Label Propagation community detection.
