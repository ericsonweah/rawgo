package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// GraphQLOptions configures the MVC GraphQL Engine integration.
type GraphQLOptions struct {
	MaxDepth         int
	EnablePlayground bool
	Schema           *graphql.Schema
}

// GraphQLSubscriptionRequest represents a multiprotocol GraphQL subscription request over WS, TCP, or UDP.
type GraphQLSubscriptionRequest struct {
	SubscriptionID string         `json:"subscription_id,omitempty"`
	TenantID       string         `json:"tenant_id,omitempty"`
	Query          string         `json:"query"`
	OperationName  string         `json:"operationName,omitempty"`
	Variables      map[string]any `json:"variables,omitempty"`
}

func resolveGraphQLSubscriptionContext(ctx context.Context, req GraphQLSubscriptionRequest) (context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqTenant := strings.TrimSpace(req.TenantID)
	if reqTenant == "" && req.Variables != nil {
		if tv, ok := req.Variables["tenant_id"].(string); ok {
			reqTenant = strings.TrimSpace(tv)
		}
	}
	if reqTenant != "" {
		if cur := store.CurrentTenantID(ctx); cur != "" && cur != reqTenant && !store.IsRLSBypassed(ctx) {
			return ctx, store.ErrCrossTenantAccess
		}
		ctx = store.WithTenant(ctx, reqTenant)
	}
	return ctx, nil
}

// GraphQLSubscriptionEvent represents a server-pushed GraphQL subscription payload over WS, TCP, or UDP.
type GraphQLSubscriptionEvent struct {
	SubscriptionID string           `json:"subscription_id"`
	Result         graphql.Response `json:"result"`
}

type loaderStatsTracker interface {
	BatchCalls() int64
	TotalKeysLoaded() int64
	CacheHits() int64
}

// GraphQLEngine coordinates the application's GraphQL Schema, HTTP Handler, per-request N+1 DataLoaders,
// and real-time GraphQL Subscriptions across HTTP, WebSocket, TCP, and UDP.
type GraphQLEngine struct {
	app     *App
	Schema  *graphql.Schema
	Handler *graphql.Handler

	mu              sync.RWMutex
	loaderFactories map[string]func(ctx context.Context) any
	lastLoaders     map[string]loaderStatsTracker
	subCancels      map[string]context.CancelFunc
	subSeq          atomic.Uint64
}

// RegisterLoaderFactory registers a named per-request DataLoader constructor that is automatically
// instantiated and attached to ctx on every GraphQL Execute or Subscribe call.
func (g *GraphQLEngine) RegisterLoaderFactory(name string, factory func(ctx context.Context) any) {
	if g == nil || strings.TrimSpace(name) == "" || factory == nil {
		return
	}
	g.mu.Lock()
	g.loaderFactories[name] = factory
	g.mu.Unlock()
}

// LastLoaderStats returns the (batchCalls, totalKeysLoaded, cacheHits) recorded by the most recent
// per-request DataLoader instance created for name.
func (g *GraphQLEngine) LastLoaderStats(name string) (batchCalls, totalKeys, cacheHits int64) {
	if g == nil {
		return 0, 0, 0
	}
	g.mu.RLock()
	tracker := g.lastLoaders[name]
	g.mu.RUnlock()
	if tracker == nil {
		return 0, 0, 0
	}
	return tracker.BatchCalls(), tracker.TotalKeysLoaded(), tracker.CacheHits()
}

func (g *GraphQLEngine) newRequestLoaderRegistry(ctx context.Context) *graphql.LoaderRegistry {
	reg := graphql.NewLoaderRegistry()
	g.mu.Lock()
	defer g.mu.Unlock()
	for name, fn := range g.loaderFactories {
		inst := fn(ctx)
		reg.Register(name, inst)
		if tracker, ok := inst.(loaderStatsTracker); ok {
			g.lastLoaders[name] = tracker
		}
	}
	return reg
}

// Execute runs a GraphQL query or mutation Request against app.GraphQL.Schema.
func (g *GraphQLEngine) Execute(ctx context.Context, req graphql.Request) graphql.Response {
	if g == nil || g.Schema == nil {
		return graphql.Response{
			Errors: []graphql.GraphQLError{{Message: "mvc: GraphQL schema is not initialized"}},
		}
	}
	resp := g.Schema.Execute(ctx, req)
	if g.app != nil && g.app.Metrics != nil {
		g.app.Metrics.Counter("rawgo_graphql_executions_total").Inc()
		if resp.HasErrors() {
			g.app.Metrics.Counter("rawgo_graphql_errors_total").Inc()
		}
	}
	return resp
}

