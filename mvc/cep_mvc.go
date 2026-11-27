package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// CEPRoutingOptions configures how a CEP window pipeline, temporal sequence pattern, or stateful stream join
// materializes its emissions into app.Analytics, app.Outbox (with HMAC-SHA256 webhook fan-out), and /ws/live.
type CEPRoutingOptions struct {
	MaterializeAnalytics *bool                        `json:"materialize_analytics,omitempty"`
	AnalyticsTable       string                       `json:"analytics_table,omitempty"`
	Rollups              []analytics.RollupDefinition `json:"rollups,omitempty"`
	RouteToOutbox        bool                         `json:"route_to_outbox,omitempty"`
	OutboxTopic          string                       `json:"outbox_topic,omitempty"`
	BroadcastLive        *bool                        `json:"broadcast_live,omitempty"`
	LiveRoom             string                       `json:"live_room,omitempty"`
}

func (o CEPRoutingOptions) shouldMaterializeAnalytics(def bool) bool {
	if o.MaterializeAnalytics != nil {
		return *o.MaterializeAnalytics
	}
	return def
}

func (o CEPRoutingOptions) shouldBroadcastLive(def bool) bool {
	if o.BroadcastLive != nil {
		return *o.BroadcastLive
	}
	return def
}

// CEPEngine integrates primitives/event (Complex Event Processing & Streaming Windowed Pipeline Engine)
// with primitives/analytics (OLAP columnar & rollup materialization with late-arrival retraction),
// app.Outbox (transactional CDC outbox & HMAC-SHA256 signed webhook fan-out), and /ws/live WebSocket streaming.
type CEPEngine struct {
	app    *App
	Engine *event.CEPEngine

	mu              sync.RWMutex
	defaultRouting  CEPRoutingOptions
	windowRoutings  map[string]CEPRoutingOptions
	patternRoutings map[string]CEPRoutingOptions
	joinRoutings    map[string]CEPRoutingOptions
	busSub          event.Subscription
	modelUnsub      func()

	analyticsWindowsMaterialized  atomic.Uint64
	analyticsPatternsMaterialized atomic.Uint64
	analyticsJoinsMaterialized    atomic.Uint64
	outboxEventsPublished         atomic.Uint64
	liveEventsBroadcasted         atomic.Uint64
}

func (app *App) configureCEPIntegration() error {
	if app == nil {
		return nil
	}
	trueVal := true
	cep := &CEPEngine{
		app:    app,
		Engine: event.NewCEPEngine(),
		defaultRouting: CEPRoutingOptions{
			MaterializeAnalytics: &trueVal,
			RouteToOutbox:        true,
			BroadcastLive:        &trueVal,
		},
		windowRoutings:  make(map[string]CEPRoutingOptions),
		patternRoutings: make(map[string]CEPRoutingOptions),
		joinRoutings:    make(map[string]CEPRoutingOptions),
	}

	// Wire Window Emission Materialization (app.Analytics + app.Outbox + /ws/live)
	cep.Engine.OnWindowEmission(func(_ context.Context, em event.WindowEmission) {
		cep.handleWindowEmission(em)
	})

	// Wire Temporal Sequence Pattern Match Materialization (app.Analytics + app.Outbox + /ws/live)
	cep.Engine.OnPatternMatch(func(_ context.Context, pm event.PatternMatch) {
		cep.handlePatternMatch(pm)
	})

	// Wire Stateful Stream Join Materialization (app.Analytics + app.Outbox + /ws/live)
	cep.Engine.OnStreamJoin(func(_ context.Context, je event.JoinedStreamEvent) {
		cep.handleStreamJoin(je)
	})

	// Wire Late Event Telemetry & Live Notification
	cep.Engine.OnLateEvent(func(_ context.Context, le event.LateEventRecord) {
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_cep_late_events_total").Inc()
			app.Metrics.Counter("rawgo_cep_late_events_dropped_total").Inc()
		}
		if app.Live != nil {
			app.Live.BroadcastEvent("cep.late_event", le)
		}
	})

	// Attach to app.Events bus
	if app.Events != nil {
		sub, err := cep.Engine.AttachBus(app.Events, "**", false)
		if err == nil {
			cep.busSub = sub
		}
	}

	// Subscribe to committed Eloquent model events (`eloquent.<table>.<stage>`)
	if app.DB != nil && app.DB.ModelEvents() != nil {
		cep.modelUnsub = app.DB.ModelEvents().Subscribe("eloquent.*", func(ctx context.Context, mev store.ModelEvent) {
			attrs := make(map[string]any, len(mev.Model)+4)
			for k, v := range mev.Model {
				attrs[k] = v
			}
			attrs["_table"] = mev.Table
			attrs["_stage"] = mev.Stage
			attrs["_model_id"] = mev.ModelID
			if mev.TenantID != "" && attrs["tenant_id"] == nil {
				attrs["tenant_id"] = mev.TenantID
			}
			cep.Engine.Ingest(ctx, event.StreamEvent{
				ID:            fmt.Sprintf("eloquent:%s:%s:%s:%d", mev.Table, mev.Stage, mev.ModelID, mev.TxID),
				Name:          fmt.Sprintf("eloquent.%s.%s", mev.Table, mev.Stage),
				Key:           mev.ModelID,
				TenantID:      mev.TenantID,
				EventTime:     mev.Timestamp,
				IngestionTime: time.Now().UTC(),
				Payload:       attrs,
			})
		})
	}

	app.CEP = cep
	app.registerCEPOperations()
	app.registerCEPHTTPRoutes()
	app.registerCEPGraphQLFields()
	return nil
}

// SetDefaultRouting updates the default materialization routing options for pipelines, patterns, and joins.
func (c *CEPEngine) SetDefaultRouting(opts CEPRoutingOptions) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.defaultRouting = opts
	c.mu.Unlock()
}

// RegisterWindowPipeline registers a tumbling, sliding, or session window pipeline on app.CEP
// and configures any associated OLAP rollups or Outbox/Live routing.
func (c *CEPEngine) RegisterWindowPipeline(spec event.WindowSpec, routing ...CEPRoutingOptions) error {
	if c == nil || c.Engine == nil {
		return errors.New("mvc: CEPEngine is not initialized")
	}
	if err := c.Engine.RegisterWindowPipeline(spec); err != nil {
		return err
	}
	c.mu.Lock()
	rt := c.defaultRouting
	if len(routing) > 0 {
		rt = mergeCEPRouting(c.defaultRouting, routing[0])
	}
	c.windowRoutings[strings.TrimSpace(spec.Name)] = rt
	c.mu.Unlock()

	if c.app != nil && c.app.Analytics != nil {
		targetTable := strings.TrimSpace(rt.AnalyticsTable)
		if targetTable == "" {
			targetTable = analytics.DefaultCEPWindowTable
		}
		for _, ruDef := range rt.Rollups {
			if strings.TrimSpace(ruDef.Table) == "" {
				ruDef.Table = targetTable
			}
			if _, err := c.app.Analytics.DefineRollup(ruDef); err != nil {
				return err
			}
		}
	}
	return nil
}

