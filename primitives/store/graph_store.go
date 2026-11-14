package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	graphNodesTableName = "_rawgo_graph_nodes"
	graphEdgesTableName = "_rawgo_graph_edges"
)

// GraphNodeRecord persists a property-graph vertex in store.DB with Multi-Tenant RLS.
type GraphNodeRecord struct {
	NodeID     string         `json:"node_id"`
	TenantID   string         `json:"tenant_id,omitempty"`
	Labels     []string       `json:"labels,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
	Version    uint64         `json:"version"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

// GraphEdgeRecord persists a directed, weighted property-graph relationship in store.DB with Multi-Tenant RLS.
type GraphEdgeRecord struct {
	EdgeID     string         `json:"edge_id"`
	TenantID   string         `json:"tenant_id,omitempty"`
	FromNodeID string         `json:"from_node_id"`
	ToNodeID   string         `json:"to_node_id"`
	EdgeType   string         `json:"edge_type"`
	Weight     float64        `json:"weight"`
	Properties map[string]any `json:"properties,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// EnsureGraphTables creates the internal _rawgo_graph_nodes and _rawgo_graph_edges tables if they do not exist.
func (db *DB) EnsureGraphTables(ctx context.Context) error {
	if db == nil {
		return ErrClosed
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		for _, spec := range []TableSchema{
			{
				Name: graphNodesTableName,
				Columns: []ColumnDef{
					{Name: "node_id", Index: true},
					{Name: "tenant_id", Index: true},
				},
			},
			{
				Name: graphEdgesTableName,
				Columns: []ColumnDef{
					{Name: "edge_id", Index: true},
					{Name: "tenant_id", Index: true},
					{Name: "from_node_id", Index: true},
					{Name: "to_node_id", Index: true},
					{Name: "edge_type", Index: true},
				},
			},
		} {
			if err := tx.CreateTable(spec); err != nil && !errors.Is(err, ErrTableExists) {
				return err
			}
		}
		return nil
	})
}

func resolveGraphTenant(ctx context.Context, explicit string) (string, error) {
	activeTenant := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	tenantID := strings.TrimSpace(explicit)
	if activeTenant != "" && !bypassed {
		if tenantID == "" {
			tenantID = activeTenant
		} else if tenantID != activeTenant {
			return "", fmt.Errorf("%w: active tenant %q cannot access graph state for tenant %q", ErrCrossTenantAccess, activeTenant, tenantID)
		}
	}
	return tenantID, nil
}

// SaveGraphNode upserts a property-graph vertex in store.DB with Multi-Tenant RLS.
func (db *DB) SaveGraphNode(ctx context.Context, rec GraphNodeRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveGraphTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureGraphTables(ctx); err != nil {
		return err
	}
	rec.NodeID = strings.TrimSpace(rec.NodeID)
	rec.TenantID = tenantID
	if rec.Version == 0 {
		rec.Version = 1
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}
	labelsJSON, _ := json.Marshal(rec.Labels)
	propsJSON, _ := json.Marshal(rec.Properties)
	docID := rec.NodeID
	if tenantID != "" {
		docID = tenantID + "|" + rec.NodeID
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(graphNodesTableName, Record{
			"id":          docID,
			"node_id":     rec.NodeID,
			"tenant_id":   rec.TenantID,
			"labels_json": string(labelsJSON),
			"props_json":  string(propsJSON),
			"version":     strconv.FormatUint(rec.Version, 10),
			"updated_at":  rec.UpdatedAt.Format(time.RFC3339Nano),
		})
		return err
	})
}

// SaveGraphEdge upserts a directed property-graph relationship in store.DB with Multi-Tenant RLS.
func (db *DB) SaveGraphEdge(ctx context.Context, rec GraphEdgeRecord) error {
	if db == nil {
		return ErrClosed
	}
	tenantID, err := resolveGraphTenant(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	if err := db.EnsureGraphTables(ctx); err != nil {
		return err
	}
	rec.FromNodeID = strings.TrimSpace(rec.FromNodeID)
	rec.ToNodeID = strings.TrimSpace(rec.ToNodeID)
	rec.EdgeType = strings.TrimSpace(rec.EdgeType)
	if strings.TrimSpace(rec.EdgeID) == "" {
		rec.EdgeID = fmt.Sprintf("%s-[%s]->%s", rec.FromNodeID, rec.EdgeType, rec.ToNodeID)
	}
	rec.TenantID = tenantID
	if rec.Weight <= 0 {
		rec.Weight = 1.0
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	propsJSON, _ := json.Marshal(rec.Properties)
	docID := rec.EdgeID
	if tenantID != "" {
		docID = tenantID + "|" + rec.EdgeID
	}
	return db.WithTx(ctx, func(tx *Tx) error {
		_, err := tx.Upsert(graphEdgesTableName, Record{
			"id":           docID,
			"edge_id":      rec.EdgeID,
			"tenant_id":    rec.TenantID,
			"from_node_id": rec.FromNodeID,
			"to_node_id":   rec.ToNodeID,
			"edge_type":    rec.EdgeType,
			"weight":       strconv.FormatFloat(rec.Weight, 'f', -1, 64),
			"props_json":   string(propsJSON),
			"created_at":   rec.CreatedAt.Format(time.RFC3339Nano),
		})
		return err
	})
}

// ListGraphNodes lists durable property-graph vertices visible to the current tenant context.
func (db *DB) ListGraphNodes(ctx context.Context, labelFilter string) ([]GraphNodeRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	tenantID := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	labelFilter = strings.TrimSpace(labelFilter)

	var out []GraphNodeRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(graphNodesTableName, func(r Record) bool {
			if tenantID != "" && !bypassed && r.String("tenant_id") != tenantID {
				return false
			}
			return true
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range rows {
			var labels []string
			_ = json.Unmarshal([]byte(r.String("labels_json")), &labels)
			if labelFilter != "" {
				matched := false
				for _, l := range labels {
					if l == labelFilter {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			var props map[string]any
			_ = json.Unmarshal([]byte(r.String("props_json")), &props)
			ver, _ := strconv.ParseUint(r.String("version"), 10, 64)
			ts, _ := time.Parse(time.RFC3339Nano, r.String("updated_at"))
			out = append(out, GraphNodeRecord{
				NodeID:     r.String("node_id"),
				TenantID:   r.String("tenant_id"),
				Labels:     labels,
				Properties: props,
				Version:    ver,
				UpdatedAt:  ts,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out, nil
}

// ListGraphEdges lists durable property-graph edges visible to the current tenant context.
func (db *DB) ListGraphEdges(ctx context.Context, edgeTypeFilter string) ([]GraphEdgeRecord, error) {
	if db == nil {
		return nil, ErrClosed
	}
	tenantID := CurrentTenantID(ctx)
	bypassed := IsRLSBypassed(ctx)
	edgeTypeFilter = strings.TrimSpace(edgeTypeFilter)

	var out []GraphEdgeRecord
	err := db.WithReadTx(ctx, func(tx *Tx) error {
		rows, err := tx.Find(graphEdgesTableName, func(r Record) bool {
			if tenantID != "" && !bypassed && r.String("tenant_id") != tenantID {
				return false
			}
			if edgeTypeFilter != "" && r.String("edge_type") != edgeTypeFilter {
				return false
			}
			return true
		}, nil, 0)
		if err != nil {
			if errors.Is(err, ErrTableNotFound) {
				return nil
			}
			return err
		}
		for _, r := range rows {
			var props map[string]any
			_ = json.Unmarshal([]byte(r.String("props_json")), &props)
			w, _ := strconv.ParseFloat(r.String("weight"), 64)
			ts, _ := time.Parse(time.RFC3339Nano, r.String("created_at"))
			out = append(out, GraphEdgeRecord{
				EdgeID:     r.String("edge_id"),
				TenantID:   r.String("tenant_id"),
				FromNodeID: r.String("from_node_id"),
				ToNodeID:   r.String("to_node_id"),
				EdgeType:   r.String("edge_type"),
				Weight:     w,
				Properties: props,
				CreatedAt:  ts,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EdgeID < out[j].EdgeID })
	return out, nil
}

// TraverseGraphReachableIDs performs a bounded BFS traversal in tx from startNodeID across minHops..maxHops
// over edges matching edgeType (or any edge type if empty) within tenantID.
func TraverseGraphReachableIDs(tx *Tx, tenantID string, bypassed bool, startNodeID, edgeType string, minHops, maxHops int) map[string]int {
	reachable := make(map[string]int)
	if tx == nil || !tx.HasTable(graphEdgesTableName) {
		return reachable
	}
	startNodeID = strings.TrimSpace(startNodeID)
	edgeType = strings.TrimSpace(edgeType)
	if startNodeID == "" {
		return reachable
	}
	if minHops < 0 {
		minHops = 0
	}
	if maxHops < minHops {
		maxHops = minHops
	}

	rows, err := tx.Find(graphEdgesTableName, func(r Record) bool {
		if tenantID != "" && !bypassed && r.String("tenant_id") != tenantID {
			return false
		}
		if edgeType != "" && r.String("edge_type") != edgeType {
			return false
		}
		return true
	}, nil, 0)
	if err != nil {
		return reachable
	}

	adj := make(map[string][]string)
	for _, r := range rows {
		from := strings.TrimSpace(r.String("from_node_id"))
		to := strings.TrimSpace(r.String("to_node_id"))
		if from != "" && to != "" {
			adj[from] = append(adj[from], to)
		}
	}

	type queueItem struct {
		id    string
		depth int
	}
	queue := []queueItem{{id: startNodeID, depth: 0}}
	visited := map[string]int{startNodeID: 0}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if curr.depth >= minHops && curr.depth <= maxHops {
			reachable[curr.id] = curr.depth
		}
		if curr.depth >= maxHops {
			continue
		}
		for _, nxt := range adj[curr.id] {
			nextDepth := curr.depth + 1
			if prevD, seen := visited[nxt]; seen && prevD <= nextDepth {
				continue
			}
			visited[nxt] = nextDepth
			queue = append(queue, queueItem{id: nxt, depth: nextDepth})
		}
	}
	return reachable
}

// GraphTraversalScope returns a reusable Eloquent ModelScope[T] that filters models whose primary key
// (or normalized vertex ID) is reachable from startNodeID within minHops..maxHops over edgeType.
func GraphTraversalScope[T any](ctx context.Context, startNodeID, edgeType string, minHops, maxHops int) ModelScope[T] {
	return func(q *ModelQuery[T]) *ModelQuery[T] {
		return q.WhereGraphConnected(ctx, startNodeID, edgeType, minHops, maxHops)
	}
}

// WhereGraphConnected filters Eloquent models to those reachable from startNodeID across minHops..maxHops
// along edgeType in _rawgo_graph_edges while enforcing Multi-Tenant RLS.
func (mq *ModelQuery[T]) WhereGraphConnected(boundCtx context.Context, startNodeID, edgeType string, minHops, maxHops int) *ModelQuery[T] {
	mq = mq.cow()
	if boundCtx != nil {
		if activeTenant := CurrentTenantID(boundCtx); activeTenant != "" && mq.tenantID == "" && !IsRLSBypassed(boundCtx) {
			mq.tenantID = activeTenant
		}
	}

	var cachedTx *Tx
	var cachedReachable map[string]int

	mq.txPredicates = append(mq.txPredicates, func(tx *Tx, r Record) bool {
		if r == nil || tx == nil {
			return false
		}
		recID := strings.TrimSpace(r.String("id"))
		if recID == "" && mq.meta != nil && mq.meta.PrimaryField != nil {
			recID = strings.TrimSpace(r.String(mq.meta.PrimaryField.Column))
		}
		if recID == "" {
			return false
		}

		evalCtx := boundCtx
		if evalCtx == nil {
			evalCtx = context.Background()
		}
		tenantID := strings.TrimSpace(mq.tenantID)
		if tenantID == "" {
			tenantID = CurrentTenantID(evalCtx)
		}
		if tenantID == "" && tx.ctx != nil {
			tenantID = CurrentTenantID(tx.ctx)
		}
		bypassed := IsRLSBypassed(evalCtx) || (tx.ctx != nil && IsRLSBypassed(tx.ctx))

		if cachedTx != tx || cachedReachable == nil {
			cachedTx = tx
			cachedReachable = TraverseGraphReachableIDs(tx, tenantID, bypassed, startNodeID, edgeType, minHops, maxHops)
		}
		if _, ok := cachedReachable[recID]; ok {
			return true
		}
		// Also check prefixed form "<table_or_type>:<id>"
		for k := range cachedReachable {
			if idx := strings.LastIndexByte(k, ':'); idx >= 0 && k[idx+1:] == recID {
				return true
			}
		}
		return false
	})
	return mq
}
