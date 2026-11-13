package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// AnalyticsObserveOptions configures real-time CDC materialization from an Eloquent model T into app.Analytics.
type AnalyticsObserveOptions struct {
	Table          string
	Rollups        []analytics.RollupDefinition
	Backfill       bool
	SkipReplicated bool
}

func (app *App) configureAnalyticsIntegration(enablePersistent bool) error {
	var eng *analytics.Engine
	var err error
	cfgPersist, _ := app.Config.Bool("ANALYTICS_PERSISTENT", false)
	if enablePersistent || cfgPersist {
		eng, err = analytics.Open(filepath.Join(app.DataDir, "analytics"))
		if err != nil {
			return err
		}
	} else {
		eng = analytics.NewEngine()
	}
	app.Analytics = eng

	// Register HTTP endpoints under both /_rawgo/analytics/* and /api/analytics/*
	registerRoutes := func(prefix string) {
		app.Router.Get(prefix+"/stats", app.handleAnalyticsStatsHTTP).Name(prefix + ".stats")
		app.Router.Post(prefix+"/ingest", app.handleAnalyticsIngestHTTP).Name(prefix + ".ingest")
		app.Router.Post(prefix+"/query", app.handleAnalyticsQueryHTTP).Name(prefix + ".query")
		app.Router.Post(prefix+"/rollup/define", app.handleAnalyticsRollupDefineHTTP).Name(prefix + ".rollup.define")
		app.Router.Post(prefix+"/rollup/query", app.handleAnalyticsRollupQueryHTTP).Name(prefix + ".rollup.query")
		app.Router.Post(prefix+"/cluster/query", app.handleAnalyticsClusterQueryHTTP).Name(prefix + ".cluster.query")
		app.Router.Post(prefix+"/compact", app.handleAnalyticsCompactHTTP).Name(prefix + ".compact")
	}
	registerRoutes("/_rawgo/analytics")
	registerRoutes("/api/analytics")
	return nil
}

// ObserveAnalytics subscribes to committed Eloquent ModelEventHub mutations (`created`, `updated`, `deleted`,
// `restored`, `force_deleted`) for model T and materializes them in real time into `app.Analytics`
// (including incremental retraction and accumulation across all registered `MaterializedRollup` cubes).
func ObserveAnalytics[T any](app *App, opts ...AnalyticsObserveOptions) (func(), error) {
	if app == nil || app.DB == nil || app.Analytics == nil {
		return func() {}, errors.New("mvc: App, DB, and Analytics must be initialized")
	}
	var cfg AnalyticsObserveOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	tableName := strings.TrimSpace(cfg.Table)
	if tableName == "" {
		tableName = store.TableNameOf[T]()
	}
	if tableName == "" {
		return func() {}, errors.New("mvc: unable to resolve table name for ObserveAnalytics")
	}

	if cfg.Backfill {
		if _, err := SyncAnalyticsTable[T](context.Background(), app, tableName); err != nil {
			return func() {}, err
		}
	}

	for _, ruDef := range cfg.Rollups {
		if strings.TrimSpace(ruDef.Table) == "" {
			ruDef.Table = tableName
		}
		if _, err := app.Analytics.DefineRollup(ruDef); err != nil {
			return func() {}, err
		}
	}

	pattern := "eloquent." + tableName + ".*"
	unsub := app.DB.ModelEvents().Subscribe(pattern, func(ctx context.Context, ev store.ModelEvent) {
		if cfg.SkipReplicated && ev.Replicated {
			return
		}
		op := strings.ToLower(strings.TrimSpace(ev.Stage))
		switch op {
		case "created", "restored":
			op = "insert"
		case "updated":
			op = "update"
		case "deleted", "force_deleted":
			op = "delete"
		default:
			return
		}
		row := make(map[string]any, len(ev.Model)+1)
		for k, v := range ev.Model {
			row[k] = v
		}
		if ev.TenantID != "" && row["tenant_id"] == nil {
			row["tenant_id"] = ev.TenantID
		}
		var before map[string]any
		if len(ev.Diff) > 0 {
			before = make(map[string]any, len(row))
			for k, v := range row {
				before[k] = v
			}
			for col, df := range ev.Diff {
				before[col] = df.Old
			}
		}

		cdcEv := analytics.CDCEvent{
			Table:      tableName,
			Operation:  op,
			PrimaryKey: ev.ModelID,
			TenantID:   ev.TenantID,
			Row:        row,
			Before:     before,
			TxID:       ev.TxID,
			OccurredAt: ev.Timestamp,
		}
		if err := app.Analytics.ApplyCDC(cdcEv); err == nil {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_analytics_cdc_events_total").Inc()
			}
			if app.Events != nil {
				_ = app.Events.Publish(ctx, event.Event{
					Name:   "analytics.cdc.applied",
					Source: "analytics",
					Payload: map[string]any{
						"table":       tableName,
						"operation":   op,
						"primary_key": ev.ModelID,
						"tenant_id":   ev.TenantID,
						"tx_id":       ev.TxID,
					},
				})
			}
		}
	})
	return unsub, nil
}