// Subscribe starts a real-time GraphQL subscription against app.GraphQL.Schema.
func (g *GraphQLEngine) Subscribe(ctx context.Context, req graphql.Request) (<-chan graphql.Response, error) {
	if g == nil || g.Schema == nil {
		return nil, errors.New("mvc: GraphQL schema is not initialized")
	}
	ch, err := g.Schema.Subscribe(ctx, req)
	if err == nil && g.app != nil && g.app.Metrics != nil {
		g.app.Metrics.Counter("rawgo_graphql_subscriptions_total").Inc()
	}
	return ch, err
}

// Close cancels all active multiprotocol GraphQL subscriptions.
func (g *GraphQLEngine) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	for _, cancel := range g.subCancels {
		if cancel != nil {
			cancel()
		}
	}
	clear(g.subCancels)
	g.mu.Unlock()
}

func (g *GraphQLEngine) nextSubID(custom string) string {
	clean := strings.TrimSpace(custom)
	if clean != "" {
		return clean
	}
	return fmt.Sprintf("gql-sub-%d", g.subSeq.Add(1))
}

func (g *GraphQLEngine) registerSubCancel(key string, cancel context.CancelFunc) {
	g.mu.Lock()
	if prev, ok := g.subCancels[key]; ok && prev != nil {
		prev()
	}
	g.subCancels[key] = cancel
	g.mu.Unlock()
}

// Unsubscribe cancels one or all active GraphQL subscriptions for peerPrefix.
func (g *GraphQLEngine) Unsubscribe(peerPrefix, subID string) {
	if g == nil {
		return
	}
	cleanID := strings.TrimSpace(subID)
	g.mu.Lock()
	defer g.mu.Unlock()
	if cleanID != "" {
		key := peerPrefix + "|" + cleanID
		if cancel, ok := g.subCancels[key]; ok && cancel != nil {
			cancel()
		}
		delete(g.subCancels, key)
		return
	}
	prefix := peerPrefix + "|"
	for k, cancel := range g.subCancels {
		if strings.HasPrefix(k, prefix) {
			if cancel != nil {
				cancel()
			}
			delete(g.subCancels, k)
		}
	}
}

// SubscribeWS starts a real-time GraphQL subscription over a unified WebSocket session/connection,
// streaming "graphql.next" event envelopes as events arrive.
func (g *GraphQLEngine) SubscribeWS(
	ctx context.Context,
	session *rawunified.WSSession,
	conn *rawunified.WSConn,
	req GraphQLSubscriptionRequest,
) (string, error) {
	if g == nil || (session == nil && conn == nil) {
		return "", errors.New("mvc: WebSocket session or connection is required")
	}
	var err error
	ctx, err = resolveGraphQLSubscriptionContext(ctx, req)
	if err != nil {
		return "", err
	}
	subID := g.nextSubID(req.SubscriptionID)
	peerID := ""
	if session != nil {
		peerID = session.ID()
	} else {
		peerID = conn.RemoteAddr()
	}
	subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ch, err := g.Subscribe(subCtx, graphql.Request{
		Query:         req.Query,
		OperationName: req.OperationName,
		Variables:     req.Variables,
	})
	if err != nil {
		cancel()
		return "", err
	}
	g.registerSubCancel("ws:"+peerID+"|"+subID, cancel)

	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case resp, ok := <-ch:
				if !ok {
					return
				}
				payload := GraphQLSubscriptionEvent{
					SubscriptionID: subID,
					Result:         resp,
				}
				wsEnv, err := rawunified.NewWSEventEnvelope("graphql.next", payload)
				if err != nil {
					continue
				}
				var sendErr error
				if session != nil {
					sendErr = session.SendEnvelope(wsEnv)
				} else if conn != nil {
					raw, _ := json.Marshal(payload)
					sendErr = conn.WriteText(subCtx, string(raw))
				}
				if sendErr != nil {
					cancel()
					return
				}
			}
		}
	}()
	return subID, nil
}

