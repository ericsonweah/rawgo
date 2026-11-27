package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/graph"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// GraphManager integrates primitives/graph (adjacency-list property graph storage,
// Cypher-style ASCII pattern matching, Gremlin traversal DSL, weighted Dijkstra & A*,
// iterative PageRank, and label-propagation community detection) with store.DB and Eloquent scopes.
type GraphManager struct {
	mu     sync.RWMutex
	app    *App
	Engine *graph.Engine
}

func (app *App) configureGraphIntegration() error {
	ctx := context.Background()
	if app.DB != nil {
		_ = app.DB.EnsureGraphTables(ctx)
	}
	gm := &GraphManager{
		app:    app,
		Engine: graph.NewEngine(),
	}
	app.Graph = gm
	app.registerGraphRoutes()
	return nil
}

// UpsertNode inserts or updates a labeled property-graph vertex in memory and persists it to store.DB (_rawgo_graph_nodes).
func (gm *GraphManager) UpsertNode(ctx context.Context, n graph.Node) (graph.Node, error) {
	stored, err := gm.Engine.UpsertNode(n)
	if err != nil {
		return graph.Node{}, err
	}
	if gm.app != nil && gm.app.DB != nil {
		_ = gm.app.DB.SaveGraphNode(ctx, store.GraphNodeRecord{
			NodeID:     stored.ID,
			Labels:     stored.Labels,
			Properties: stored.Properties,
			Version:    stored.Version,
			UpdatedAt:  stored.UpdatedAt,
		})
	}
	return stored, nil
}

// UpsertEdge inserts or updates a directed property-graph edge in memory and persists it to store.DB (_rawgo_graph_edges).
func (gm *GraphManager) UpsertEdge(ctx context.Context, e graph.Edge) (graph.Edge, error) {
	stored, err := gm.Engine.UpsertEdge(e)
	if err != nil {
		return graph.Edge{}, err
	}
	if gm.app != nil && gm.app.DB != nil {
		_ = gm.app.DB.SaveGraphEdge(ctx, store.GraphEdgeRecord{
			EdgeID:     stored.ID,
			FromNodeID: stored.From,
			ToNodeID:   stored.To,
			EdgeType:   stored.Type,
			Weight:     stored.Weight,
			Properties: stored.Properties,
			CreatedAt:  stored.CreatedAt,
		})
	}
	return stored, nil
}

// ExecuteCypher parses and executes a Cypher-style pattern query (`MATCH (a:User)-[:FOLLOWS*1..3]->(b:User) WHERE ...`).
func (gm *GraphManager) ExecuteCypher(ctx context.Context, query string) (graph.CypherResult, error) {
	res, err := gm.Engine.ExecuteCypher(ctx, query)
	if err != nil {
		return graph.CypherResult{}, err
	}
	if gm.app != nil && gm.app.Events != nil {
		_ = gm.app.Events.Publish(ctx, event.Event{
			Name: "graph.cypher_executed",
			Payload: map[string]any{
				"query":     query,
				"row_count": len(res.Rows),
			},
		})
	}
	return res, nil
}

// ShortestPathDijkstra computes the minimum-weight path between two vertices.
func (gm *GraphManager) ShortestPathDijkstra(fromID, toID string, edgeTypes ...string) (graph.PathResult, error) {
	return gm.Engine.ShortestPathDijkstra(fromID, toID, edgeTypes...)
}

// ShortestPathAStar computes the heuristic A* minimum-weight path between two vertices.
func (gm *GraphManager) ShortestPathAStar(fromID, toID string, heuristic func(current, goal graph.Node) float64, edgeTypes ...string) (graph.PathResult, error) {
	return gm.Engine.ShortestPathAStar(fromID, toID, heuristic, edgeTypes...)
}

// PageRank computes vertex importance rankings using the iterative power method.
func (gm *GraphManager) PageRank(opts graph.PageRankOptions) map[string]float64 {
	return gm.Engine.PageRank(opts)
}

// DetectCommunities runs deterministic Label Propagation community detection.
func (gm *GraphManager) DetectCommunities(maxIterations int) map[string]string {
	return gm.Engine.DetectCommunities(maxIterations)
}

func (app *App) registerGraphRoutes() {
	if app == nil || app.Router == nil || app.Graph == nil {
		return
	}
	cypherHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		res, err := app.Graph.ExecuteCypher(r.Context(), req.Query)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"columns": res.Columns,
			"rows":    res.Rows,
		})
	}
	analyticsHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"node_count":  len(app.Graph.Engine.AllNodes()),
			"edge_count":  len(app.Graph.Engine.AllEdges()),
			"pagerank":    app.Graph.PageRank(graph.PageRankOptions{DampingFactor: 0.85}),
			"communities": app.Graph.DetectCommunities(20),
		})
	}

	for _, prefix := range []string{"/_rawgo/graph", "/api/graph"} {
		app.Router.Post(prefix+"/cypher", cypherHandler)
		app.Router.Get(prefix+"/analytics", analyticsHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("graph.cypher", func(c *rawunified.WSContext) error {
			var req struct {
				Query string `json:"query"`
			}
			_ = c.Bind(&req)
			res, err := app.Graph.ExecuteCypher(c.Context(), req.Query)
			if err != nil {
				return c.Reply(400, map[string]any{"ok": false, "error": err.Error()})
			}
			return c.Reply(200, map[string]any{"ok": true, "rows": res.Rows})
		})
		app.UnifiedServer.TCP().Route("GRAPH.ANALYTICS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, map[string]any{
				"ok":         true,
				"node_count": len(app.Graph.Engine.AllNodes()),
				"edge_count": len(app.Graph.Engine.AllEdges()),
			})
		})
	}
}