// SyncAnalyticsTable projects all existing Eloquent records of model T from `app.DB` into `app.Analytics`,
// preserving per-row `tenant_id` attributes and decrypting any encrypted fields.
func SyncAnalyticsTable[T any](ctx context.Context, app *App, tableOverride ...string) (int, error) {
	if app == nil || app.DB == nil || app.Analytics == nil {
		return 0, errors.New("mvc: App, DB, and Analytics must be initialized")
	}
	tableName := store.TableNameOf[T]()
	if len(tableOverride) > 0 && strings.TrimSpace(tableOverride[0]) != "" {
		tableName = strings.TrimSpace(tableOverride[0])
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Bypass RLS during system-level table projection so all tenants' rows are projected with their tenant_id intact.
	proj, err := store.Model[T](app.DB).Table(tableName).WithoutRLS().WithoutEvents().ProjectColumnar(store.WithRLSBypass(ctx))
	if err != nil {
		return 0, err
	}
	items, err := store.Model[T](app.DB).Table(tableName).WithoutRLS().WithoutEvents().Get(store.WithRLSBypass(ctx))
	if err != nil {
		return 0, err
	}
	rows := store.SliceToMaps(items)
	_ = proj
	return app.Analytics.InsertBatch(tableName, rows)
}

// MaterializeAnalytics backfills existing Eloquent records of model T into `app.Analytics`,
// defines all supplied pre-aggregated OLAP `rollups`, and starts real-time CDC materialization via `ObserveAnalytics[T]`.
func MaterializeAnalytics[T any](ctx context.Context, app *App, rollups ...analytics.RollupDefinition) (func(), int, error) {
	count, err := SyncAnalyticsTable[T](ctx, app)
	if err != nil {
		return func() {}, 0, err
	}
	unsub, err := ObserveAnalytics[T](app, AnalyticsObserveOptions{
		Rollups:        rollups,
		SkipReplicated: true,
	})
	if err != nil {
		return func() {}, count, err
	}
	return unsub, count, nil
}

func resolveAnalyticsTenant(ctx context.Context, req *analytics.QueryRequest) error {
	if ctx == nil || req == nil {
		return nil
	}
	ctxTenant := strings.TrimSpace(store.CurrentTenantID(ctx))
	reqTenant := strings.TrimSpace(req.TenantID)
	if ctxTenant != "" && !store.IsRLSBypassed(ctx) {
		if reqTenant != "" && reqTenant != ctxTenant {
			return fmt.Errorf("%w: analytics query tenant %q conflicts with context tenant %q", store.ErrCrossTenantAccess, reqTenant, ctxTenant)
		}
		req.TenantID = ctxTenant
	}
	return nil
}

// QueryAnalytics executes a vectorized OLAP query against `app.Analytics`, automatically enforcing
// Multi-Tenant RLS scoping when a tenant is present in `ctx`.
func (app *App) QueryAnalytics(ctx context.Context, req analytics.QueryRequest) (analytics.QueryResult, error) {
	if app == nil || app.Analytics == nil {
		return analytics.QueryResult{}, errors.New("mvc: Analytics engine is not initialized")
	}
	if err := resolveAnalyticsTenant(ctx, &req); err != nil {
		return analytics.QueryResult{}, err
	}
	return app.Analytics.Query(req)
}

// DefineAnalyticsRollup registers an incremental pre-aggregated OLAP rollup cube on `app.Analytics`.
func (app *App) DefineAnalyticsRollup(def analytics.RollupDefinition) (*analytics.MaterializedRollup, error) {
	if app == nil || app.Analytics == nil {
		return nil, errors.New("mvc: Analytics engine is not initialized")
	}
	return app.Analytics.DefineRollup(def)
}

// QueryAnalyticsRollup queries a named `MaterializedRollup` on `app.Analytics`, automatically enforcing
// Multi-Tenant RLS scoping when a tenant is present in `ctx`.
func (app *App) QueryAnalyticsRollup(ctx context.Context, rollupName string, req analytics.QueryRequest) (analytics.QueryResult, error) {
	if app == nil || app.Analytics == nil {
		return analytics.QueryResult{}, errors.New("mvc: Analytics engine is not initialized")
	}
	req.RollupName = strings.TrimSpace(rollupName)
	return app.QueryAnalytics(ctx, req)
}

// ScatterGatherAnalytics executes a distributed scatter-gather columnar OLAP query (`CLUSTER.ANALYTICS.QUERY`)
// across the local node and all reachable, non-isolated ClusterMesh peers over TCP and UDP Envelope v1,
// merging partial group accumulators via `analytics.MergeQueryResults`.
func (cm *ClusterMesh) ScatterGatherAnalytics(ctx context.Context, req analytics.QueryRequest) (analytics.QueryResult, error) {
	if cm == nil || cm.app == nil || cm.app.Analytics == nil {
		return analytics.QueryResult{}, errors.New("mvc: ClusterMesh or Analytics is not initialized")
	}
	if err := resolveAnalyticsTenant(ctx, &req); err != nil {
		return analytics.QueryResult{}, err
	}
	cm.scatterGatherQueries.Add(1)

	shardReq := req
	shardReq.IncludePartials = true
	shardReq.RollupName = "" // Evaluate full partial groups for lossless cross-node merge

	var shardResults []analytics.QueryResult
	if localRes, err := cm.app.Analytics.Query(shardReq); err == nil {
		localRes.ParticipatingNodes = []string{cm.NodeID()}
		shardResults = append(shardResults, localRes)
	}

	peers := cm.Peers()
	localAddr := cm.LocalAddr()
	var activePeers []ClusterPeerInfo
	for _, p := range peers {
		if p.Addr == "" || p.Addr == localAddr || p.Status == "left" || p.Status == "dead" {
			continue
		}
		if cm.IsPeerIsolated(p.NodeID) || cm.IsPeerIsolated(p.Addr) {
			continue
		}
		activePeers = append(activePeers, p)
	}

	if len(activePeers) > 0 {
		wirePayload, _ := json.Marshal(shardReq)
		resCh := make(chan *analytics.QueryResult, len(activePeers))
		for _, peer := range activePeers {
			go func(p ClusterPeerInfo) {
				// 1. Try TCP Envelope v1 ("CLUSTER.ANALYTICS.SHARD_QUERY")
				if cli, _, err := cm.getOrCreateTCPClient(p.Addr); err == nil {
					qCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
					resp, callErr := cli.Call(qCtx, rawunified.TCPRequest{
						Route:      "CLUSTER.ANALYTICS.SHARD_QUERY",
						Payload:    wirePayload,
						Idempotent: true,
					})
					cancel()
					if callErr == nil && resp != nil {
						var sr analytics.QueryResult
						if json.Unmarshal(resp.Payload, &sr) == nil {
							if len(sr.ParticipatingNodes) == 0 {
								sr.ParticipatingNodes = []string{p.NodeID}
							}
							resCh <- &sr
							return
						}
					}
				}
				// 2. Fallback to UDP Envelope v1 ("CLUSTER.ANALYTICS.SHARD_QUERY")
				uCfg := rawunified.DefaultUDPClientConfig(p.Addr)
				uCfg.DefaultTimeout = 500 * time.Millisecond
				if uClient, err := rawunified.NewUDPClient(uCfg); err == nil {
					qCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
					uResp, uErr := uClient.Call(qCtx, rawunified.UDPRequest{
						Route:      "CLUSTER.ANALYTICS.SHARD_QUERY",
						Payload:    wirePayload,
						Idempotent: true,
					})
					cancel()
					_ = uClient.Close()
					if uErr == nil && uResp.StatusCode == rawunified.UDPStatusOK {
						var sr analytics.QueryResult
						if json.Unmarshal(uResp.Payload, &sr) == nil {
							if len(sr.ParticipatingNodes) == 0 {
								sr.ParticipatingNodes = []string{p.NodeID}
							}
							resCh <- &sr
							return
						}
					}
				}
				resCh <- nil
			}(peer)
		}
		for range activePeers {
			if sr := <-resCh; sr != nil {
				shardResults = append(shardResults, *sr)
			}
		}
	}

	return analytics.MergeQueryResults(req, shardResults), nil
}

// ============================================================================
// HTTP Handlers (`/_rawgo/analytics/*` and `/api/analytics/*`)
// ============================================================================

func (app *App) handleAnalyticsStatsHTTP(w http.ResponseWriter, _ *http.Request) {
	_ = rawhttp.JSON(w, http.StatusOK, app.Analytics.Stats())
}

func (app *App) handleAnalyticsIngestHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Table string           `json:"table"`
		Rows  []map[string]any `json:"rows,omitempty"`
		Event *analytics.CDCEvent `json:"event,omitempty"`
		analytics.CDCEvent
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	ctxTenant := store.CurrentTenantID(r.Context())
	if len(req.Rows) > 0 {
		for i := range req.Rows {
			if ctxTenant != "" && req.Rows[i]["tenant_id"] == nil {
				req.Rows[i]["tenant_id"] = ctxTenant
			}
		}
		n, err := app.Analytics.InsertBatch(req.Table, req.Rows)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ingested": n, "stats": app.Analytics.Stats()})
		return
	}
	ev := req.CDCEvent
	if req.Event != nil {
		ev = *req.Event
	}
	if ev.Table == "" {
		ev.Table = req.Table
	}
	if ev.TenantID == "" {
		ev.TenantID = ctxTenant
	}
	if err := app.Analytics.ApplyCDC(ev); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ingested": 1, "stats": app.Analytics.Stats()})
}