// SubscribeTCP starts a real-time GraphQL subscription over a unified TCP Envelope v1 connection,
// pushing "graphql.next.<subID>" MsgServerPush frames as events arrive.
func (g *GraphQLEngine) SubscribeTCP(
	ctx context.Context,
	conn *rawunified.TCPConn,
	req GraphQLSubscriptionRequest,
) (string, error) {
	if g == nil || conn == nil {
		return "", errors.New("mvc: TCP connection is required")
	}
	var err error
	ctx, err = resolveGraphQLSubscriptionContext(ctx, req)
	if err != nil {
		return "", err
	}
	subID := g.nextSubID(req.SubscriptionID)
	subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ch, err := g.Subscribe(subCtx, graphql.Request{
		Query:         req.Query,
		OperationName: req.OperationName,
		Variables:     req.Variables,
	})
	if err != nil {
		cancel()
		return "", err
	}
	g.registerSubCancel(fmt.Sprintf("tcp:%d|%s", conn.ID(), subID), cancel)

	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case resp, ok := <-ch:
				if !ok {
					return
				}
				payload := GraphQLSubscriptionEvent{
					SubscriptionID: subID,
					Result:         resp,
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					continue
				}
				if err := conn.SendPush("graphql.next."+subID, raw, map[string]string{
					"subscription_id": subID,
				}); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return subID, nil
}

// SubscribeUDP starts a real-time GraphQL subscription over a unified UDP endpoint,
// transmitting "graphql.next.<subID>" UDPMsgDatagram frames as events arrive.
func (g *GraphQLEngine) SubscribeUDP(
	ctx context.Context,
	pc net.PacketConn,
	remoteAddr net.Addr,
	req GraphQLSubscriptionRequest,
) (string, error) {
	if g == nil || pc == nil || remoteAddr == nil {
		return "", errors.New("mvc: UDP packetConn and remoteAddr are required")
	}
	var err error
	ctx, err = resolveGraphQLSubscriptionContext(ctx, req)
	if err != nil {
		return "", err
	}
	subID := g.nextSubID(req.SubscriptionID)
	subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ch, err := g.Subscribe(subCtx, graphql.Request{
		Query:         req.Query,
		OperationName: req.OperationName,
		Variables:     req.Variables,
	})
	if err != nil {
		cancel()
		return "", err
	}
	g.registerSubCancel("udp:"+remoteAddr.String()+"|"+subID, cancel)

	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case resp, ok := <-ch:
				if !ok {
					return
				}
				payload := GraphQLSubscriptionEvent{
					SubscriptionID: subID,
					Result:         resp,
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					continue
				}
				wire, err := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
					Version:    1,
					Type:       rawunified.UDPMsgDatagram,
					Flags:      1, // uudp.FlagCompressed
					StatusCode: rawunified.UDPStatusOK,
					Route:      "graphql.next." + subID,
					Metadata: map[string]string{
						"subscription_id": subID,
					},
					Payload: raw,
				})
				if err != nil {
					continue
				}
				if _, err := pc.WriteTo(wire, remoteAddr); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return subID, nil
}