// RegisterPattern registers a temporal sequence pattern (`FOLLOWED BY` / `WITHIN`) on app.CEP.
func (c *CEPEngine) RegisterPattern(spec event.PatternSpec, routing ...CEPRoutingOptions) error {
	if c == nil || c.Engine == nil {
		return errors.New("mvc: CEPEngine is not initialized")
	}
	if err := c.Engine.RegisterPattern(spec); err != nil {
		return err
	}
	c.mu.Lock()
	rt := c.defaultRouting
	if len(routing) > 0 {
		rt = mergeCEPRouting(c.defaultRouting, routing[0])
	}
	c.patternRoutings[strings.TrimSpace(spec.Name)] = rt
	c.mu.Unlock()
	return nil
}

// RegisterPatternDSL parses a declarative temporal sequence pattern (`A -> B WITHIN 30s`) and registers it on app.CEP.
func (c *CEPEngine) RegisterPatternDSL(name, expr, keyField string, routing ...CEPRoutingOptions) (event.PatternSpec, error) {
	if c == nil || c.Engine == nil {
		return event.PatternSpec{}, errors.New("mvc: CEPEngine is not initialized")
	}
	spec, err := event.ParsePatternDSL(name, expr)
	if err != nil {
		return event.PatternSpec{}, err
	}
	if strings.TrimSpace(keyField) != "" {
		spec.KeyField = strings.TrimSpace(keyField)
	}
	if err := c.RegisterPattern(spec, routing...); err != nil {
		return event.PatternSpec{}, err
	}
	return spec, nil
}

// RegisterStreamJoin registers a stateful two-stream temporal join (`inner` or `left`) on app.CEP.
func (c *CEPEngine) RegisterStreamJoin(spec event.StreamJoinSpec, routing ...CEPRoutingOptions) error {
	if c == nil || c.Engine == nil {
		return errors.New("mvc: CEPEngine is not initialized")
	}
	if err := c.Engine.RegisterStreamJoin(spec); err != nil {
		return err
	}
	c.mu.Lock()
	rt := c.defaultRouting
	if len(routing) > 0 {
		rt = mergeCEPRouting(c.defaultRouting, routing[0])
	}
	c.joinRoutings[strings.TrimSpace(spec.Name)] = rt
	c.mu.Unlock()
	return nil
}

// Ingest processes a single event through all registered CEP windows, temporal patterns, and stream joins.
func (c *CEPEngine) Ingest(ctx context.Context, ev event.StreamEvent) error {
	if c == nil || c.Engine == nil {
		return errors.New("mvc: CEPEngine is not initialized")
	}
	if ctx != nil && ev.TenantID == "" {
		if tid, ok := store.TenantFromContext(ctx); ok && tid != "" {
			ev.TenantID = tid
		}
	}
	c.Engine.Ingest(ctx, ev)
	return nil
}