func (app *App) handleAnalyticsQueryHTTP(w http.ResponseWriter, r *http.Request) {
	var req analytics.QueryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	res, err := app.QueryAnalytics(r.Context(), req)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrCrossTenantAccess) {
			status = http.StatusForbidden
		}
		_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, res)
}

func (app *App) handleAnalyticsRollupDefineHTTP(w http.ResponseWriter, r *http.Request) {
	var def analytics.RollupDefinition
	if err := json.NewDecoder(r.Body).Decode(&def); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	ru, err := app.DefineAnalyticsRollup(def)
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, ru.Stats())
}

func (app *App) handleAnalyticsRollupQueryHTTP(w http.ResponseWriter, r *http.Request) {
	var req analytics.QueryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(req.RollupName)
	if name == "" {
		name = strings.TrimSpace(r.URL.Query().Get("name"))
	}
	res, err := app.QueryAnalyticsRollup(r.Context(), name, req)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrCrossTenantAccess) {
			status = http.StatusForbidden
		}
		_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, res)
}

func (app *App) handleAnalyticsClusterQueryHTTP(w http.ResponseWriter, r *http.Request) {
	var req analytics.QueryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	res, err := app.Cluster.ScatterGatherAnalytics(r.Context(), req)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrCrossTenantAccess) {
			status = http.StatusForbidden
		}
		_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	_ = rawhttp.JSON(w, http.StatusOK, res)
}

func (app *App) handleAnalyticsCompactHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Table string `json:"table"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	tbl, ok := app.Analytics.Table(req.Table)
	if !ok {
		_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": analytics.ErrTableNotFound.Error()})
		return
	}
	removed := tbl.Compact()
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
		"table":     req.Table,
		"reclaimed": removed,
		"stats":     tbl.Stats(),
	})
}

// ============================================================================
// Multiprotocol UnifiedServer Routes (WebSocket, TCP Envelope v1, UDP Envelope v1)
// ============================================================================

func (app *App) configureAnalyticsUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil || app.Analytics == nil {
		return
	}

	// 1. WebSocket (`analytics.*`)
	srv.WS().On("analytics.stats", func(c *rawunified.WSContext) error {
		return c.Reply(200, app.Analytics.Stats())
	})
	srv.WS().On("analytics.ingest", func(c *rawunified.WSContext) error {
		var ev analytics.CDCEvent
		if err := c.Bind(&ev); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if ev.TenantID == "" {
			ev.TenantID = store.CurrentTenantID(c.Context())
		}
		if err := app.Analytics.ApplyCDC(ev); err != nil {
			return c.ReplyError(400, "INGEST_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ingested": 1, "stats": app.Analytics.Stats()})
	})
	srv.WS().On("analytics.query", func(c *rawunified.WSContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.QueryAnalytics(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "QUERY_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})
	srv.WS().On("analytics.rollup.define", func(c *rawunified.WSContext) error {
		var def analytics.RollupDefinition
		if err := c.Bind(&def); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		ru, err := app.DefineAnalyticsRollup(def)
		if err != nil {
			return c.ReplyError(400, "ROLLUP_FAILED", err.Error())
		}
		return c.Reply(200, ru.Stats())
	})
	srv.WS().On("analytics.rollup.query", func(c *rawunified.WSContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.QueryAnalyticsRollup(c.Context(), req.RollupName, req)
		if err != nil {
			return c.ReplyError(400, "ROLLUP_QUERY_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})
	srv.WS().On("analytics.cluster.query", func(c *rawunified.WSContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.Cluster.ScatterGatherAnalytics(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "CLUSTER_QUERY_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})

	// 2. TCP Envelope v1 (`ANALYTICS.*` & `CLUSTER.ANALYTICS.*`)
	srv.TCP().Route("ANALYTICS.STATS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, app.Analytics.Stats())
	})
	srv.TCP().Route("ANALYTICS.INGEST", func(c *rawunified.TCPContext) error {
		var ev analytics.CDCEvent
		if err := c.Bind(&ev); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if ev.TenantID == "" {
			ev.TenantID = store.CurrentTenantID(c.Context())
		}
		if err := app.Analytics.ApplyCDC(ev); err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ingested": 1, "stats": app.Analytics.Stats()})
	})
	srv.TCP().Route("ANALYTICS.QUERY", func(c *rawunified.TCPContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.QueryAnalytics(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})
	srv.TCP().Route("ANALYTICS.ROLLUP.DEFINE", func(c *rawunified.TCPContext) error {
		var def analytics.RollupDefinition
		if err := c.Bind(&def); err != nil {
			return c.ReplyString(400, err.Error())
		}
		ru, err := app.DefineAnalyticsRollup(def)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, ru.Stats())
	})
	srv.TCP().Route("ANALYTICS.ROLLUP.QUERY", func(c *rawunified.TCPContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.QueryAnalyticsRollup(c.Context(), req.RollupName, req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})
	srv.TCP().Route("CLUSTER.ANALYTICS.QUERY", func(c *rawunified.TCPContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.Cluster.ScatterGatherAnalytics(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})
	srv.TCP().Route("CLUSTER.ANALYTICS.SHARD_QUERY", func(c *rawunified.TCPContext) error {
		var req analytics.QueryRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		req.IncludePartials = true
		res, err := app.Analytics.Query(req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		res.ParticipatingNodes = []string{app.Cluster.NodeID()}
		return c.ReplyJSON(200, res)
	})

	// 3. UDP Envelope v1 (`ANALYTICS.*` & `CLUSTER.ANALYTICS.*`)
	srv.UDP().Route("ANALYTICS.STATS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		return c.ReplyJSON(rawunified.UDPStatusOK, app.Analytics.Stats())
	})
	srv.UDP().Route("ANALYTICS.INGEST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var ev analytics.CDCEvent
		if err := c.BindJSON(&ev); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		if ev.TenantID == "" {
			ev.TenantID = store.CurrentTenantID(c.Context())
		}
		if err := app.Analytics.ApplyCDC(ev); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ingested": 1})
	})
	srv.UDP().Route("ANALYTICS.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req analytics.QueryRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.QueryAnalytics(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
	srv.UDP().Route("ANALYTICS.ROLLUP.DEFINE", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var def analytics.RollupDefinition
		if err := c.BindJSON(&def); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		ru, err := app.DefineAnalyticsRollup(def)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, ru.Stats())
	})
	srv.UDP().Route("ANALYTICS.ROLLUP.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req analytics.QueryRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.QueryAnalyticsRollup(c.Context(), req.RollupName, req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
	srv.UDP().Route("CLUSTER.ANALYTICS.QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req analytics.QueryRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.Cluster.ScatterGatherAnalytics(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
	srv.UDP().Route("CLUSTER.ANALYTICS.SHARD_QUERY", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req analytics.QueryRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		req.IncludePartials = true
		res, err := app.Analytics.Query(req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res.ParticipatingNodes = []string{app.Cluster.NodeID()}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
}