func (app *App) configureGraphQLIntegration(opts *GraphQLOptions) error {
	maxDepth := 15
	enablePlayground := true
	var customSchema *graphql.Schema
	if opts != nil {
		if opts.MaxDepth > 0 {
			maxDepth = opts.MaxDepth
		}
		enablePlayground = opts.EnablePlayground
		customSchema = opts.Schema
	}

	eng := &GraphQLEngine{
		app:             app,
		loaderFactories: make(map[string]func(ctx context.Context) any),
		lastLoaders:     make(map[string]loaderStatsTracker),
		subCancels:      make(map[string]context.CancelFunc),
	}

	if customSchema != nil {
		eng.Schema = customSchema
	} else {
		queryType := graphql.NewObject(graphql.ObjectConfig{
			Name:        "Query",
			Description: "RawGo MVC Root Query",
			Fields: graphql.FieldMap{
				"health": {
					Type:        graphql.NewNonNull(graphql.GraphQLJSON),
					Description: "Returns the current MVC HealthChecker snapshot.",
					Resolve: func(ctx context.Context, _ graphql.ResolveParams) (any, error) {
						if app.Health == nil {
							return map[string]any{"status": "ok"}, nil
						}
						rep, _ := app.Health.Run(ctx)
						return rep, nil
					},
				},
				"primitives": {
					Type:        graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(graphql.GraphQLJSON))),
					Description: "Returns all standalone RawGo primitives composed by MVC.",
					Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
						return IntegratedPrimitives(), nil
					},
				},
				"ragSearch": {
					Type:        graphql.NewNonNull(graphql.GraphQLJSON),
					Description: "Executes a Hybrid BM25F + HNSW RRF search and AI synthesis.",
					Args: graphql.ArgumentConfigMap{
						"query":          {Type: graphql.NewNonNull(graphql.GraphQLString)},
						"topK":           {Type: graphql.GraphQLInt, DefaultValue: 5},
						"termFilters":    {Type: graphql.GraphQLJSON},
						"metadataFilter": {Type: graphql.GraphQLJSON},
					},
					Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
						q := fmt.Sprint(p.Args["query"])
						topK, _ := p.Args["topK"].(int)
						termFilters := coerceTermFiltersMap(p.Args["termFilters"])
						metaFilter := coerceStringMap(p.Args["metadataFilter"])
						return app.HybridSearchRAGFiltered(ctx, q, topK, termFilters, metaFilter)
					},
				},
				"eloquentCursorPaginate": {
					Type:        graphql.NewNonNull(graphql.GraphQLJSON),
					Description: "Executes bidirectional composite keyset cursor pagination on any registered Eloquent table.",
					Args: graphql.ArgumentConfigMap{
						"table":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
						"cursor":    {Type: graphql.GraphQLString, DefaultValue: ""},
						"perPage":   {Type: graphql.GraphQLInt, DefaultValue: 10},
						"orderBy":   {Type: graphql.GraphQLString, DefaultValue: "id"},
						"orderDesc": {Type: graphql.GraphQLBoolean, DefaultValue: false},
					},
					Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
						if app.ModelEventHub == nil {
							return nil, errors.New("mvc: ModelEventHub is not initialized")
						}
						table := fmt.Sprint(p.Args["table"])
						cursor, _ := p.Args["cursor"].(string)
						perPage, _ := p.Args["perPage"].(int)
						orderBy, _ := p.Args["orderBy"].(string)
						orderDesc, _ := p.Args["orderDesc"].(bool)
						return app.ModelEventHub.CursorPaginateSpec(ctx, store.CursorPaginateSpec{
							Query: store.LiveQuerySpec{
								Table:     table,
								OrderBy:   orderBy,
								OrderDesc: orderDesc,
							},
							Cursor:  cursor,
							PerPage: perPage,
						})
					},
				},
			},
		})

		mutationType := graphql.NewObject(graphql.ObjectConfig{
			Name:        "Mutation",
			Description: "RawGo MVC Root Mutation",
			Fields: graphql.FieldMap{
				"executeOperation": {
					Type:        graphql.GraphQLJSON,
					Description: "Executes a registered reusable MVC domain operation.",
					Args: graphql.ArgumentConfigMap{
						"name":  {Type: graphql.NewNonNull(graphql.GraphQLString)},
						"input": {Type: graphql.GraphQLJSON},
					},
					Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
						opName := fmt.Sprint(p.Args["name"])
						inMap, _ := p.Args["input"].(map[string]any)
						return app.ExecuteOperation(ctx, opName, inMap)
					},
				},
			},
		})

		subscriptionType := graphql.NewObject(graphql.ObjectConfig{
			Name:        "Subscription",
			Description: "RawGo MVC Root Subscription",
			Fields: graphql.FieldMap{
				"eloquentEvents": {
					Type:        graphql.NewNonNull(graphql.GraphQLJSON),
					Description: "Streams real-time AfterCommit Eloquent ModelEvents matching pattern.",
					Args: graphql.ArgumentConfigMap{
						"pattern": {Type: graphql.GraphQLString, DefaultValue: "eloquent.*"},
					},
					Subscribe: func(ctx context.Context, p graphql.ResolveParams) (<-chan any, error) {
						if app.DB == nil {
							return nil, errors.New("mvc: app.DB is not initialized")
						}
						pattern, _ := p.Args["pattern"].(string)
						if strings.TrimSpace(pattern) == "" {
							pattern = "eloquent.*"
						}
						subTenant := store.CurrentTenantID(ctx)
						bypassRLS := store.IsRLSBypassed(ctx)
						out := make(chan any, 16)
						unsub := app.DB.ModelEvents().Subscribe(pattern, func(_ context.Context, ev store.ModelEvent) {
							if !bypassRLS && ev.TenantID != "" && ev.TenantID != subTenant {
								return
							}
							select {
							case out <- ev:
							default:
							}
						})
						go func() {
							<-ctx.Done()
							unsub()
							close(out)
						}()
						return out, nil
					},
				},
				"liveQuery": {
					Type:        graphql.NewNonNull(graphql.GraphQLJSON),
					Description: "Streams reactive Eloquent LiveQuery snapshots and incremental added/updated/removed diffs.",
					Args: graphql.ArgumentConfigMap{
						"table":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
						"where":     {Type: graphql.GraphQLJSON},
						"with":      {Type: graphql.NewList(graphql.NewNonNull(graphql.GraphQLString))},
						"withCount": {Type: graphql.NewList(graphql.NewNonNull(graphql.GraphQLString))},
						"orderBy":   {Type: graphql.GraphQLString, DefaultValue: ""},
						"orderDesc": {Type: graphql.GraphQLBoolean, DefaultValue: false},
						"limit":     {Type: graphql.GraphQLInt, DefaultValue: 0},
					},
					Subscribe: func(ctx context.Context, p graphql.ResolveParams) (<-chan any, error) {
						if app.DB == nil {
							return nil, errors.New("mvc: app.DB is not initialized")
						}
						spec := store.LiveQuerySpec{
							Table:     fmt.Sprint(p.Args["table"]),
							Where:     coerceAnyMap(p.Args["where"]),
							With:      coerceStringSlice(p.Args["with"]),
							WithCount: coerceStringSlice(p.Args["withCount"]),
						}
						if ob, ok := p.Args["orderBy"].(string); ok {
							spec.OrderBy = ob
						}
						if od, ok := p.Args["orderDesc"].(bool); ok {
							spec.OrderDesc = od
						}
						if lim, ok := p.Args["limit"].(int); ok {
							spec.Limit = lim
						}
						out := make(chan any, 16)
						snap, unsub, err := app.DB.LiveQueries().Subscribe(ctx, spec, func(_ context.Context, delta store.LiveQueryDelta) {
							select {
							case out <- delta:
							default:
							}
						})
						if err != nil {
							close(out)
							return nil, err
						}
						out <- snap
						go func() {
							<-ctx.Done()
							unsub()
						}()
						return out, nil
					},
				},
			},
		})

		schema, err := graphql.NewSchema(graphql.SchemaConfig{
			Query:         queryType,
			Mutation:      mutationType,
			Subscription:  subscriptionType,
			MaxDepth:      maxDepth,
			LoaderFactory: eng.newRequestLoaderRegistry,
		})
		if err != nil {
			return err
		}
		eng.Schema = schema
	}

	eng.Handler = graphql.NewHandler(graphql.HandlerConfig{
		Schema:           eng.Schema,
		EnablePlayground: enablePlayground,
	})
	app.GraphQL = eng

	app.MountGraphQLRoutes("/graphql")
	app.MountGraphQLRoutes("/api/graphql")

	app.RegisterOperation("graphql.execute", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		query, _ := input["query"].(string)
		opName, _ := input["operationName"].(string)
		vars, _ := input["variables"].(map[string]any)
		return a.GraphQL.Execute(ctx, graphql.Request{
			Query:         query,
			OperationName: opName,
			Variables:     vars,
		}), nil
	})

	if app.Health != nil {
		app.Health.Register("graphql", func(_ context.Context) error {
			if app.GraphQL == nil || app.GraphQL.Schema == nil {
				return errors.New("graphql schema not initialized")
			}
			return nil
		})
	}

	return nil
}