// IngestBatch processes multiple stream events sequentially.
func (c *CEPEngine) IngestBatch(ctx context.Context, events []event.StreamEvent) error {
	if c == nil || c.Engine == nil {
		return errors.New("mvc: CEPEngine is not initialized")
	}
	for _, ev := range events {
		if err := c.Ingest(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

// AdvanceWatermark advances the CEP event-time watermark and triggers ready window emissions, pattern expirations, and outer join emissions.
func (c *CEPEngine) AdvanceWatermark(watermark time.Time) ([]event.WindowEmission, []event.JoinedStreamEvent) {
	if c == nil || c.Engine == nil {
		return nil, nil
	}
	return c.Engine.AdvanceWatermark(context.Background(), watermark)
}

// FlushAll forces all active windows and outer-join buffers to emit immediately.
func (c *CEPEngine) FlushAll() ([]event.WindowEmission, []event.JoinedStreamEvent) {
	if c == nil || c.Engine == nil {
		return nil, nil
	}
	return c.Engine.FlushAll(context.Background())
}

// QueryAnalyticsWindows queries materialized CEP window emissions from app.Analytics.
func (c *CEPEngine) QueryAnalyticsWindows(pipelineName, tenantID, key string, limit int) (analytics.QueryResult, error) {
	if c == nil || c.app == nil || c.app.Analytics == nil {
		return analytics.QueryResult{}, errors.New("mvc: Analytics is not initialized")
	}
	return c.app.Analytics.QueryStreamWindows(pipelineName, tenantID, key, limit)
}

// QueryAnalyticsPatterns queries materialized CEP pattern matches from app.Analytics.
func (c *CEPEngine) QueryAnalyticsPatterns(patternName, tenantID, key string, limit int) (analytics.QueryResult, error) {
	if c == nil || c.app == nil || c.app.Analytics == nil {
		return analytics.QueryResult{}, errors.New("mvc: Analytics is not initialized")
	}
	return c.app.Analytics.QueryCEPPatterns(patternName, tenantID, key, limit)
}

// QueryAnalyticsJoins queries materialized CEP stream joins from app.Analytics.
func (c *CEPEngine) QueryAnalyticsJoins(joinName, tenantID, joinKey string, limit int) (analytics.QueryResult, error) {
	if c == nil || c.app == nil || c.app.Analytics == nil {
		return analytics.QueryResult{}, errors.New("mvc: Analytics is not initialized")
	}
	return c.app.Analytics.QueryStreamJoins(joinName, tenantID, joinKey, limit)
}

// Stats returns combined CEP engine and MVC materialization telemetry.
func (c *CEPEngine) Stats() map[string]any {
	if c == nil || c.Engine == nil {
		return map[string]any{"status": "disabled"}
	}
	st := c.Engine.Stats()
	return map[string]any{
		"events_ingested":                 st.EventsIngested,
		"windows_emitted":                 st.WindowsEmitted,
		"late_refinements":                st.LateRefinements,
		"dropped_late_events":             st.DroppedLateEvents,
		"pattern_matches":                 st.PatternMatches,
		"joined_events_emitted":           st.JoinedEventsEmitted,
		"max_observed_time":               st.MaxObservedTime,
		"current_watermark":               st.CurrentWatermark,
		"active_window_pipelines":         st.ActiveWindowPipelines,
		"active_patterns":                 st.ActivePatterns,
		"active_joins":                    st.ActiveJoins,
		"open_window_states":              st.OpenWindowStates,
		"open_pattern_states":             st.OpenPatternStates,
		"buffered_join_events":            st.BufferedJoinEvents,
		"analytics_windows_materialized":  c.analyticsWindowsMaterialized.Load(),
		"analytics_patterns_materialized": c.analyticsPatternsMaterialized.Load(),
		"analytics_joins_materialized":    c.analyticsJoinsMaterialized.Load(),
		"outbox_events_published":         c.outboxEventsPublished.Load(),
		"live_events_broadcasted":         c.liveEventsBroadcasted.Load(),
		"window_specs":                    c.Engine.WindowSpecs(),
		"pattern_specs":                   c.Engine.PatternSpecs(),
		"stream_join_specs":               c.Engine.StreamJoinSpecs(),
	}
}

func mergeCEPRouting(base, over CEPRoutingOptions) CEPRoutingOptions {
	out := base
	if over.MaterializeAnalytics != nil {
		out.MaterializeAnalytics = over.MaterializeAnalytics
	}
	if strings.TrimSpace(over.AnalyticsTable) != "" {
		out.AnalyticsTable = strings.TrimSpace(over.AnalyticsTable)
	}
	if len(over.Rollups) > 0 {
		out.Rollups = over.Rollups
	}
	if over.RouteToOutbox {
		out.RouteToOutbox = true
	}
	if strings.TrimSpace(over.OutboxTopic) != "" {
		out.OutboxTopic = strings.TrimSpace(over.OutboxTopic)
	}
	if over.BroadcastLive != nil {
		out.BroadcastLive = over.BroadcastLive
	}
	if strings.TrimSpace(over.LiveRoom) != "" {
		out.LiveRoom = strings.TrimSpace(over.LiveRoom)
	}
	return out
}

func (c *CEPEngine) handleWindowEmission(em event.WindowEmission) {
	if c == nil || c.app == nil {
		return
	}
	c.mu.RLock()
	rt, ok := c.windowRoutings[em.PipelineName]
	if !ok {
		rt = c.defaultRouting
	}
	c.mu.RUnlock()

	if c.app.Metrics != nil {
		c.app.Metrics.Counter("rawgo_cep_window_emissions_total").Inc()
		if em.IsLateRefinement {
			c.app.Metrics.Counter("rawgo_cep_window_late_refinements_total").Inc()
		}
	}

	// 1. Real-time Materialization into app.Analytics (with deterministic ID for Late-Refinement Rollup Retraction)
	if c.app.Analytics != nil && rt.shouldMaterializeAnalytics(true) {
		winID := fmt.Sprintf("%s|%s|%s|%d", em.PipelineName, em.TenantID, em.Key, em.WindowStart.UTC().UnixNano())
		rec := analytics.StreamWindowRecord{
			ID:               winID,
			TargetTable:      rt.AnalyticsTable,
			PipelineName:     em.PipelineName,
			WindowType:       string(em.WindowType),
			Key:              em.Key,
			TenantID:         em.TenantID,
			WindowStart:      em.WindowStart,
			WindowEnd:        em.WindowEnd,
			Watermark:        em.Watermark,
			EventCount:       em.EventCount,
			Revision:         em.Revision,
			IsLateRefinement: em.IsLateRefinement,
			Aggregates:       em.Aggregates,
			EmittedAt:        em.EmittedAt,
		}
		if err := c.app.Analytics.MaterializeStreamWindow(rec); err == nil {
			c.analyticsWindowsMaterialized.Add(1)
		}
	}

	// 2. Real-time Materialization into app.Outbox (Transactional Outbox + Signed Webhook Fan-Out)
	if c.app.Outbox != nil && rt.RouteToOutbox {
		topic := strings.TrimSpace(rt.OutboxTopic)
		if topic == "" {
			topic = "cep.window." + em.PipelineName
		}
		stage := "created"
		if em.IsLateRefinement {
			stage = "updated"
		}
		modelID := fmt.Sprintf("%s:%s:%d", em.PipelineName, em.Key, em.WindowStart.UTC().UnixMilli())
		payload := map[string]any{
			"id":                 em.ID,
			"pipeline_name":      em.PipelineName,
			"window_type":        em.WindowType,
			"key":                em.Key,
			"tenant_id":          em.TenantID,
			"window_start":       em.WindowStart.UTC().Format(time.RFC3339Nano),
			"window_end":         em.WindowEnd.UTC().Format(time.RFC3339Nano),
			"watermark":          em.Watermark.UTC().Format(time.RFC3339Nano),
			"event_count":        em.EventCount,
			"revision":           em.Revision,
			"is_late_refinement": em.IsLateRefinement,
			"aggregates":         em.Aggregates,
			"emitted_at":         em.EmittedAt.UTC().Format(time.RFC3339Nano),
		}
		if _, err := c.app.Outbox.PublishEvent(context.Background(), store.CDCOutboxEvent{
			Topic:          topic,
			EventName:      "cep.window.emitted",
			Table:          analytics.DefaultCEPWindowTable,
			Stage:          stage,
			ModelID:        modelID,
			TenantID:       em.TenantID,
			IdempotencyKey: fmt.Sprintf("cep:window:%s:%s:%d:rev:%d", em.PipelineName, em.Key, em.WindowStart.UTC().UnixNano(), em.Revision),
			Payload:        payload,
			CreatedAt:      em.EmittedAt,
		}); err == nil {
			c.outboxEventsPublished.Add(1)
		}
	}

	// 3. Real-time Broadcast over /ws/live and Realtime SSE
	if rt.shouldBroadcastLive(true) {
		room := strings.TrimSpace(rt.LiveRoom)
		if room == "" {
			room = "cep:windows"
		}
		if c.app.Live != nil {
			c.app.Live.BroadcastEvent("cep.window.emitted", em)
			c.app.Live.BroadcastEvent("cep.window."+em.PipelineName, em)
			c.app.Live.BroadcastRoom(room, "event", map[string]any{
				"event":   "cep.window.emitted",
				"payload": em,
			})
			c.liveEventsBroadcasted.Add(1)
		}
		if c.app.Realtime != nil {
			_, _ = c.app.PublishLiveEnvelope(context.Background(), room, "cep.window.emitted", em.PipelineName, em)
		}
	}
}

func (c *CEPEngine) handlePatternMatch(pm event.PatternMatch) {
	if c == nil || c.app == nil {
		return
	}
	c.mu.RLock()
	rt, ok := c.patternRoutings[pm.PatternName]
	if !ok {
		rt = c.defaultRouting
	}
	c.mu.RUnlock()

	if c.app.Metrics != nil {
		c.app.Metrics.Counter("rawgo_cep_pattern_matches_total").Inc()
	}

	// Extract merged attributes & stage summary from matched events
	stageNames := make([]string, 0, len(pm.MatchedEvents))
	mergedAttrs := make(map[string]any)
	for _, ev := range pm.MatchedEvents {
		stageNames = append(stageNames, ev.Name)
		for k, v := range ev.Payload {
			mergedAttrs[k] = v
		}
	}
	spanMs := float64(pm.SpanDuration.Microseconds()) / 1000.0

	// 1. Real-time Materialization into app.Analytics
	if c.app.Analytics != nil && rt.shouldMaterializeAnalytics(true) {
		rec := analytics.CEPPatternRecord{
			ID:             pm.ID,
			TargetTable:    rt.AnalyticsTable,
			PatternName:    pm.PatternName,
			Key:            pm.Key,
			TenantID:       pm.TenantID,
			EventCount:     len(pm.MatchedEvents),
			FirstEventTime: pm.FirstEventTime,
			LastEventTime:  pm.LastEventTime,
			SpanMs:         spanMs,
			MatchedAt:      pm.MatchedAt,
			StageSummary:   strings.Join(stageNames, "->"),
			Attributes:     mergedAttrs,
		}
		if err := c.app.Analytics.MaterializeCEPPattern(rec); err == nil {
			c.analyticsPatternsMaterialized.Add(1)
		}
	}

	// 2. Real-time Materialization into app.Outbox
	if c.app.Outbox != nil && rt.RouteToOutbox {
		topic := strings.TrimSpace(rt.OutboxTopic)
		if topic == "" {
			topic = "cep.pattern." + pm.PatternName
		}
		payload := map[string]any{
			"id":               pm.ID,
			"pattern_name":     pm.PatternName,
			"key":              pm.Key,
			"tenant_id":        pm.TenantID,
			"event_count":      len(pm.MatchedEvents),
			"first_event_time": pm.FirstEventTime.UTC().Format(time.RFC3339Nano),
			"last_event_time":  pm.LastEventTime.UTC().Format(time.RFC3339Nano),
			"span_ms":          spanMs,
			"stage_summary":    strings.Join(stageNames, "->"),
			"matched_events":   pm.MatchedEvents,
			"attributes":       mergedAttrs,
			"matched_at":       pm.MatchedAt.UTC().Format(time.RFC3339Nano),
		}
		if _, err := c.app.Outbox.PublishEvent(context.Background(), store.CDCOutboxEvent{
			Topic:          topic,
			EventName:      "cep.pattern.matched",
			Table:          analytics.DefaultCEPPatternTable,
			Stage:          "created",
			ModelID:        pm.ID,
			TenantID:       pm.TenantID,
			IdempotencyKey: "cep:pattern:" + pm.ID,
			Payload:        payload,
			CreatedAt:      pm.MatchedAt,
		}); err == nil {
			c.outboxEventsPublished.Add(1)
		}
	}

	// 3. Real-time Broadcast over /ws/live and Realtime SSE
	if rt.shouldBroadcastLive(true) {
		room := strings.TrimSpace(rt.LiveRoom)
		if room == "" {
			room = "cep:patterns"
		}
		if c.app.Live != nil {
			c.app.Live.BroadcastEvent("cep.pattern.matched", pm)
			c.app.Live.BroadcastEvent("cep.pattern."+pm.PatternName, pm)
			c.app.Live.BroadcastRoom(room, "event", map[string]any{
				"event":   "cep.pattern.matched",
				"payload": pm,
			})
			c.liveEventsBroadcasted.Add(1)
		}
		if c.app.Realtime != nil {
			_, _ = c.app.PublishLiveEnvelope(context.Background(), room, "cep.pattern.matched", pm.PatternName, pm)
		}
	}
}

func (c *CEPEngine) handleStreamJoin(je event.JoinedStreamEvent) {
	if c == nil || c.app == nil {
		return
	}
	c.mu.RLock()
	rt, ok := c.joinRoutings[je.JoinName]
	if !ok {
		rt = c.defaultRouting
	}
	c.mu.RUnlock()

	if c.app.Metrics != nil {
		c.app.Metrics.Counter("rawgo_cep_stream_joins_total").Inc()
	}

	var rightID string
	if je.Right != nil {
		rightID = je.Right.ID
	}
	deltaMs := float64(je.TimeDelta.Microseconds()) / 1000.0

	// 1. Real-time Materialization into app.Analytics
	if c.app.Analytics != nil && rt.shouldMaterializeAnalytics(true) {
		rec := analytics.StreamJoinRecord{
			ID:            je.ID,
			TargetTable:   rt.AnalyticsTable,
			JoinName:      je.JoinName,
			JoinType:      string(je.JoinType),
			Key:           je.Key,
			TenantID:      je.TenantID,
			LeftEventID:   je.Left.ID,
			RightEventID:  rightID,
			UnmatchedLeft: je.UnmatchedLeft,
			EventTime:     je.EventTime,
			TimeDeltaMs:   deltaMs,
			Projected:     je.Projected,
			EmittedAt:     je.EmittedAt,
		}
		if err := c.app.Analytics.MaterializeStreamJoin(rec); err == nil {
			c.analyticsJoinsMaterialized.Add(1)
		}
	}

	// 2. Real-time Materialization into app.Outbox
	if c.app.Outbox != nil && rt.RouteToOutbox {
		topic := strings.TrimSpace(rt.OutboxTopic)
		if topic == "" {
			topic = "cep.join." + je.JoinName
		}
		payload := map[string]any{
			"id":             je.ID,
			"join_name":      je.JoinName,
			"join_type":      je.JoinType,
			"key":            je.Key,
			"tenant_id":      je.TenantID,
			"left":           je.Left,
			"right":          je.Right,
			"time_delta_ms":  deltaMs,
			"unmatched_left": je.UnmatchedLeft,
			"projected":      je.Projected,
			"emitted_at":     je.EmittedAt.UTC().Format(time.RFC3339Nano),
		}
		if _, err := c.app.Outbox.PublishEvent(context.Background(), store.CDCOutboxEvent{
			Topic:          topic,
			EventName:      "cep.join.emitted",
			Table:          analytics.DefaultCEPJoinTable,
			Stage:          "created",
			ModelID:        je.ID,
			TenantID:       je.TenantID,
			IdempotencyKey: "cep:join:" + je.ID,
			Payload:        payload,
			CreatedAt:      je.EmittedAt,
		}); err == nil {
			c.outboxEventsPublished.Add(1)
		}
	}

	// 3. Real-time Broadcast over /ws/live and Realtime SSE
	if rt.shouldBroadcastLive(true) {
		room := strings.TrimSpace(rt.LiveRoom)
		if room == "" {
			room = "cep:joins"
		}
		if c.app.Live != nil {
			c.app.Live.BroadcastEvent("cep.join.emitted", je)
			c.app.Live.BroadcastEvent("cep.join."+je.JoinName, je)
			c.app.Live.BroadcastRoom(room, "event", map[string]any{
				"event":   "cep.join.emitted",
				"payload": je,
			})
			c.liveEventsBroadcasted.Add(1)
		}
		if c.app.Realtime != nil {
			_, _ = c.app.PublishLiveEnvelope(context.Background(), room, "cep.join.emitted", je.JoinName, je)
		}
	}
}

// =============================================================================
// Request / Response Payloads for HTTP, WebSocket, TCP, UDP, and Operations
// =============================================================================

type cepWindowAggInput struct {
	Name  string            `json:"name,omitempty"`
	Alias string            `json:"alias,omitempty"`
	Func  event.WindowAggOp `json:"func"`
	Field string            `json:"field,omitempty"`
}

type cepWindowDefineRequest struct {
	Name              string                       `json:"name"`
	Topic             string                       `json:"topic,omitempty"`
	TopicPattern      string                       `json:"topic_pattern,omitempty"`
	Type              event.WindowType             `json:"type"`
	SizeMs            int64                        `json:"size_ms,omitempty"`
	SlideMs           int64                        `json:"slide_ms,omitempty"`
	GapMs             int64                        `json:"gap_ms,omitempty"`
	Size              string                       `json:"size,omitempty"`
	Slide             string                       `json:"slide,omitempty"`
	Gap               string                       `json:"gap,omitempty"`
	KeyBy             string                       `json:"key_by,omitempty"`
	KeyField          string                       `json:"key_field,omitempty"`
	MaxOutOfOrderMs   int64                        `json:"max_out_of_order_ms,omitempty"`
	AllowedLatenessMs int64                        `json:"allowed_lateness_ms,omitempty"`
	MaxOutOfOrder     string                       `json:"max_out_of_order,omitempty"`
	AllowedLateness   string                       `json:"allowed_lateness,omitempty"`
	Aggregations      []cepWindowAggInput          `json:"aggregations,omitempty"`
	Routing           *CEPRoutingOptions           `json:"routing,omitempty"`
	Rollups           []analytics.RollupDefinition `json:"rollups,omitempty"`
}

func (r cepWindowDefineRequest) toSpec() (event.WindowSpec, CEPRoutingOptions) {
	size := time.Duration(r.SizeMs) * time.Millisecond
	if r.Size != "" {
		if d, err := time.ParseDuration(r.Size); err == nil {
			size = d
		}
	}
	slide := time.Duration(r.SlideMs) * time.Millisecond
	if r.Slide != "" {
		if d, err := time.ParseDuration(r.Slide); err == nil {
			slide = d
		}
	}
	gap := time.Duration(r.GapMs) * time.Millisecond
	if r.Gap != "" {
		if d, err := time.ParseDuration(r.Gap); err == nil {
			gap = d
		}
	}
	maxOOO := time.Duration(r.MaxOutOfOrderMs) * time.Millisecond
	if r.MaxOutOfOrder != "" {
		if d, err := time.ParseDuration(r.MaxOutOfOrder); err == nil {
			maxOOO = d
		}
	}
	lateness := time.Duration(r.AllowedLatenessMs) * time.Millisecond
	if r.AllowedLateness != "" {
		if d, err := time.ParseDuration(r.AllowedLateness); err == nil {
			lateness = d
		}
	}
	topicPat := strings.TrimSpace(r.TopicPattern)
	if topicPat == "" {
		topicPat = strings.TrimSpace(r.Topic)
	}
	keyField := strings.TrimSpace(r.KeyField)
	if keyField == "" {
		keyField = strings.TrimSpace(r.KeyBy)
	}
	aggs := make([]event.WindowAggregation, 0, len(r.Aggregations))
	for _, a := range r.Aggregations {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = strings.TrimSpace(a.Alias)
		}
		field := strings.TrimSpace(a.Field)
		if field == "*" {
			field = ""
		}
		aggs = append(aggs, event.WindowAggregation{
			Name:  name,
			Func:  a.Func,
			Field: field,
		})
	}
	spec := event.WindowSpec{
		Name:         r.Name,
		TopicPattern: topicPat,
		Type:         r.Type,
		Size:         size,
		Slide:        slide,
		Gap:          gap,
		KeyField:     keyField,
		Aggregations: aggs,
		Watermark: event.WatermarkPolicy{
			MaxOutOfOrderness: maxOOO,
			AllowedLateness:   lateness,
		},
	}
	var rt CEPRoutingOptions
	if r.Routing != nil {
		rt = *r.Routing
	}
	if len(r.Rollups) > 0 && len(rt.Rollups) == 0 {
		rt.Rollups = r.Rollups
	}
	return spec, rt
}

type cepPatternDefineRequest struct {
	Name       string               `json:"name"`
	DSL        string               `json:"dsl,omitempty"`
	KeyBy      string               `json:"key_by,omitempty"`
	KeyField   string               `json:"key_field,omitempty"`
	WithinMs   int64                `json:"within_ms,omitempty"`
	Within     string               `json:"within,omitempty"`
	Contiguity event.ContiguityMode `json:"contiguity,omitempty"`
	Stages     []event.PatternStage `json:"stages,omitempty"`
	Routing    *CEPRoutingOptions   `json:"routing,omitempty"`
}

func (r cepPatternDefineRequest) toSpec() (event.PatternSpec, CEPRoutingOptions, error) {
	var rt CEPRoutingOptions
	if r.Routing != nil {
		rt = *r.Routing
	}
	kf := strings.TrimSpace(r.KeyField)
	if kf == "" {
		kf = strings.TrimSpace(r.KeyBy)
	}
	if strings.TrimSpace(r.DSL) != "" {
		spec, err := event.ParsePatternDSL(r.Name, r.DSL)
		if err != nil {
			return event.PatternSpec{}, rt, err
		}
		if kf != "" {
			spec.KeyField = kf
		}
		return spec, rt, nil
	}
	within := time.Duration(r.WithinMs) * time.Millisecond
	if r.Within != "" {
		if d, err := time.ParseDuration(r.Within); err == nil {
			within = d
		}
	}
	return event.PatternSpec{
		Name:       r.Name,
		KeyField:   kf,
		Within:     within,
		Contiguity: r.Contiguity,
		Stages:     r.Stages,
	}, rt, nil
}

type cepJoinDefineRequest struct {
	Name          string             `json:"name"`
	LeftTopic     string             `json:"left_topic"`
	RightTopic    string             `json:"right_topic"`
	LeftKey       string             `json:"left_key,omitempty"`
	RightKey      string             `json:"right_key,omitempty"`
	LeftKeyField  string             `json:"left_key_field,omitempty"`
	RightKeyField string             `json:"right_key_field,omitempty"`
	Type          event.JoinType     `json:"type,omitempty"`
	JoinType      event.JoinType     `json:"join_type,omitempty"`
	WithinMs      int64              `json:"within_ms,omitempty"`
	Within        string             `json:"within,omitempty"`
	Routing       *CEPRoutingOptions `json:"routing,omitempty"`
}

func (r cepJoinDefineRequest) toSpec() (event.StreamJoinSpec, CEPRoutingOptions) {
	within := time.Duration(r.WithinMs) * time.Millisecond
	if r.Within != "" {
		if d, err := time.ParseDuration(r.Within); err == nil {
			within = d
		}
	}
	var rt CEPRoutingOptions
	if r.Routing != nil {
		rt = *r.Routing
	}
	lk := strings.TrimSpace(r.LeftKeyField)
	if lk == "" {
		lk = strings.TrimSpace(r.LeftKey)
	}
	rk := strings.TrimSpace(r.RightKeyField)
	if rk == "" {
		rk = strings.TrimSpace(r.RightKey)
	}
	jt := r.JoinType
	if jt == "" {
		jt = r.Type
	}
	return event.StreamJoinSpec{
		Name:          r.Name,
		LeftTopic:     r.LeftTopic,
		RightTopic:    r.RightTopic,
		LeftKeyField:  lk,
		RightKeyField: rk,
		JoinType:      jt,
		Within:        within,
	}, rt
}

type cepIngestRequest struct {
	Event            *event.StreamEvent  `json:"event,omitempty"`
	Events           []event.StreamEvent `json:"events,omitempty"`
	ID               string              `json:"id,omitempty"`
	Name             string              `json:"name,omitempty"`
	Topic            string              `json:"topic,omitempty"`
	Key              string              `json:"key,omitempty"`
	TenantID         string              `json:"tenant_id,omitempty"`
	EventTime        string              `json:"event_time,omitempty"`
	Payload          map[string]any      `json:"payload,omitempty"`
	Attributes       map[string]any      `json:"attributes,omitempty"`
	AdvanceWatermark string              `json:"advance_watermark,omitempty"`
	Flush            bool                `json:"flush,omitempty"`
}

func (c *CEPEngine) executeIngestRequest(ctx context.Context, req cepIngestRequest) (map[string]any, error) {
	ingested := 0
	if req.Event != nil {
		if err := c.Ingest(ctx, *req.Event); err != nil {
			return nil, err
		}
		ingested++
	}
	if len(req.Events) > 0 {
		if err := c.IngestBatch(ctx, req.Events); err != nil {
			return nil, err
		}
		ingested += len(req.Events)
	}
	topic := strings.TrimSpace(req.Name)
	if topic == "" {
		topic = strings.TrimSpace(req.Topic)
	}
	if req.Event == nil && len(req.Events) == 0 && topic != "" {
		var evTime time.Time
		if strings.TrimSpace(req.EventTime) != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.EventTime)); err == nil {
				evTime = parsed
			} else if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.EventTime)); err == nil {
				evTime = parsed
			}
		}
		payload := req.Payload
		if len(payload) == 0 {
			payload = req.Attributes
		}
		if err := c.Ingest(ctx, event.StreamEvent{
			ID:        req.ID,
			Name:      topic,
			Key:       req.Key,
			TenantID:  req.TenantID,
			EventTime: evTime,
			Payload:   payload,
		}); err != nil {
			return nil, err
		}
		ingested++
	}
	if strings.TrimSpace(req.AdvanceWatermark) != "" {
		if wm, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.AdvanceWatermark)); err == nil {
			c.AdvanceWatermark(wm)
		} else if wm, err := time.Parse(time.RFC3339, strings.TrimSpace(req.AdvanceWatermark)); err == nil {
			c.AdvanceWatermark(wm)
		}
	}
	if req.Flush {
		c.FlushAll()
	}
	return map[string]any{
		"ingested": ingested,
		"stats":    c.Stats(),
	}, nil
}

