package graph

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrNodeNotFound     = errors.New("graph: node not found")
	ErrEdgeNotFound     = errors.New("graph: edge not found")
	ErrInvalidNode      = errors.New("graph: invalid node")
	ErrInvalidEdge      = errors.New("graph: invalid edge")
	ErrPathNotFound     = errors.New("graph: path not found")
	ErrCypherSyntax     = errors.New("graph: invalid Cypher query syntax")
	ErrTraversalStopped = errors.New("graph: traversal stopped")
)

// Direction specifies edge traversal direction.
type Direction string

const (
	DirectionOut  Direction = "OUT"
	DirectionIn   Direction = "IN"
	DirectionBoth Direction = "BOTH"
)

// Node represents a labeled property-graph vertex.
type Node struct {
	ID         string         `json:"id"`
	Labels     []string       `json:"labels,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
	Version    uint64         `json:"version"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

// Clone returns a deep copy of Node.
func (n Node) Clone() Node {
	out := n
	if len(n.Labels) > 0 {
		out.Labels = append([]string(nil), n.Labels...)
	}
	if len(n.Properties) > 0 {
		out.Properties = make(map[string]any, len(n.Properties))
		for k, v := range n.Properties {
			out.Properties[k] = v
		}
	}
	return out
}

// HasLabel reports whether the node has the given label (case-sensitive).
func (n Node) HasLabel(label string) bool {
	label = strings.TrimSpace(label)
	if label == "" {
		return true
	}
	for _, l := range n.Labels {
		if l == label {
			return true
		}
	}
	return false
}

// Edge represents a directed, typed, weighted relationship between two nodes.
type Edge struct {
	ID         string         `json:"id"`
	From       string         `json:"from"`
	To         string         `json:"to"`
	Type       string         `json:"type"`
	Weight     float64        `json:"weight"`
	Properties map[string]any `json:"properties,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// Clone returns a deep copy of Edge.
func (e Edge) Clone() Edge {
	out := e
	if len(e.Properties) > 0 {
		out.Properties = make(map[string]any, len(e.Properties))
		for k, v := range e.Properties {
			out.Properties[k] = v
		}
	}
	return out
}

// EffectiveWeight returns Weight if positive, or 1.0 by default.
func (e Edge) EffectiveWeight() float64 {
	if e.Weight > 0 {
		return e.Weight
	}
	return 1.0
}

// Engine is a concurrency-safe property graph database engine.
type Engine struct {
	mu            sync.RWMutex
	nodes         map[string]Node
	edges         map[string]Edge
	outEdges      map[string]map[string]struct{}
	inEdges       map[string]map[string]struct{}
	labelIndex    map[string]map[string]struct{}
	edgeTypeIndex map[string]map[string]struct{}
}

// NewEngine creates an empty property graph database engine.
func NewEngine() *Engine {
	return &Engine{
		nodes:         make(map[string]Node),
		edges:         make(map[string]Edge),
		outEdges:      make(map[string]map[string]struct{}),
		inEdges:       make(map[string]map[string]struct{}),
		labelIndex:    make(map[string]map[string]struct{}),
		edgeTypeIndex: make(map[string]map[string]struct{}),
	}
}

// UpsertNode inserts or updates a node and updates secondary label indexes.
func (g *Engine) UpsertNode(n Node) (Node, error) {
	n.ID = strings.TrimSpace(n.ID)
	if n.ID == "" {
		return Node{}, fmt.Errorf("%w: empty node ID", ErrInvalidNode)
	}
	now := time.Now().UTC()

	g.mu.Lock()
	defer g.mu.Unlock()

	if prev, exists := g.nodes[n.ID]; exists {
		for _, lbl := range prev.Labels {
			if set, ok := g.labelIndex[lbl]; ok {
				delete(set, n.ID)
			}
		}
		n.Version = prev.Version + 1
		if n.CreatedAt.IsZero() {
			n.CreatedAt = prev.CreatedAt
		}
	} else {
		n.Version = 1
		if n.CreatedAt.IsZero() {
			n.CreatedAt = now
		}
	}
	n.UpdatedAt = now
	if n.Properties == nil {
		n.Properties = make(map[string]any)
	}

	dedupLabels := make([]string, 0, len(n.Labels))
	seen := make(map[string]struct{}, len(n.Labels))
	for _, lbl := range n.Labels {
		clean := strings.TrimSpace(lbl)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; !ok {
			seen[clean] = struct{}{}
			dedupLabels = append(dedupLabels, clean)
		}
	}
	sort.Strings(dedupLabels)
	n.Labels = dedupLabels

	stored := n.Clone()
	g.nodes[n.ID] = stored
	for _, lbl := range stored.Labels {
		if g.labelIndex[lbl] == nil {
			g.labelIndex[lbl] = make(map[string]struct{})
		}
		g.labelIndex[lbl][n.ID] = struct{}{}
	}
	return stored.Clone(), nil
}

// GetNode retrieves a node by ID.
func (g *Engine) GetNode(id string) (Node, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	n, ok := g.nodes[strings.TrimSpace(id)]
	if !ok {
		return Node{}, false
	}
	return n.Clone(), true
}

// DeleteNode removes a node and all incident edges.
func (g *Engine) DeleteNode(id string) error {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()

	n, ok := g.nodes[id]
	if !ok {
		return ErrNodeNotFound
	}
	for _, lbl := range n.Labels {
		if set, ok := g.labelIndex[lbl]; ok {
			delete(set, id)
		}
	}
	for edgeID := range g.outEdges[id] {
		g.removeEdgeLocked(edgeID)
	}
	for edgeID := range g.inEdges[id] {
		g.removeEdgeLocked(edgeID)
	}
	delete(g.outEdges, id)
	delete(g.inEdges, id)
	delete(g.nodes, id)
	return nil
}

// UpsertEdge inserts or updates a directed edge between two nodes.
// If either endpoint node does not exist yet, a placeholder node is automatically created.
func (g *Engine) UpsertEdge(e Edge) (Edge, error) {
	e.From = strings.TrimSpace(e.From)
	e.To = strings.TrimSpace(e.To)
	e.Type = strings.TrimSpace(e.Type)
	if e.From == "" || e.To == "" || e.Type == "" {
		return Edge{}, fmt.Errorf("%w: from, to, and type are required", ErrInvalidEdge)
	}
	if strings.TrimSpace(e.ID) == "" {
		e.ID = fmt.Sprintf("%s-[%s]->%s", e.From, e.Type, e.To)
	}
	if e.Weight <= 0 {
		e.Weight = 1.0
	}
	now := time.Now().UTC()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	if e.Properties == nil {
		e.Properties = make(map[string]any)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.nodes[e.From]; !ok {
		g.nodes[e.From] = Node{
			ID:         e.From,
			Properties: make(map[string]any),
			Version:    1,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
	}
	if _, ok := g.nodes[e.To]; !ok {
		g.nodes[e.To] = Node{
			ID:         e.To,
			Properties: make(map[string]any),
			Version:    1,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
	}

	if _, exists := g.edges[e.ID]; exists {
		g.removeEdgeLocked(e.ID)
	}

	stored := e.Clone()
	g.edges[e.ID] = stored
	if g.outEdges[e.From] == nil {
		g.outEdges[e.From] = make(map[string]struct{})
	}
	g.outEdges[e.From][e.ID] = struct{}{}
	if g.inEdges[e.To] == nil {
		g.inEdges[e.To] = make(map[string]struct{})
	}
	g.inEdges[e.To][e.ID] = struct{}{}
	if g.edgeTypeIndex[e.Type] == nil {
		g.edgeTypeIndex[e.Type] = make(map[string]struct{})
	}
	g.edgeTypeIndex[e.Type][e.ID] = struct{}{}

	return stored.Clone(), nil
}

func (g *Engine) removeEdgeLocked(edgeID string) {
	e, ok := g.edges[edgeID]
	if !ok {
		return
	}
	if set, ok := g.outEdges[e.From]; ok {
		delete(set, edgeID)
	}
	if set, ok := g.inEdges[e.To]; ok {
		delete(set, edgeID)
	}
	if set, ok := g.edgeTypeIndex[e.Type]; ok {
		delete(set, edgeID)
	}
	delete(g.edges, edgeID)
}

// GetEdge retrieves an edge by ID.
func (g *Engine) GetEdge(id string) (Edge, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	e, ok := g.edges[strings.TrimSpace(id)]
	if !ok {
		return Edge{}, false
	}
	return e.Clone(), true
}

// DeleteEdge removes an edge by ID.
func (g *Engine) DeleteEdge(id string) error {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.edges[id]; !ok {
		return ErrEdgeNotFound
	}
	g.removeEdgeLocked(id)
	return nil
}

// AllNodes returns all nodes sorted deterministically by ID.
func (g *Engine) AllNodes() []Node {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]Node, 0, len(g.nodes))
	for _, n := range g.nodes {
		out = append(out, n.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// AllEdges returns all edges sorted deterministically by ID.
func (g *Engine) AllEdges() []Edge {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]Edge, 0, len(g.edges))
	for _, e := range g.edges {
		out = append(out, e.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Neighbors returns adjacent nodes and connecting edges from nodeID along direction and optional edgeTypes.
func (g *Engine) Neighbors(nodeID string, dir Direction, edgeTypes ...string) ([]Node, []Edge) {
	nodeID = strings.TrimSpace(nodeID)
	typeSet := make(map[string]struct{}, len(edgeTypes))
	for _, t := range edgeTypes {
		if clean := strings.TrimSpace(t); clean != "" {
			typeSet[clean] = struct{}{}
		}
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	var edges []Edge
	collect := func(edgeIDs map[string]struct{}, incoming bool) {
		for eid := range edgeIDs {
			e, ok := g.edges[eid]
			if !ok {
				continue
			}
			if len(typeSet) > 0 {
				if _, match := typeSet[e.Type]; !match {
					continue
				}
			}
			edges = append(edges, e.Clone())
		}
		_ = incoming
	}

	switch dir {
	case DirectionIn:
		collect(g.inEdges[nodeID], true)
	case DirectionBoth:
		collect(g.outEdges[nodeID], false)
		collect(g.inEdges[nodeID], true)
	default:
		collect(g.outEdges[nodeID], false)
	}

	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
	seenNodes := make(map[string]struct{}, len(edges))
	var nodes []Node
	for _, e := range edges {
		targetID := e.To
		if dir == DirectionIn || (dir == DirectionBoth && e.To == nodeID) {
			targetID = e.From
		}
		if _, seen := seenNodes[targetID]; seen {
			continue
		}
		seenNodes[targetID] = struct{}{}
		if n, ok := g.nodes[targetID]; ok {
			nodes = append(nodes, n.Clone())
		}
	}
	return nodes, edges
}

// Snapshot represents a serializable graph state snapshot.
type Snapshot struct {
	Nodes     []Node    `json:"nodes"`
	Edges     []Edge    `json:"edges"`
	CreatedAt time.Time `json:"created_at"`
}

// SnapshotJSON serializes the entire graph state to deterministic JSON.
func (g *Engine) SnapshotJSON() ([]byte, error) {
	snap := Snapshot{
		Nodes:     g.AllNodes(),
		Edges:     g.AllEdges(),
		CreatedAt: time.Now().UTC(),
	}
	return json.Marshal(snap)
}

// RestoreJSON loads nodes and edges from a SnapshotJSON payload.
func (g *Engine) RestoreJSON(data []byte) error {
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	for _, n := range snap.Nodes {
		if _, err := g.UpsertNode(n); err != nil {
			return err
		}
	}
	for _, e := range snap.Edges {
		if _, err := g.UpsertEdge(e); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// Shortest Path: Weighted Dijkstra & Heuristic A*
// ============================================================================

// PathResult describes a path between two vertices in the property graph.
type PathResult struct {
	Nodes       []Node   `json:"nodes"`
	Edges       []Edge   `json:"edges"`
	NodeIDs     []string `json:"node_ids"`
	TotalWeight float64  `json:"total_weight"`
	Hops        int      `json:"hops"`
}

type priorityQueueItem struct {
	nodeID   string
	priority float64
	cost     float64
	index    int
}

type priorityQueue []*priorityQueueItem

func (pq priorityQueue) Len() int           { return len(pq) }
func (pq priorityQueue) Less(i, j int) bool { return pq[i].priority < pq[j].priority }
func (pq priorityQueue) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}
func (pq *priorityQueue) Push(x any) {
	item := x.(*priorityQueueItem)
	item.index = len(*pq)
	*pq = append(*pq, item)
}
func (pq *priorityQueue) Pop() any {
	old := *pq
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.index = -1
	*pq = old[0 : n-1]
	return item
}

// ShortestPathDijkstra computes the minimum-weight directed path from fromID to toID.
func (g *Engine) ShortestPathDijkstra(fromID, toID string, edgeTypes ...string) (PathResult, error) {
	return g.ShortestPathAStar(fromID, toID, nil, edgeTypes...)
}

// ShortestPathAStar computes the minimum-weight directed path from fromID to toID using an optional heuristic h(current, goal).
func (g *Engine) ShortestPathAStar(fromID, toID string, heuristic func(current, goal Node) float64, edgeTypes ...string) (PathResult, error) {
	fromID = strings.TrimSpace(fromID)
	toID = strings.TrimSpace(toID)

	g.mu.RLock()
	defer g.mu.RUnlock()

	startNode, ok := g.nodes[fromID]
	if !ok {
		return PathResult{}, fmt.Errorf("%w: %s", ErrNodeNotFound, fromID)
	}
	goalNode, ok := g.nodes[toID]
	if !ok {
		return PathResult{}, fmt.Errorf("%w: %s", ErrNodeNotFound, toID)
	}
	if fromID == toID {
		return PathResult{
			Nodes:       []Node{startNode.Clone()},
			NodeIDs:     []string{fromID},
			TotalWeight: 0,
			Hops:        0,
		}, nil
	}

	typeSet := make(map[string]struct{}, len(edgeTypes))
	for _, t := range edgeTypes {
		if clean := strings.TrimSpace(t); clean != "" {
			typeSet[clean] = struct{}{}
		}
	}

	gScore := map[string]float64{fromID: 0}
	prevNode := make(map[string]string)
	prevEdge := make(map[string]Edge)
	visited := make(map[string]bool)

	pq := &priorityQueue{}
	heap.Init(pq)
	initialH := 0.0
	if heuristic != nil {
		initialH = heuristic(startNode, goalNode)
	}
	heap.Push(pq, &priorityQueueItem{nodeID: fromID, priority: initialH, cost: 0})

	for pq.Len() > 0 {
		curr := heap.Pop(pq).(*priorityQueueItem)
		if curr.nodeID == toID {
			return g.reconstructPathLocked(fromID, toID, prevNode, prevEdge, curr.cost), nil
		}
		if visited[curr.nodeID] {
			continue
		}
		visited[curr.nodeID] = true

		// Sort outgoing edge IDs for deterministic tie-breaking
		edgeIDs := make([]string, 0, len(g.outEdges[curr.nodeID]))
		for eid := range g.outEdges[curr.nodeID] {
			edgeIDs = append(edgeIDs, eid)
		}
		sort.Strings(edgeIDs)

		for _, eid := range edgeIDs {
			edge := g.edges[eid]
			if len(typeSet) > 0 {
				if _, match := typeSet[edge.Type]; !match {
					continue
				}
			}
			tentative := gScore[curr.nodeID] + edge.EffectiveWeight()
			bestSoFar, seen := gScore[edge.To]
			if !seen || tentative < bestSoFar {
				gScore[edge.To] = tentative
				prevNode[edge.To] = curr.nodeID
				prevEdge[edge.To] = edge
				hVal := 0.0
				if heuristic != nil {
					if targetNode, exists := g.nodes[edge.To]; exists {
						hVal = heuristic(targetNode, goalNode)
					}
				}
				heap.Push(pq, &priorityQueueItem{
					nodeID:   edge.To,
					priority: tentative + hVal,
					cost:     tentative,
				})
			}
		}
	}

	return PathResult{}, ErrPathNotFound
}

func (g *Engine) reconstructPathLocked(fromID, toID string, prevNode map[string]string, prevEdge map[string]Edge, totalCost float64) PathResult {
	var revIDs []string
	var revEdges []Edge
	cur := toID
	for cur != "" {
		revIDs = append(revIDs, cur)
		if cur == fromID {
			break
		}
		e := prevEdge[cur]
		revEdges = append(revEdges, e.Clone())
		cur = prevNode[cur]
	}
	nodeIDs := make([]string, len(revIDs))
	nodes := make([]Node, 0, len(revIDs))
	for i := range revIDs {
		nid := revIDs[len(revIDs)-1-i]
		nodeIDs[i] = nid
		if n, ok := g.nodes[nid]; ok {
			nodes = append(nodes, n.Clone())
		}
	}
	edges := make([]Edge, len(revEdges))
	for i := range revEdges {
		edges[i] = revEdges[len(revEdges)-1-i]
	}
	return PathResult{
		Nodes:       nodes,
		Edges:       edges,
		NodeIDs:     nodeIDs,
		TotalWeight: totalCost,
		Hops:        len(edges),
	}
}

// ============================================================================
// PageRank & Label Propagation Community Detection
// ============================================================================

// PageRankOptions configures iterative PageRank calculation.
type PageRankOptions struct {
	DampingFactor float64
	MaxIterations int
	Tolerance     float64
	EdgeTypes     []string
}

// PageRank computes vertex importance scores using the iterative power method with sink-node redistribution.
func (g *Engine) PageRank(opts PageRankOptions) map[string]float64 {
	if opts.DampingFactor <= 0 || opts.DampingFactor >= 1 {
		opts.DampingFactor = 0.85
	}
	if opts.MaxIterations <= 0 {
		opts.MaxIterations = 100
	}
	if opts.Tolerance <= 0 {
		opts.Tolerance = 1e-6
	}

	typeSet := make(map[string]struct{}, len(opts.EdgeTypes))
	for _, t := range opts.EdgeTypes {
		if clean := strings.TrimSpace(t); clean != "" {
			typeSet[clean] = struct{}{}
		}
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	nCount := len(g.nodes)
	if nCount == 0 {
		return map[string]float64{}
	}

	nodeIDs := make([]string, 0, nCount)
	for id := range g.nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Strings(nodeIDs)

	outWeightSum := make(map[string]float64, nCount)
	outTargets := make(map[string]map[string]float64, nCount)
	for _, id := range nodeIDs {
		targets := make(map[string]float64)
		for eid := range g.outEdges[id] {
			e := g.edges[eid]
			if len(typeSet) > 0 {
				if _, match := typeSet[e.Type]; !match {
					continue
				}
			}
			w := e.EffectiveWeight()
			targets[e.To] += w
			outWeightSum[id] += w
		}
		outTargets[id] = targets
	}

	initRank := 1.0 / float64(nCount)
	ranks := make(map[string]float64, nCount)
	for _, id := range nodeIDs {
		ranks[id] = initRank
	}

	baseTeleport := (1.0 - opts.DampingFactor) / float64(nCount)
	for iter := 0; iter < opts.MaxIterations; iter++ {
		next := make(map[string]float64, nCount)
		sinkMass := 0.0
		for _, id := range nodeIDs {
			if outWeightSum[id] == 0 {
				sinkMass += ranks[id]
			}
		}
		sinkShare := opts.DampingFactor * sinkMass / float64(nCount)
		for _, id := range nodeIDs {
			next[id] = baseTeleport + sinkShare
		}

		for _, u := range nodeIDs {
			totalOut := outWeightSum[u]
			if totalOut == 0 {
				continue
			}
			uRank := ranks[u]
			for v, w := range outTargets[u] {
				next[v] += opts.DampingFactor * uRank * (w / totalOut)
			}
		}

		diff := 0.0
		for _, id := range nodeIDs {
			diff += math.Abs(next[id] - ranks[id])
		}
		ranks = next
		if diff < opts.Tolerance {
			break
		}
	}
	return ranks
}

// DetectCommunities runs deterministic Label Propagation community detection and returns map[nodeID]communityID.
func (g *Engine) DetectCommunities(maxIterations int) map[string]string {
	if maxIterations <= 0 {
		maxIterations = 25
	}
	g.mu.RLock()
	defer g.mu.RUnlock()

	nodeIDs := make([]string, 0, len(g.nodes))
	labels := make(map[string]string, len(g.nodes))
	for id := range g.nodes {
		nodeIDs = append(nodeIDs, id)
		labels[id] = id
	}
	sort.Strings(nodeIDs)

	for iter := 0; iter < maxIterations; iter++ {
		changed := false
		for _, u := range nodeIDs {
			weights := make(map[string]float64)
			for eid := range g.outEdges[u] {
				e := g.edges[eid]
				weights[labels[e.To]] += e.EffectiveWeight()
			}
			for eid := range g.inEdges[u] {
				e := g.edges[eid]
				weights[labels[e.From]] += e.EffectiveWeight()
			}
			if len(weights) == 0 {
				continue
			}
			bestLbl := labels[u]
			bestScore := -1.0
			for lbl, score := range weights {
				if score > bestScore || (score == bestScore && lbl < bestLbl) {
					bestScore = score
					bestLbl = lbl
				}
			}
			if bestLbl != labels[u] {
				labels[u] = bestLbl
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return labels
}

// ============================================================================
// Cypher-Style ASCII Pattern Parser & Evaluator
// ============================================================================

// CypherNodePattern represents a parsed `(alias:Label {k: "v"})` pattern element.
type CypherNodePattern struct {
	Alias      string
	Label      string
	Properties map[string]any
}

// CypherRelPattern represents a parsed `-[alias:TYPE*min..max]->` relationship element.
type CypherRelPattern struct {
	Alias     string
	Type      string
	Direction Direction
	MinHops   int
	MaxHops   int
}

// CypherPredicate represents a parsed `WHERE` comparison predicate.
type CypherPredicate struct {
	LeftVar   string
	LeftProp  string
	Operator  string // =, !=, <>, <, <=, >, >=, CONTAINS, STARTS WITH
	RightLit  any
	RightVar  string
	RightProp string
}

// CypherQuery represents a parsed Cypher MATCH ... WHERE ... RETURN ... ORDER BY ... LIMIT query.
type CypherQuery struct {
	Nodes      []CypherNodePattern
	Rels       []CypherRelPattern
	Predicates []CypherPredicate
	Returns    []string
	OrderBy    string
	OrderDesc  bool
	Limit      int
}

// CypherResult contains the bindings and projected rows from ExecuteCypher.
type CypherResult struct {
	Rows    []map[string]any `json:"rows"`
	Columns []string         `json:"columns"`
}

// ExecuteCypher parses and evaluates a Cypher-style pattern query against the property graph.
func (g *Engine) ExecuteCypher(ctx context.Context, query string) (CypherResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	parsed, err := ParseCypher(query)
	if err != nil {
		return CypherResult{}, err
	}
	return g.EvalCypher(ctx, parsed)
}

// ParseCypher parses a Cypher-style ASCII pattern query into a CypherQuery AST.
// Example:
//
//	MATCH (a:User {role: "engineer"})-[:FOLLOWS*1..3]->(b:User) WHERE b.score >= 50 AND a.id <> b.id RETURN a.id, b.id, b.name ORDER BY b.score DESC LIMIT 5
func ParseCypher(raw string) (CypherQuery, error) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return CypherQuery{}, fmt.Errorf("%w: empty query", ErrCypherSyntax)
	}

	upper := strings.ToUpper(q)
	if !strings.HasPrefix(upper, "MATCH ") {
		return CypherQuery{}, fmt.Errorf("%w: query must start with MATCH", ErrCypherSyntax)
	}

	rest := strings.TrimSpace(q[len("MATCH "):])
	whereClause := ""
	returnClause := ""
	orderByClause := ""
	limitClause := ""

	// Split clauses in reverse order: LIMIT -> ORDER BY -> RETURN -> WHERE
	if idx := indexKeyword(rest, "LIMIT"); idx >= 0 {
		limitClause = strings.TrimSpace(rest[idx+len("LIMIT"):])
		rest = strings.TrimSpace(rest[:idx])
	}
	if idx := indexKeyword(rest, "ORDER BY"); idx >= 0 {
		orderByClause = strings.TrimSpace(rest[idx+len("ORDER BY"):])
		rest = strings.TrimSpace(rest[:idx])
	}
	if idx := indexKeyword(rest, "RETURN"); idx >= 0 {
		returnClause = strings.TrimSpace(rest[idx+len("RETURN"):])
		rest = strings.TrimSpace(rest[:idx])
	}
	if idx := indexKeyword(rest, "WHERE"); idx >= 0 {
		whereClause = strings.TrimSpace(rest[idx+len("WHERE"):])
		rest = strings.TrimSpace(rest[:idx])
	}

	matchPattern := strings.TrimSpace(rest)
	nodes, rels, err := parseMatchPatternChain(matchPattern)
	if err != nil {
		return CypherQuery{}, err
	}

	var preds []CypherPredicate
	if whereClause != "" {
		preds, err = parseWherePredicates(whereClause)
		if err != nil {
			return CypherQuery{}, err
		}
	}

	var returns []string
	if returnClause != "" {
		for _, part := range strings.Split(returnClause, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				returns = append(returns, clean)
			}
		}
	} else {
		for _, n := range nodes {
			if n.Alias != "" {
				returns = append(returns, n.Alias)
			}
		}
	}

	var orderBy string
	var orderDesc bool
	if orderByClause != "" {
		fields := strings.Fields(orderByClause)
		if len(fields) > 0 {
			orderBy = fields[0]
		}
		if len(fields) > 1 && strings.EqualFold(fields[1], "DESC") {
			orderDesc = true
		}
	}

	limit := 0
	if limitClause != "" {
		v, err := strconv.Atoi(strings.Fields(limitClause)[0])
		if err != nil || v < 0 {
			return CypherQuery{}, fmt.Errorf("%w: invalid LIMIT %q", ErrCypherSyntax, limitClause)
		}
		limit = v
	}

	return CypherQuery{
		Nodes:      nodes,
		Rels:       rels,
		Predicates: preds,
		Returns:    returns,
		OrderBy:    orderBy,
		OrderDesc:  orderDesc,
		Limit:      limit,
	}, nil
}

func indexKeyword(s, kw string) int {
	upper := strings.ToUpper(s)
	kwUpper := strings.ToUpper(kw)
	inQuotes := false
	var quoteChar byte
	for i := 0; i <= len(upper)-len(kwUpper); i++ {
		ch := upper[i]
		if ch == '"' || ch == '\'' {
			if !inQuotes {
				inQuotes = true
				quoteChar = ch
			} else if ch == quoteChar {
				inQuotes = false
			}
		}
		if inQuotes {
			continue
		}
		if upper[i:i+len(kwUpper)] == kwUpper {
			beforeOK := i == 0 || isSpaceOrParen(upper[i-1])
			afterIdx := i + len(kwUpper)
			afterOK := afterIdx == len(upper) || isSpaceOrParen(upper[afterIdx])
			if beforeOK && afterOK {
				return i
			}
		}
	}
	return -1
}

func isSpaceOrParen(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == ')' || b == '('
}

func parseMatchPatternChain(pattern string) ([]CypherNodePattern, []CypherRelPattern, error) {
	var nodes []CypherNodePattern
	var rels []CypherRelPattern

	s := strings.TrimSpace(pattern)
	for len(s) > 0 {
		if s[0] != '(' {
			return nil, nil, fmt.Errorf("%w: expected '(' in pattern %q", ErrCypherSyntax, s)
		}
		closeIdx := findMatchingCloseParen(s, '(', ')')
		if closeIdx < 0 {
			return nil, nil, fmt.Errorf("%w: unclosed '(' in %q", ErrCypherSyntax, s)
		}
		np, err := parseSingleNodePattern(s[1:closeIdx])
		if err != nil {
			return nil, nil, err
		}
		if np.Alias == "" {
			np.Alias = fmt.Sprintf("_n%d", len(nodes))
		}
		nodes = append(nodes, np)
		s = strings.TrimSpace(s[closeIdx+1:])
		if len(s) == 0 {
			break
		}

		// Parse relationship before next '('
		nextOpen := strings.IndexByte(s, '(')
		if nextOpen < 0 {
			return nil, nil, fmt.Errorf("%w: trailing relationship without target node in %q", ErrCypherSyntax, s)
		}
		relRaw := strings.TrimSpace(s[:nextOpen])
		rp, err := parseSingleRelPattern(relRaw)
		if err != nil {
			return nil, nil, err
		}
		rels = append(rels, rp)
		s = strings.TrimSpace(s[nextOpen:])
	}

	if len(nodes) == 0 {
		return nil, nil, fmt.Errorf("%w: empty MATCH node pattern", ErrCypherSyntax)
	}
	return nodes, rels, nil
}

func findMatchingCloseParen(s string, openCh, closeCh byte) int {
	depth := 0
	inQuote := false
	var qCh byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\'' {
			if !inQuote {
				inQuote = true
				qCh = c
			} else if c == qCh {
				inQuote = false
			}
			continue
		}
		if inQuote {
			continue
		}
		if c == openCh {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func parseSingleNodePattern(inner string) (CypherNodePattern, error) {
	inner = strings.TrimSpace(inner)
	np := CypherNodePattern{Properties: make(map[string]any)}
	if inner == "" {
		return np, nil
	}

	if braceIdx := strings.IndexByte(inner, '{'); braceIdx >= 0 {
		closeBrace := findMatchingCloseParen(inner[braceIdx:], '{', '}')
		if closeBrace < 0 {
			return np, fmt.Errorf("%w: unclosed '{' in node pattern %q", ErrCypherSyntax, inner)
		}
		propStr := strings.TrimSpace(inner[braceIdx+1 : braceIdx+closeBrace])
		inner = strings.TrimSpace(inner[:braceIdx])
		props, err := parseInlineProps(propStr)
		if err != nil {
			return np, err
		}
		np.Properties = props
	}

	if colonIdx := strings.IndexByte(inner, ':'); colonIdx >= 0 {
		np.Alias = strings.TrimSpace(inner[:colonIdx])
		np.Label = strings.TrimSpace(inner[colonIdx+1:])
	} else {
		np.Alias = strings.TrimSpace(inner)
	}
	return np, nil
}

func parseInlineProps(propStr string) (map[string]any, error) {
	out := make(map[string]any)
	if propStr == "" {
		return out, nil
	}
	parts := splitOutsideQuotes(propStr, ',')
	for _, p := range parts {
		colonIdx := strings.IndexByte(p, ':')
		if colonIdx <= 0 {
			return nil, fmt.Errorf("%w: invalid inline property %q", ErrCypherSyntax, p)
		}
		key := strings.TrimSpace(p[:colonIdx])
		valRaw := strings.TrimSpace(p[colonIdx+1:])
		out[key] = parseCypherLiteral(valRaw)
	}
	return out, nil
}

func splitOutsideQuotes(s string, sep byte) []string {
	var out []string
	start := 0
	inQuote := false
	var qCh byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\'' {
			if !inQuote {
				inQuote = true
				qCh = c
			} else if c == qCh {
				inQuote = false
			}
			continue
		}
		if !inQuote && c == sep {
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func parseSingleRelPattern(raw string) (CypherRelPattern, error) {
	rp := CypherRelPattern{
		Direction: DirectionBoth,
		MinHops:   1,
		MaxHops:   1,
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "<-") && strings.HasSuffix(raw, "-") {
		rp.Direction = DirectionIn
	} else if strings.HasPrefix(raw, "-") && strings.HasSuffix(raw, "->") {
		rp.Direction = DirectionOut
	} else if strings.HasPrefix(raw, "-") && strings.HasSuffix(raw, "-") {
		rp.Direction = DirectionBoth
	} else {
		return rp, fmt.Errorf("%w: invalid relationship connector %q", ErrCypherSyntax, raw)
	}

	openBracket := strings.IndexByte(raw, '[')
	closeBracket := strings.LastIndexByte(raw, ']')
	if openBracket < 0 || closeBracket < openBracket {
		return rp, nil
	}
	inner := strings.TrimSpace(raw[openBracket+1 : closeBracket])
	if inner == "" {
		return rp, nil
	}

	if starIdx := strings.IndexByte(inner, '*'); starIdx >= 0 {
		hopSpec := strings.TrimSpace(inner[starIdx+1:])
		inner = strings.TrimSpace(inner[:starIdx])
		if hopSpec == "" {
			rp.MinHops = 1
			rp.MaxHops = 5
		} else if strings.Contains(hopSpec, "..") {
			bounds := strings.SplitN(hopSpec, "..", 2)
			if bounds[0] != "" {
				if v, err := strconv.Atoi(strings.TrimSpace(bounds[0])); err == nil && v >= 0 {
					rp.MinHops = v
				}
			}
			if bounds[1] != "" {
				if v, err := strconv.Atoi(strings.TrimSpace(bounds[1])); err == nil && v >= rp.MinHops {
					rp.MaxHops = v
				}
			} else {
				rp.MaxHops = rp.MinHops + 4
			}
		} else if v, err := strconv.Atoi(hopSpec); err == nil && v >= 1 {
			rp.MinHops = v
			rp.MaxHops = v
		}
	}

	if colonIdx := strings.IndexByte(inner, ':'); colonIdx >= 0 {
		rp.Alias = strings.TrimSpace(inner[:colonIdx])
		rp.Type = strings.TrimSpace(inner[colonIdx+1:])
	} else {
		rp.Alias = strings.TrimSpace(inner)
	}
	return rp, nil
}

func parseWherePredicates(whereClause string) ([]CypherPredicate, error) {
	// Split on AND (case-insensitive outside quotes)
	var parts []string
	rem := strings.TrimSpace(whereClause)
	for {
		idx := indexKeyword(rem, "AND")
		if idx < 0 {
			if rem != "" {
				parts = append(parts, rem)
			}
			break
		}
		parts = append(parts, strings.TrimSpace(rem[:idx]))
		rem = strings.TrimSpace(rem[idx+len("AND"):])
	}

	var preds []CypherPredicate
	for _, p := range parts {
		pred, err := parseSinglePredicate(p)
		if err != nil {
			return nil, err
		}
		preds = append(preds, pred)
	}
	return preds, nil
}

func parseSinglePredicate(expr string) (CypherPredicate, error) {
	expr = strings.TrimSpace(expr)
	for _, kwOp := range []string{"STARTS WITH", "CONTAINS"} {
		if idx := indexKeyword(expr, kwOp); idx > 0 {
			lhs := strings.TrimSpace(expr[:idx])
			rhs := strings.TrimSpace(expr[idx+len(kwOp):])
			lVar, lProp := splitVarProp(lhs)
			return CypherPredicate{
				LeftVar:  lVar,
				LeftProp: lProp,
				Operator: kwOp,
				RightLit: parseCypherLiteral(rhs),
			}, nil
		}
	}

	for _, symOp := range []string{"<>", "!=", "<=", ">=", "=", "<", ">"} {
		if idx := strings.Index(expr, symOp); idx > 0 {
			lhs := strings.TrimSpace(expr[:idx])
			rhs := strings.TrimSpace(expr[idx+len(symOp):])
			lVar, lProp := splitVarProp(lhs)
			pred := CypherPredicate{
				LeftVar:  lVar,
				LeftProp: lProp,
				Operator: symOp,
			}
			if !isQuotedString(rhs) && strings.Contains(rhs, ".") && !isNumericLiteral(rhs) {
				rVar, rProp := splitVarProp(rhs)
				pred.RightVar = rVar
				pred.RightProp = rProp
			} else {
				pred.RightLit = parseCypherLiteral(rhs)
			}
			return pred, nil
		}
	}
	return CypherPredicate{}, fmt.Errorf("%w: unsupported WHERE predicate %q", ErrCypherSyntax, expr)
}

func splitVarProp(token string) (string, string) {
	token = strings.TrimSpace(token)
	if dot := strings.IndexByte(token, '.'); dot > 0 {
		return strings.TrimSpace(token[:dot]), strings.TrimSpace(token[dot+1:])
	}
	return token, "id"
}

func isQuotedString(s string) bool {
	if len(s) < 2 {
		return false
	}
	return (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')
}

func isNumericLiteral(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

func parseCypherLiteral(s string) any {
	s = strings.TrimSpace(s)
	if isQuotedString(s) {
		return s[1 : len(s)-1]
	}
	if strings.EqualFold(s, "true") {
		return true
	}
	if strings.EqualFold(s, "false") {
		return false
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return s
}

// EvalCypher executes a parsed CypherQuery against the graph engine.
func (g *Engine) EvalCypher(ctx context.Context, q CypherQuery) (CypherResult, error) {
	allNodes := g.AllNodes()

	type bindingState struct {
		nodes map[string]Node
		path  []string
	}

	firstPat := q.Nodes[0]
	var states []bindingState
	for _, n := range allNodes {
		if matchesNodePattern(n, firstPat) {
			states = append(states, bindingState{
				nodes: map[string]Node{firstPat.Alias: n},
				path:  []string{n.ID},
			})
		}
	}

	for stepIdx, relPat := range q.Rels {
		select {
		case <-ctx.Done():
			return CypherResult{}, ctx.Err()
		default:
		}
		prevAlias := q.Nodes[stepIdx].Alias
		targetPat := q.Nodes[stepIdx+1]
		var nextStates []bindingState

		for _, st := range states {
			startNode := st.nodes[prevAlias]
			reached := g.expandMultiHop(startNode.ID, relPat)
			for _, candidate := range reached {
				if !matchesNodePattern(candidate.node, targetPat) {
					continue
				}
				if existing, bound := st.nodes[targetPat.Alias]; bound && existing.ID != candidate.node.ID {
					continue
				}
				newNodes := make(map[string]Node, len(st.nodes)+1)
				for k, v := range st.nodes {
					newNodes[k] = v
				}
				newNodes[targetPat.Alias] = candidate.node
				newPath := append([]string(nil), st.path...)
				newPath = append(newPath, candidate.hopNodeIDs...)
				nextStates = append(nextStates, bindingState{
					nodes: newNodes,
					path:  newPath,
				})
			}
		}
		states = nextStates
	}

	// Filter by WHERE predicates
	var matched []bindingState
	for _, st := range states {
		if matchesAllPredicates(st.nodes, q.Predicates) {
			matched = append(matched, st)
		}
	}

	// Sort if ORDER BY is present
	if q.OrderBy != "" {
		oVar, oProp := splitVarProp(q.OrderBy)
		sort.SliceStable(matched, func(i, j int) bool {
			vi := extractNodeField(matched[i].nodes[oVar], oProp)
			vj := extractNodeField(matched[j].nodes[oVar], oProp)
			cmp := compareCypherValues(vi, vj)
			if q.OrderDesc {
				return cmp > 0
			}
			return cmp < 0
		})
	}

	if q.Limit > 0 && len(matched) > q.Limit {
		matched = matched[:q.Limit]
	}

	rows := make([]map[string]any, 0, len(matched))
	for _, st := range matched {
		row := make(map[string]any, len(q.Returns))
		for _, ret := range q.Returns {
			if strings.EqualFold(ret, "path") {
				row["path"] = append([]string(nil), st.path...)
				continue
			}
			if strings.Contains(ret, ".") {
				vName, pName := splitVarProp(ret)
				row[ret] = extractNodeField(st.nodes[vName], pName)
			} else if n, ok := st.nodes[ret]; ok {
				row[ret] = n.Clone()
			}
		}
		rows = append(rows, row)
	}

	return CypherResult{
		Rows:    rows,
		Columns: append([]string(nil), q.Returns...),
	}, nil
}

type hopCandidate struct {
	node       Node
	hopNodeIDs []string
}

func (g *Engine) expandMultiHop(startID string, rel CypherRelPattern) []hopCandidate {
	minHops := rel.MinHops
	maxHops := rel.MaxHops
	if minHops < 0 {
		minHops = 0
	}
	if maxHops < minHops {
		maxHops = minHops
	}

	type bfsItem struct {
		nodeID string
		depth  int
		trail  []string
	}

	queue := []bfsItem{{nodeID: startID, depth: 0}}
	visitedDepth := map[string]int{startID: 0}
	var results []hopCandidate
	seenTarget := make(map[string]bool)

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]

		if curr.depth >= minHops && curr.depth <= maxHops {
			if n, ok := g.GetNode(curr.nodeID); ok && !seenTarget[curr.nodeID] {
				seenTarget[curr.nodeID] = true
				results = append(results, hopCandidate{
					node:       n,
					hopNodeIDs: append([]string(nil), curr.trail...),
				})
			}
		}
		if curr.depth >= maxHops {
			continue
		}

		var edgeTypes []string
		if rel.Type != "" {
			edgeTypes = []string{rel.Type}
		}
		neighbors, _ := g.Neighbors(curr.nodeID, rel.Direction, edgeTypes...)
		for _, nb := range neighbors {
			nextDepth := curr.depth + 1
			if prevD, seen := visitedDepth[nb.ID]; seen && prevD <= nextDepth {
				continue
			}
			visitedDepth[nb.ID] = nextDepth
			nextTrail := append([]string(nil), curr.trail...)
			nextTrail = append(nextTrail, nb.ID)
			queue = append(queue, bfsItem{
				nodeID: nb.ID,
				depth:  nextDepth,
				trail:  nextTrail,
			})
		}
	}
	return results
}

func matchesNodePattern(n Node, pat CypherNodePattern) bool {
	if pat.Label != "" && !n.HasLabel(pat.Label) {
		return false
	}
	for k, expected := range pat.Properties {
		actual := extractNodeField(n, k)
		if compareCypherValues(actual, expected) != 0 {
			return false
		}
	}
	return true
}

func matchesAllPredicates(bindings map[string]Node, preds []CypherPredicate) bool {
	for _, p := range preds {
		ln, ok := bindings[p.LeftVar]
		if !ok {
			return false
		}
		lVal := extractNodeField(ln, p.LeftProp)
		var rVal any
		if p.RightVar != "" {
			rn, ok := bindings[p.RightVar]
			if !ok {
				return false
			}
			rVal = extractNodeField(rn, p.RightProp)
		} else {
			rVal = p.RightLit
		}
		if !evalSinglePredicate(lVal, p.Operator, rVal) {
			return false
		}
	}
	return true
}

func extractNodeField(n Node, prop string) any {
	switch prop {
	case "id":
		return n.ID
	case "version":
		return n.Version
	default:
		if n.Properties != nil {
			if v, ok := n.Properties[prop]; ok {
				return v
			}
		}
		return nil
	}
}

func evalSinglePredicate(lhs any, op string, rhs any) bool {
	switch strings.ToUpper(op) {
	case "=":
		return compareCypherValues(lhs, rhs) == 0
	case "!=", "<>":
		return compareCypherValues(lhs, rhs) != 0
	case "<":
		return compareCypherValues(lhs, rhs) < 0
	case "<=":
		return compareCypherValues(lhs, rhs) <= 0
	case ">":
		return compareCypherValues(lhs, rhs) > 0
	case ">=":
		return compareCypherValues(lhs, rhs) >= 0
	case "CONTAINS":
		return strings.Contains(fmt.Sprint(lhs), fmt.Sprint(rhs))
	case "STARTS WITH":
		return strings.HasPrefix(fmt.Sprint(lhs), fmt.Sprint(rhs))
	default:
		return false
	}
}

func compareCypherValues(a, b any) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	fa, aNum := toFloat64(a)
	fb, bNum := toFloat64(b)
	if aNum && bNum {
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		default:
			return 0
		}
	}
	sa := fmt.Sprint(a)
	sb := fmt.Sprint(b)
	return strings.Compare(sa, sb)
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// ============================================================================
// Gremlin-Style Fluent Traversal DSL
// ============================================================================

// Traversal represents a Gremlin-style vertex traversal pipeline.
type Traversal struct {
	engine *Engine
	nodes  []Node
	paths  [][]string
}

// V starts a Gremlin-style traversal over the given vertex IDs (or all vertices if empty).
func (g *Engine) V(ids ...string) *Traversal {
	var nodes []Node
	if len(ids) == 0 {
		nodes = g.AllNodes()
	} else {
		for _, id := range ids {
			if n, ok := g.GetNode(id); ok {
				nodes = append(nodes, n)
			}
		}
	}
	paths := make([][]string, len(nodes))
	for i, n := range nodes {
		paths[i] = []string{n.ID}
	}
	return &Traversal{engine: g, nodes: nodes, paths: paths}
}

// HasLabel filters vertices in the traversal to those bearing label.
func (t *Traversal) HasLabel(label string) *Traversal {
	var nextNodes []Node
	var nextPaths [][]string
	for i, n := range t.nodes {
		if n.HasLabel(label) {
			nextNodes = append(nextNodes, n)
			nextPaths = append(nextPaths, t.paths[i])
		}
	}
	t.nodes = nextNodes
	t.paths = nextPaths
	return t
}

// Has filters vertices in the traversal to those where Properties[key] == val.
func (t *Traversal) Has(key string, val any) *Traversal {
	var nextNodes []Node
	var nextPaths [][]string
	for i, n := range t.nodes {
		if compareCypherValues(extractNodeField(n, key), val) == 0 {
			nextNodes = append(nextNodes, n)
			nextPaths = append(nextPaths, t.paths[i])
		}
	}
	t.nodes = nextNodes
	t.paths = nextPaths
	return t
}

// Out traverses outgoing edges matching edgeTypes.
func (t *Traversal) Out(edgeTypes ...string) *Traversal {
	return t.stepDir(DirectionOut, edgeTypes...)
}

// In traverses incoming edges matching edgeTypes.
func (t *Traversal) In(edgeTypes ...string) *Traversal {
	return t.stepDir(DirectionIn, edgeTypes...)
}

// Both traverses incident edges in either direction matching edgeTypes.
func (t *Traversal) Both(edgeTypes ...string) *Traversal {
	return t.stepDir(DirectionBoth, edgeTypes...)
}

func (t *Traversal) stepDir(dir Direction, edgeTypes ...string) *Traversal {
	var nextNodes []Node
	var nextPaths [][]string
	for i, n := range t.nodes {
		nbs, _ := t.engine.Neighbors(n.ID, dir, edgeTypes...)
		for _, nb := range nbs {
			nextNodes = append(nextNodes, nb)
			p := append([]string(nil), t.paths[i]...)
			p = append(p, nb.ID)
			nextPaths = append(nextPaths, p)
		}
	}
	t.nodes = nextNodes
	t.paths = nextPaths
	return t
}

// Dedup removes duplicate vertices while preserving traversal order.
func (t *Traversal) Dedup() *Traversal {
	seen := make(map[string]struct{}, len(t.nodes))
	var nextNodes []Node
	var nextPaths [][]string
	for i, n := range t.nodes {
		if _, ok := seen[n.ID]; ok {
			continue
		}
		seen[n.ID] = struct{}{}
		nextNodes = append(nextNodes, n)
		nextPaths = append(nextPaths, t.paths[i])
	}
	t.nodes = nextNodes
	t.paths = nextPaths
	return t
}

// Nodes returns the current vertices in the traversal pipeline.
func (t *Traversal) Nodes() []Node {
	out := make([]Node, len(t.nodes))
	for i, n := range t.nodes {
		out[i] = n.Clone()
	}
	return out
}

// Values extracts the given property from each current vertex in the traversal.
func (t *Traversal) Values(prop string) []any {
	out := make([]any, 0, len(t.nodes))
	for _, n := range t.nodes {
		if v := extractNodeField(n, prop); v != nil {
			out = append(out, v)
		}
	}
	return out
}

// Paths returns the vertex ID trails accumulated by the traversal.
func (t *Traversal) Paths() [][]string {
	out := make([][]string, len(t.paths))
	for i, p := range t.paths {
		out[i] = append([]string(nil), p...)
	}
	return out
}