// MountGraphQLRoutes mounts HTTP GET and POST GraphQL handlers at path on app.Router.
func (app *App) MountGraphQLRoutes(path string) {
	if app == nil || app.Router == nil || app.GraphQL == nil || app.GraphQL.Handler == nil {
		return
	}
	clean := "/" + strings.Trim(strings.TrimSpace(path), "/")
	if clean == "/" {
		clean = "/graphql"
	}
	app.Router.Get(clean, func(w http.ResponseWriter, r *http.Request) {
		app.GraphQL.Handler.ServeHTTP(w, r)
	})
	app.Router.Post(clean, func(w http.ResponseWriter, r *http.Request) {
		app.GraphQL.Handler.ServeHTTP(w, r)
	})
}

// ============================================================================
// Declarative Eloquent-to-GraphQL Model & N+1 DataLoader Registration
// ============================================================================

// RegisterGraphQLLoader registers a typed N+1 batching DataLoader[K, V] factory on app.GraphQL
// so every GraphQL query/subscription execution receives a fresh per-request DataLoader under name.
func RegisterGraphQLLoader[K comparable, V any](
	app *App,
	name string,
	batchFn graphql.BatchFunc[K, V],
	opts ...graphql.DataLoaderOptions,
) {
	if app == nil || app.GraphQL == nil || batchFn == nil {
		return
	}
	app.GraphQL.RegisterLoaderFactory(name, func(_ context.Context) any {
		return graphql.NewDataLoader[K, V](batchFn, opts...)
	})
}