type cepEmissionsQuery struct {
	Pipeline string `json:"pipeline,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
	Join     string `json:"join,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
	Key      string `json:"key,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

func (c *CEPEngine) buildEmissionsResponse(q cepEmissionsQuery) map[string]any {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	allWins := c.Engine.RecentWindowEmissions()
	winEmissions := make([]event.WindowEmission, 0, len(allWins))
	for _, w := range allWins {
		if q.Pipeline != "" && w.PipelineName != q.Pipeline {
			continue
		}
		if q.TenantID != "" && w.TenantID != q.TenantID {
			continue
		}
		if q.Key != "" && w.Key != q.Key {
			continue
		}
		winEmissions = append(winEmissions, w)
	}
	if len(winEmissions) > limit {
		winEmissions = winEmissions[len(winEmissions)-limit:]
	}

	allPats := c.Engine.RecentPatternMatches()
	patMatches := make([]event.PatternMatch, 0, len(allPats))
	for _, p := range allPats {
		if q.Pattern != "" && p.PatternName != q.Pattern {
			continue
		}
		if q.TenantID != "" && p.TenantID != q.TenantID {
			continue
		}
		if q.Key != "" && p.Key != q.Key {
			continue
		}
		patMatches = append(patMatches, p)
	}
	if len(patMatches) > limit {
		patMatches = patMatches[len(patMatches)-limit:]
	}

	allJoins := c.Engine.RecentJoinedEvents()
	joinEvents := make([]event.JoinedStreamEvent, 0, len(allJoins))
	for _, j := range allJoins {
		if q.Join != "" && j.JoinName != q.Join {
			continue
		}
		if q.TenantID != "" && j.TenantID != q.TenantID {
			continue
		}
		if q.Key != "" && j.Key != q.Key {
			continue
		}
		joinEvents = append(joinEvents, j)
	}
	if len(joinEvents) > limit {
		joinEvents = joinEvents[len(joinEvents)-limit:]
	}

	lateEvents := c.Engine.RecentLateEvents()
	if len(lateEvents) > limit {
		lateEvents = lateEvents[len(lateEvents)-limit:]
	}

	var analyticsWindows []map[string]any
	var analyticsPatterns []map[string]any
	var analyticsJoins []map[string]any
	if c.app != nil && c.app.Analytics != nil {
		if res, err := c.QueryAnalyticsWindows(q.Pipeline, q.TenantID, q.Key, limit); err == nil {
			analyticsWindows = res.Rows
		}
		if res, err := c.QueryAnalyticsPatterns(q.Pattern, q.TenantID, q.Key, limit); err == nil {
			analyticsPatterns = res.Rows
		}
		if res, err := c.QueryAnalyticsJoins(q.Join, q.TenantID, q.Key, limit); err == nil {
			analyticsJoins = res.Rows
		}
	}
	return map[string]any{
		"window_emissions":   winEmissions,
		"pattern_matches":    patMatches,
		"stream_joins":       joinEvents,
		"late_events":        lateEvents,
		"analytics_windows":  analyticsWindows,
		"analytics_patterns": analyticsPatterns,
		"analytics_joins":    analyticsJoins,
		"stats":              c.Stats(),
	}
}

// =============================================================================
// MVC Operations, HTTP Routes, Multiprotocol Unified Routes & GraphQL
// =============================================================================

func (app *App) registerCEPOperations() {
	if app == nil || app.CEP == nil {
		return
	}
	app.RegisterOperation("cep.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.CEP.Stats(), nil
	})
	app.RegisterOperation("cep.window.define", func(_ context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := json.Marshal(input)
		var req cepWindowDefineRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		spec, rt := req.toSpec()
		if err := a.CEP.RegisterWindowPipeline(spec, rt); err != nil {
			return nil, err
		}
		return map[string]any{"registered": true, "pipeline": spec.Name}, nil
	})
	app.RegisterOperation("cep.pattern.define", func(_ context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := json.Marshal(input)
		var req cepPatternDefineRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		spec, rt, err := req.toSpec()
		if err != nil {
			return nil, err
		}
		if err := a.CEP.RegisterPattern(spec, rt); err != nil {
			return nil, err
		}
		return map[string]any{"registered": true, "pattern": spec.Name}, nil
	})
	app.RegisterOperation("cep.join.define", func(_ context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := json.Marshal(input)
		var req cepJoinDefineRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		spec, rt := req.toSpec()
		if err := a.CEP.RegisterStreamJoin(spec, rt); err != nil {
			return nil, err
		}
		return map[string]any{"registered": true, "join": spec.Name}, nil
	})
	app.RegisterOperation("cep.ingest", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := json.Marshal(input)
		var req cepIngestRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return a.CEP.executeIngestRequest(ctx, req)
	})
	app.RegisterOperation("cep.emissions", func(_ context.Context, a *App, input map[string]any) (any, error) {
		raw, _ := json.Marshal(input)
		var q cepEmissionsQuery
		_ = json.Unmarshal(raw, &q)
		return a.CEP.buildEmissionsResponse(q), nil
	})
}

func (app *App) registerCEPHTTPRoutes() {
	if app == nil || app.Router == nil {
		return
	}
	registerPrefix := func(prefix string) {
		app.Router.Get(prefix+"/stats", func(w http.ResponseWriter, _ *http.Request) {
			_ = rawhttp.JSON(w, http.StatusOK, app.CEP.Stats())
		}).Name(prefix + ".stats")

		app.Router.Post(prefix+"/windows", func(w http.ResponseWriter, r *http.Request) {
			var req cepWindowDefineRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			spec, rt := req.toSpec()
			if err := app.CEP.RegisterWindowPipeline(spec, rt); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"registered": true,
				"pipeline":   spec.Name,
				"type":       spec.Type,
			})
		}).Name(prefix + ".windows.define")

		app.Router.Post(prefix+"/patterns", func(w http.ResponseWriter, r *http.Request) {
			var req cepPatternDefineRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			spec, rt, err := req.toSpec()
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			if err := app.CEP.RegisterPattern(spec, rt); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"registered": true,
				"pattern":    spec.Name,
				"stages":     len(spec.Stages),
			})
		}).Name(prefix + ".patterns.define")

		app.Router.Post(prefix+"/joins", func(w http.ResponseWriter, r *http.Request) {
			var req cepJoinDefineRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			spec, rt := req.toSpec()
			if err := app.CEP.RegisterStreamJoin(spec, rt); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"registered": true,
				"join":       spec.Name,
				"type":       spec.JoinType,
			})
		}).Name(prefix + ".joins.define")

		app.Router.Post(prefix+"/ingest", func(w http.ResponseWriter, r *http.Request) {
			var req cepIngestRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			res, err := app.CEP.executeIngestRequest(r.Context(), req)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, res)
		}).Name(prefix + ".ingest")

		app.Router.Post(prefix+"/watermark", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Watermark string `json:"watermark"`
				Flush     bool   `json:"flush"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			if strings.TrimSpace(req.Watermark) != "" {
				wm, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.Watermark))
				if err != nil {
					wm, err = time.Parse(time.RFC3339, strings.TrimSpace(req.Watermark))
				}
				if err != nil {
					_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
					return
				}
				app.CEP.AdvanceWatermark(wm)
			}
			if req.Flush {
				app.CEP.FlushAll()
			}
			_ = rawhttp.JSON(w, http.StatusOK, app.CEP.Stats())
		}).Name(prefix + ".watermark")

		app.Router.Get(prefix+"/emissions", func(w http.ResponseWriter, r *http.Request) {
			qv := r.URL.Query()
			limit, _ := strconv.Atoi(qv.Get("limit"))
			res := app.CEP.buildEmissionsResponse(cepEmissionsQuery{
				Pipeline: qv.Get("pipeline"),
				Pattern:  qv.Get("pattern"),
				Join:     qv.Get("join"),
				TenantID: qv.Get("tenant_id"),
				Key:      qv.Get("key"),
				Limit:    limit,
			})
			_ = rawhttp.JSON(w, http.StatusOK, res)
		}).Name(prefix + ".emissions")
	}

	registerPrefix("/_rawgo/cep")
	registerPrefix("/api/cep")
}

func (app *App) configureCEPUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil {
		return
	}

	// WebSocket routes
	srv.WS().On("cep.stats", func(c *rawunified.WSContext) error {
		return c.Reply(200, app.CEP.Stats())
	})
	srv.WS().On("cep.window.define", func(c *rawunified.WSContext) error {
		var req cepWindowDefineRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		spec, rt := req.toSpec()
		if err := app.CEP.RegisterWindowPipeline(spec, rt); err != nil {
			return c.ReplyError(400, "CEP_WINDOW_DEFINE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"registered": true, "pipeline": spec.Name})
	})
	srv.WS().On("cep.pattern.define", func(c *rawunified.WSContext) error {
		var req cepPatternDefineRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		spec, rt, err := req.toSpec()
		if err != nil {
			return c.ReplyError(400, "CEP_PATTERN_PARSE_FAILED", err.Error())
		}
		if err := app.CEP.RegisterPattern(spec, rt); err != nil {
			return c.ReplyError(400, "CEP_PATTERN_DEFINE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"registered": true, "pattern": spec.Name})
	})
	srv.WS().On("cep.join.define", func(c *rawunified.WSContext) error {
		var req cepJoinDefineRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		spec, rt := req.toSpec()
		if err := app.CEP.RegisterStreamJoin(spec, rt); err != nil {
			return c.ReplyError(400, "CEP_JOIN_DEFINE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"registered": true, "join": spec.Name})
	})
	srv.WS().On("cep.ingest", func(c *rawunified.WSContext) error {
		var req cepIngestRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		res, err := app.CEP.executeIngestRequest(c.Context(), req)
		if err != nil {
			return c.ReplyError(400, "CEP_INGEST_FAILED", err.Error())
		}
		return c.Reply(200, res)
	})
	srv.WS().On("cep.watermark", func(c *rawunified.WSContext) error {
		var req struct {
			Watermark string `json:"watermark"`
			Flush     bool   `json:"flush"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if strings.TrimSpace(req.Watermark) != "" {
			if wm, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.Watermark)); err == nil {
				app.CEP.AdvanceWatermark(wm)
			}
		}
		if req.Flush {
			app.CEP.FlushAll()
		}
		return c.Reply(200, app.CEP.Stats())
	})
	srv.WS().On("cep.emissions", func(c *rawunified.WSContext) error {
		var q cepEmissionsQuery
		_ = c.Bind(&q)
		return c.Reply(200, app.CEP.buildEmissionsResponse(q))
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("CEP.STATS", func(c *rawunified.TCPContext) error {
		return c.ReplyJSON(200, app.CEP.Stats())
	})
	srv.TCP().Route("CEP.WINDOW.DEFINE", func(c *rawunified.TCPContext) error {
		var req cepWindowDefineRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		spec, rt := req.toSpec()
		if err := app.CEP.RegisterWindowPipeline(spec, rt); err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"registered": true, "pipeline": spec.Name})
	})
	srv.TCP().Route("CEP.PATTERN.DEFINE", func(c *rawunified.TCPContext) error {
		var req cepPatternDefineRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		spec, rt, err := req.toSpec()
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		if err := app.CEP.RegisterPattern(spec, rt); err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"registered": true, "pattern": spec.Name})
	})
	srv.TCP().Route("CEP.JOIN.DEFINE", func(c *rawunified.TCPContext) error {
		var req cepJoinDefineRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		spec, rt := req.toSpec()
		if err := app.CEP.RegisterStreamJoin(spec, rt); err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"registered": true, "join": spec.Name})
	})
	srv.TCP().Route("CEP.INGEST", func(c *rawunified.TCPContext) error {
		var req cepIngestRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res, err := app.CEP.executeIngestRequest(c.Context(), req)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, res)
	})
	srv.TCP().Route("CEP.WATERMARK", func(c *rawunified.TCPContext) error {
		var req struct {
			Watermark string `json:"watermark"`
			Flush     bool   `json:"flush"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if strings.TrimSpace(req.Watermark) != "" {
			if wm, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.Watermark)); err == nil {
				app.CEP.AdvanceWatermark(wm)
			}
		}
		if req.Flush {
			app.CEP.FlushAll()
		}
		return c.ReplyJSON(200, app.CEP.Stats())
	})
	srv.TCP().Route("CEP.EMISSIONS", func(c *rawunified.TCPContext) error {
		var q cepEmissionsQuery
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&q)
		}
		return c.ReplyJSON(200, app.CEP.buildEmissionsResponse(q))
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("CEP.STATS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		return c.ReplyJSON(rawunified.UDPStatusOK, app.CEP.Stats())
	})
	srv.UDP().Route("CEP.INGEST", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var req cepIngestRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		res, err := app.CEP.executeIngestRequest(c.Context(), req)
		if err != nil {
			return c.ReplyError(rawunified.UDPErrCodeBadRequest, err.Error())
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, res)
	})
	srv.UDP().Route("CEP.EMISSIONS", func(c *rawunified.UDPContext) error {
		c.MarkPeerVerified()
		var q cepEmissionsQuery
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&q)
		}
		return c.ReplyJSON(rawunified.UDPStatusOK, app.CEP.buildEmissionsResponse(q))
	})
}