// RegisterGraphQLBelongsToLoader registers a per-request N+1 batching DataLoader[string, Parent]
// on app.GraphQL that coalesces concurrent parent lookups into a single `Model[Parent](app).WhereIn(col, keys).Get(ctx)` query.
func RegisterGraphQLBelongsToLoader[Parent any](app *App, loaderName string, keyColumn ...string) {
	col := "id"
	if len(keyColumn) > 0 && strings.TrimSpace(keyColumn[0]) != "" {
		col = strings.TrimSpace(keyColumn[0])
	}
	RegisterGraphQLLoader[string, Parent](app, loaderName, func(ctx context.Context, keys []string) (map[string]Parent, error) {
		anyKeys := make([]any, len(keys))
		for i, k := range keys {
			anyKeys[i] = k
		}
		rows, err := Model[Parent](app).WithoutEvents().WhereIn(col, anyKeys...).Get(ctx)
		if err != nil {
			return nil, err
		}
		out := make(map[string]Parent, len(rows))
		for _, item := range rows {
			var kVal string
			if col == "id" {
				kVal = store.PrimaryKeyValue(item)
			} else {
				m := store.ToMap(item)
				if raw, ok := m[col]; ok && raw != nil {
					kVal = fmt.Sprint(raw)
				}
			}
			if kVal != "" {
				out[kVal] = item
			}
		}
		return out, nil
	})
}

// RegisterGraphQLHasManyLoader registers a per-request N+1 batching DataLoader[string, []Child]
// on app.GraphQL that coalesces concurrent child slice lookups into a single `Model[Child](app).WhereIn(foreignKeyCol, keys).Get(ctx)` query.
func RegisterGraphQLHasManyLoader[Child any](app *App, loaderName string, foreignKeyCol string) {
	fk := strings.TrimSpace(foreignKeyCol)
	RegisterGraphQLLoader[string, []Child](app, loaderName, func(ctx context.Context, keys []string) (map[string][]Child, error) {
		anyKeys := make([]any, len(keys))
		for i, k := range keys {
			anyKeys[i] = k
		}
		rows, err := Model[Child](app).WithoutEvents().WhereIn(fk, anyKeys...).Get(ctx)
		if err != nil {
			return nil, err
		}
		out := make(map[string][]Child, len(keys))
		for _, item := range rows {
			m := store.ToMap(item)
			if raw, ok := m[fk]; ok && raw != nil {
				parentID := fmt.Sprint(raw)
				out[parentID] = append(out[parentID], item)
			}
		}
		return out, nil
	})
}

// GraphQLModelConfig configures automatic GraphQL ObjectType and CRUD/Subscription field generation for an Eloquent model T.
type GraphQLModelConfig[T any] struct {
	TypeName         string
	Singular         string
	Plural           string
	Preloads         []string
	Fields           graphql.FieldMap
	ViewPermission   string
	UpdatePermission string
	DeletePermission string
}