func (app *App) registerCEPGraphQLFields() {
	if app == nil || app.GraphQL == nil || app.GraphQL.Schema == nil {
		return
	}
	if qt := app.GraphQL.Schema.QueryType(); qt != nil {
		qt.AddField("cepStats", &graphql.FieldDefinition{
			Name:        "cepStats",
			Type:        graphql.GraphQLJSON,
			Description: "Returns Complex Event Processing (CEP) & Streaming Windowed Pipeline Engine statistics",
			Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
				return app.CEP.Stats(), nil
			},
		})
		qt.AddField("cepEmissions", &graphql.FieldDefinition{
			Name:        "cepEmissions",
			Type:        graphql.GraphQLJSON,
			Description: "Queries recent CEP window emissions, temporal pattern matches, stream joins, and materialized analytics rows",
			Args: graphql.ArgumentConfigMap{
				"pipeline":  {Type: graphql.GraphQLString},
				"pattern":   {Type: graphql.GraphQLString},
				"join":      {Type: graphql.GraphQLString},
				"tenant_id": {Type: graphql.GraphQLString},
				"key":       {Type: graphql.GraphQLString},
				"limit":     {Type: graphql.GraphQLInt},
			},
			Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				q := cepEmissionsQuery{}
				if v, ok := p.Args["pipeline"].(string); ok {
					q.Pipeline = v
				}
				if v, ok := p.Args["pattern"].(string); ok {
					q.Pattern = v
				}
				if v, ok := p.Args["join"].(string); ok {
					q.Join = v
				}
				if v, ok := p.Args["tenant_id"].(string); ok {
					q.TenantID = v
				}
				if v, ok := p.Args["key"].(string); ok {
					q.Key = v
				}
				if v, ok := p.Args["limit"].(int); ok {
					q.Limit = v
				}
				return app.CEP.buildEmissionsResponse(q), nil
			},
		})
	}
	if mt := app.GraphQL.Schema.MutationType(); mt != nil {
		mt.AddField("cepIngest", &graphql.FieldDefinition{
			Name:        "cepIngest",
			Type:        graphql.GraphQLJSON,
			Description: "Ingests an event into the CEP engine and optionally advances the watermark",
			Args: graphql.ArgumentConfigMap{
				"topic":             {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"key":               {Type: graphql.GraphQLString},
				"tenant_id":         {Type: graphql.GraphQLString},
				"event_time":        {Type: graphql.GraphQLString},
				"attributes":        {Type: graphql.GraphQLJSON},
				"advance_watermark": {Type: graphql.GraphQLString},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				req := cepIngestRequest{}
				req.Topic, _ = p.Args["topic"].(string)
				req.Key, _ = p.Args["key"].(string)
				req.TenantID, _ = p.Args["tenant_id"].(string)
				req.EventTime, _ = p.Args["event_time"].(string)
				req.AdvanceWatermark, _ = p.Args["advance_watermark"].(string)
				if attrs, ok := p.Args["attributes"].(map[string]any); ok {
					req.Attributes = attrs
				}
				return app.CEP.executeIngestRequest(ctx, req)
			},
		})
	}
}