// RegisterGraphQLModel reflects Eloquent struct model T into a *graphql.ObjectType (automatically omitting `db:"hidden"` fields),
// registers it on app.GraphQL.Schema, and wires Query (<singular>, <plural>), Mutation (create<Type>, update<Type>, delete<Type>),
// and Subscription (<singular>Events) fields onto app.GraphQL.Schema.
func RegisterGraphQLModel[T any](app *App, cfg GraphQLModelConfig[T]) *graphql.ObjectType {
	if app == nil || app.GraphQL == nil || app.GraphQL.Schema == nil {
		return nil
	}
	store.RegisterModel[T](app.DB)
	table := store.TableNameOf[T]()

	var zero T
	rt := reflect.TypeOf(zero)
	for rt != nil && rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	typeName := strings.TrimSpace(cfg.TypeName)
	if typeName == "" && rt != nil {
		typeName = rt.Name()
	}
	singular := strings.TrimSpace(cfg.Singular)
	if singular == "" {
		singular = strings.ToLower(typeName)
	}
	plural := strings.TrimSpace(cfg.Plural)
	if plural == "" {
		plural = singular + "s"
	}

	objType := graphql.StructToObjectType[T](typeName, cfg.Fields)
	app.GraphQL.Schema.RegisterType(objType)

	// 1. Query: <singular>(id: ID!, whereAuthorized: String)
	app.GraphQL.Schema.QueryType().AddField(singular, &graphql.FieldDefinition{
		Name:        singular,
		Description: fmt.Sprintf("Finds a single %s by primary key ID.", typeName),
		Type:        objType,
		Args: graphql.ArgumentConfigMap{
			"id":              {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"whereAuthorized": {Type: graphql.GraphQLString, DefaultValue: ""},
		},
		Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
			id := fmt.Sprint(p.Args["id"])
			mq := Model[T](app)
			if len(cfg.Preloads) > 0 {
				mq = mq.With(cfg.Preloads...)
			}
			authAction, _ := p.Args["whereAuthorized"].(string)
			authAction = strings.TrimSpace(authAction)
			if authAction == "" {
				authAction = strings.TrimSpace(cfg.ViewPermission)
			}
			if authAction != "" {
				mq = mq.WhereAuthorized(ctx, authAction)
			}
			item, err := mq.Find(ctx, id)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return nil, nil
				}
				return nil, err
			}
			return item, nil
		},
	})

	// 2. Query: <plural>(where: JSON, whereAuthorized: String, orderBy: String, orderDesc: Boolean, limit: Int, offset: Int)
	app.GraphQL.Schema.QueryType().AddField(plural, &graphql.FieldDefinition{
		Name:        plural,
		Description: fmt.Sprintf("Queries %s records with optional filters, ReBAC WhereAuthorized policy filtering, ordering, and pagination.", typeName),
		Type:        graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(objType))),
		Args: graphql.ArgumentConfigMap{
			"where":           {Type: graphql.GraphQLJSON},
			"whereAuthorized": {Type: graphql.GraphQLString, DefaultValue: ""},
			"orderBy":         {Type: graphql.GraphQLString, DefaultValue: ""},
			"orderDesc":       {Type: graphql.GraphQLBoolean, DefaultValue: false},
			"limit":           {Type: graphql.GraphQLInt, DefaultValue: 0},
			"offset":          {Type: graphql.GraphQLInt, DefaultValue: 0},
		},
		Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
			mq := Model[T](app)
			if len(cfg.Preloads) > 0 {
				mq = mq.With(cfg.Preloads...)
			}
			authAction, _ := p.Args["whereAuthorized"].(string)
			authAction = strings.TrimSpace(authAction)
			if authAction == "" {
				authAction = strings.TrimSpace(cfg.ViewPermission)
			}
			if authAction != "" {
				mq = mq.WhereAuthorized(ctx, authAction)
			}
			if whereMap, ok := p.Args["where"].(map[string]any); ok {
				for k, v := range whereMap {
					mq = mq.WhereEq(k, v)
				}
			}
			if ob, ok := p.Args["orderBy"].(string); ok && strings.TrimSpace(ob) != "" {
				od, _ := p.Args["orderDesc"].(bool)
				mq = mq.OrderBy(strings.TrimSpace(ob), od)
			}
			if lim, ok := p.Args["limit"].(int); ok && lim > 0 {
				mq = mq.Limit(lim)
			}
			if off, ok := p.Args["offset"].(int); ok && off > 0 {
				mq = mq.Offset(off)
			}
			return mq.Get(ctx)
		},
	})

	// 3. Mutation: create<TypeName>(input: JSON!)
	mutType := app.GraphQL.Schema.EnsureMutationType()
	mutType.AddField("create"+typeName, &graphql.FieldDefinition{
		Name:        "create" + typeName,
		Description: fmt.Sprintf("Creates a new %s record via Eloquent.", typeName),
		Type:        graphql.NewNonNull(objType),
		Args: graphql.ArgumentConfigMap{
			"input": {Type: graphql.NewNonNull(graphql.GraphQLJSON)},
		},
		Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
			rawBytes, err := json.Marshal(p.Args["input"])
			if err != nil {
				return nil, err
			}
			var model T
			if err := json.Unmarshal(rawBytes, &model); err != nil {
				return nil, err
			}
			if err := Model[T](app).Create(ctx, &model); err != nil {
				return nil, err
			}
			return model, nil
		},
	})

	// 4. Mutation: update<TypeName>(id: ID!, input: JSON!, whereAuthorized: String)
	mutType.AddField("update"+typeName, &graphql.FieldDefinition{
		Name:        "update" + typeName,
		Description: fmt.Sprintf("Updates an existing %s record by ID via Eloquent.", typeName),
		Type:        graphql.NewNonNull(objType),
		Args: graphql.ArgumentConfigMap{
			"id":              {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"input":           {Type: graphql.NewNonNull(graphql.GraphQLJSON)},
			"whereAuthorized": {Type: graphql.GraphQLString, DefaultValue: ""},
		},
		Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
			id := fmt.Sprint(p.Args["id"])
			updates, ok := p.Args["input"].(map[string]any)
			if !ok {
				return nil, errors.New("input must be a JSON object")
			}
			mq := Model[T](app)
			authAction, _ := p.Args["whereAuthorized"].(string)
			authAction = strings.TrimSpace(authAction)
			if authAction == "" {
				authAction = strings.TrimSpace(cfg.UpdatePermission)
			}
			if authAction != "" {
				mq = mq.WhereAuthorized(ctx, authAction)
			}
			return mq.Update(ctx, id, updates)
		},
	})

	// 5. Mutation: delete<TypeName>(id: ID!, whereAuthorized: String)
	mutType.AddField("delete"+typeName, &graphql.FieldDefinition{
		Name:        "delete" + typeName,
		Description: fmt.Sprintf("Deletes an existing %s record by ID via Eloquent.", typeName),
		Type:        graphql.NewNonNull(graphql.GraphQLBoolean),
		Args: graphql.ArgumentConfigMap{
			"id":              {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"whereAuthorized": {Type: graphql.GraphQLString, DefaultValue: ""},
		},
		Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
			id := fmt.Sprint(p.Args["id"])
			mq := Model[T](app)
			authAction, _ := p.Args["whereAuthorized"].(string)
			authAction = strings.TrimSpace(authAction)
			if authAction == "" {
				authAction = strings.TrimSpace(cfg.DeletePermission)
			}
			if authAction != "" {
				mq = mq.WhereAuthorized(ctx, authAction)
			}
			if err := mq.Delete(ctx, id); err != nil {
				return false, err
			}
			return true, nil
		},
	})

	// 6. Subscription: <singular>Events(stage: String = "*")
	if table != "" {
		subType := app.GraphQL.Schema.EnsureSubscriptionType()
		subType.AddField(singular+"Events", &graphql.FieldDefinition{
			Name:        singular + "Events",
			Description: fmt.Sprintf("Streams real-time AfterCommit Eloquent events for %s.", typeName),
			Type:        graphql.NewNonNull(graphql.GraphQLJSON),
			Args: graphql.ArgumentConfigMap{
				"stage": {Type: graphql.GraphQLString, DefaultValue: "*"},
			},
			Subscribe: func(ctx context.Context, p graphql.ResolveParams) (<-chan any, error) {
				subTenant := store.CurrentTenantID(ctx)
				bypassRLS := store.IsRLSBypassed(ctx)
				if !bypassRLS && store.IsRLSTable(table) && subTenant == "" {
					return nil, store.ErrTenantRequired
				}
				stage, _ := p.Args["stage"].(string)
				if strings.TrimSpace(stage) == "" {
					stage = "*"
				}
				pattern := "eloquent." + table + "." + strings.TrimSpace(stage)
				out := make(chan any, 16)
				unsub := app.DB.ModelEvents().Subscribe(pattern, func(_ context.Context, ev store.ModelEvent) {
					if !bypassRLS && ev.TenantID != "" && ev.TenantID != subTenant {
						return
					}
					select {
					case out <- ev:
					default:
					}
				})
				go func() {
					<-ctx.Done()
					unsub()
					close(out)
				}()
				return out, nil
			},
		})
	}

	return objType
}

func coerceTermFiltersMap(raw any) map[string][]string {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string][]string, len(m))
	for k, v := range m {
		out[k] = coerceStringSlice(v)
	}
	return out
}

func coerceStringMap(raw any) map[string]string {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if v != nil {
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}

func coerceAnyMap(raw any) map[string]any {
	m, _ := raw.(map[string]any)
	return m
}

func coerceStringSlice(raw any) []string {
	switch tv := raw.(type) {
	case []string:
		return tv
	case []any:
		out := make([]string, 0, len(tv))
		for _, elem := range tv {
			if elem != nil {
				out = append(out, fmt.Sprint(elem))
			}
		}
		return out
	case string:
		if strings.TrimSpace(tv) != "" {
			return []string{strings.TrimSpace(tv)}
		}
	}
	return nil
}

// NewGraphQLFederationGateway constructs an Apollo Federation v2 multi-subgraph query planner & executor (graphql v0.2.0).
func (app *App) NewGraphQLFederationGateway(subgraphs ...*graphql.FederatedSubgraph) (*graphql.FederationGateway, error) {
	return graphql.NewFederationGateway(subgraphs...)
}

// NewGraphQLTrustedDocumentStore constructs a SHA-256 persisted-query allowlist store (graphql v0.2.0).
func (app *App) NewGraphQLTrustedDocumentStore(allowAdHocQueries bool, budget graphql.ASTCostBudget) *graphql.TrustedDocumentStore {
	return graphql.NewTrustedDocumentStore(allowAdHocQueries, budget)
}
