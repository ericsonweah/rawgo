package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

var (
	// ErrInspectorUnauthenticated indicates an Inspector request lacked verified authentication.
	ErrInspectorUnauthenticated = errors.New("mvc: inspector authentication required")
	// ErrInspectorForbidden indicates an authenticated caller lacked administrative Inspector authority.
	ErrInspectorForbidden = errors.New("mvc: inspector administrator permission required")
)

func (app *App) verifyInspectorAdmin(ctx context.Context, rawToken string) error {
	if app == nil {
		return ErrInspectorUnauthenticated
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tok := strings.TrimSpace(rawToken)
	if strings.HasPrefix(strings.ToLower(tok), "bearer ") {
		tok = strings.TrimSpace(tok[7:])
	}
	if tok != "" {
		var resolvedUID string
		if strings.Count(tok, ".") == 2 && app.JWTService != nil {
			if vt, err := app.JWTService.VerifyAccessToken(ctx, tok); err == nil {
				resolvedUID = strings.TrimSpace(vt.Registered.Subject)
			}
		}
		if resolvedUID == "" && app.TokenSigner != nil {
			if claims, err := app.TokenSigner.Verify(tok); err == nil {
				resolvedUID = strings.TrimSpace(claims.Subject)
			}
		}
		if resolvedUID != "" && app.principalResolver != nil {
			if p, err := app.principalResolver(ctx, resolvedUID); err == nil && p != nil {
				ctx = security.WithPrincipal(ctx, p)
			}
		}
	}

	uid, tenantID, roles, isAdmin := app.extractRealtimeIdentity(ctx)
	if uid == "" {
		return ErrInspectorUnauthenticated
	}
	if isAdmin {
		return nil
	}
	if app.Access != nil {
		dec := app.evaluateAccess(ctx,
			access.Subject{ID: uid, TenantID: tenantID, Roles: roles},
			"inspector.admin",
			access.Resource{Type: "system_admin", ID: "inspector", TenantID: tenantID},
		)
		if dec.Allowed {
			return nil
		}
	}
	return ErrInspectorForbidden
}

func (app *App) requireInspectorHTTPAdmin(w http.ResponseWriter, r *http.Request) bool {
	err := app.verifyInspectorAdmin(r.Context(), r.Header.Get("Authorization"))
	if err == nil {
		return true
	}
	status := http.StatusUnauthorized
	code := "UNAUTHENTICATED"
	title := "Unauthorized"
	detail := "authentication required for Inspector diagnostic endpoint"
	if errors.Is(err, ErrInspectorForbidden) {
		status = http.StatusForbidden
		code = "FORBIDDEN"
		title = "Forbidden"
		detail = "administrator permission required for Inspector diagnostic endpoint"
	}
	_ = writeMVCProblem(w, r, mvcProblem{
		Status: status,
		Code:   code,
		Title:  title,
		Detail: detail,
	})
	return false
}

func hasPrefixFoldASCII(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func isInternalInspectorRoute(routeOrPath string) bool {
	s := trimSpaceFastMVC(routeOrPath)
	return hasPrefixFoldASCII(s, "/_rawgo/inspector") ||
		hasPrefixFoldASCII(s, "/api/inspector") ||
		hasPrefixFoldASCII(s, "inspector.") ||
		hasPrefixFoldASCII(s, "inspector:")
}

func formatInspectorAttrValue(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case bool:
		if val {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

func (app *App) hasActiveInspectorTraceListeners(hub *observe.InspectorHub) bool {
	if hub != nil && hub.SubscriberCount() > 1 {
		return true
	}
	if app.Live != nil && app.Live.Stats().ActiveSessions > 0 {
		return true
	}
	if app.Realtime != nil && app.Realtime.Stats().ActiveClients > 0 {
		return true
	}
	if app.CEP != nil && app.CEP.Engine != nil && app.CEP.Engine.ActiveRuleCount() > 0 {
		return true
	}
	if app.hasBroadcastPatterns.Load() {
		return true
	}
	if app.Events != nil && app.Events.MatchingSubscriberCount("inspector.trace") > int(app.builtInInspectorEventSubs.Load()) {
		return true
	}
	return false
}

func (app *App) configureInspectorIntegration() {
	if app == nil {
		return
	}
	serviceName := app.Config.String("APP_NAME", "rawgo-mvc")
	hub := observe.NewInspectorHub(observe.InspectorConfig{
		ServiceName:          serviceName,
		ConsolePath:          "/_rawgo/inspector",
		LiveWSPath:           "/ws/live",
		SlowQueryThresholdMs: 25.0,
	})
	app.Inspector = hub

	// 1. Wire Injectable Blade Dev Toolbar & Auto-Reload hooks on app.Views
	if app.Views != nil {
		app.Views.SetDevToolbarRenderer(func(_ context.Context, _ map[string]any) string {
			return hub.RenderToolbarHTML()
		})
	}

	// 2. Wire Live Eloquent Query Observer & MVCC Time-Travel Diffs on app.DB
	if app.DB != nil {
		app.DB.AddObserver(func(ctx context.Context, eventName string, meta map[string]any) {
			if eventName != "store.eloquent.query" {
				return
			}
			table, _ := meta["table"].(string)
			if strings.HasPrefix(table, "_rawgo_") || strings.HasPrefix(table, "_schema_") {
				return
			}
			op, _ := meta["op"].(string)
			orderBy, _ := meta["order_by"].(string)
			limit, _ := meta["limit"].(int)
			offset, _ := meta["offset"].(int)
			asOfTx, _ := meta["as_of_tx"].(uint64)
			asOfTime, _ := meta["as_of_time"].(string)
			tenantID, _ := meta["tenant_id"].(string)
			rlsEnforced, _ := meta["rls_enforced"].(bool)
			blindUsed, _ := meta["blind_index_used"].(bool)
			durNs, _ := meta["duration_ns"].(int64)
			errStr, _ := meta["error"].(string)

			var traceID, spanID string
			if sc, ok := telemetry.SpanContextFromContext(ctx); ok {
				traceID = sc.TraceID
				spanID = sc.SpanID
			} else if tc, ok := observe.TraceContextFromContext(ctx); ok {
				traceID = tc.TraceID
				spanID = tc.SpanID
			}
			corrID := observe.CorrelationIDFromContext(ctx)

			hub.RecordQuery(observe.QueryInspectorRecord{
				Timestamp:      time.Now().UTC(),
				CorrelationID:  corrID,
				TraceID:        traceID,
				SpanID:         spanID,
				TenantID:       tenantID,
				Table:          table,
				Operation:      strings.ToUpper(op),
				OrderBy:        orderBy,
				Limit:          limit,
				Offset:         offset,
				DurationMs:     float64(durNs) / 1e6,
				AsOfTx:         asOfTx,
				AsOfTime:       asOfTime,
				BlindIndexUsed: blindUsed,
				RLSEnforced:    rlsEnforced,
				Error:          errStr,
			})
		})

		// Subscribe to committed Eloquent ModelEvents to capture real-time MVCC transaction diffs
		app.DB.ModelEvents().Subscribe("eloquent.*.*", func(ctx context.Context, ev store.ModelEvent) {
			stage := strings.ToLower(strings.TrimSpace(ev.Stage))
			var op string
			switch stage {
			case "created":
				op = "INSERT"
			case "updated":
				op = "UPDATE"
			case "deleted", "force_deleted":
				op = "DELETE"
			case "restored":
				op = "RESTORE"
			default:
				return
			}
			after := make(map[string]any, len(ev.Model))
			for k, v := range ev.Model {
				after[k] = v
			}
			var before map[string]any
			if op == "UPDATE" || op == "DELETE" {
				before = make(map[string]any, len(after)+len(ev.Diff))
				for k, v := range after {
					before[k] = v
				}
				for col, df := range ev.Diff {
					before[col] = df.Old
					after[col] = df.New
				}
				if op == "DELETE" {
					after = nil
				}
			}
			diffRec := observe.ComputeTimeTravelDiff(ev.Table, ev.ModelID, ev.TxID, op, before, after)
			if ev.TenantID != "" {
				diffRec.TenantID = ev.TenantID
			}
			if !ev.Timestamp.IsZero() {
				diffRec.Timestamp = ev.Timestamp
			}
			if sc, ok := telemetry.SpanContextFromContext(ctx); ok {
				diffRec.TraceID = sc.TraceID
			}
			hub.RecordTimeTravelDiff(diffRec)
		})

		// Interactive two-transaction MVCC diff provider
		hub.SetTimeTravelDiffProvider(func(ctx context.Context, table, modelID string, fromTx, toTx uint64) (observe.TimeTravelInspectorRecord, error) {
			table = strings.TrimSpace(table)
			modelID = strings.TrimSpace(modelID)
			if table == "" || modelID == "" {
				return observe.TimeTravelInspectorRecord{}, errors.New("table and model_id are required for MVCC diff inspection")
			}
			bypassCtx := store.WithRLSBypass(ctx)
			var beforeMap, afterMap map[string]any
			if fromTx > 0 {
				_ = app.DB.WithHistoricalReadTx(bypassCtx, &fromTx, nil, func(tx *store.Tx) error {
					if rec, err := tx.Get(table, modelID); err == nil {
						beforeMap = map[string]any(rec.Clone())
					}
					return nil
				})
			}
			if toTx > 0 {
				_ = app.DB.WithHistoricalReadTx(bypassCtx, &toTx, nil, func(tx *store.Tx) error {
					if rec, err := tx.Get(table, modelID); err == nil {
						afterMap = map[string]any(rec.Clone())
					}
					return nil
				})
			} else {
				_ = app.DB.WithReadTx(bypassCtx, func(tx *store.Tx) error {
					if rec, err := tx.Get(table, modelID); err == nil {
						afterMap = map[string]any(rec.Clone())
					}
					return nil
				})
			}
			if beforeMap == nil && afterMap == nil {
				return observe.TimeTravelInspectorRecord{}, fmt.Errorf("record %s/%s not found at from_tx=%d or to_tx=%d", table, modelID, fromTx, toTx)
			}
			rec := observe.ComputeTimeTravelDiff(table, modelID, toTx, "DIFF", beforeMap, afterMap)
			rec.FromTxID = fromTx
			rec.ToTxID = toTx
			return rec, nil
		})

		// Interactive point-in-time MVCC recovery provider
		hub.SetTimeTravelRecoverProvider(func(ctx context.Context, table, modelID string, targetTx uint64) (map[string]any, error) {
			table = strings.TrimSpace(table)
			modelID = strings.TrimSpace(modelID)
			if targetTx == 0 {
				return nil, errors.New("target_tx must be > 0")
			}
			bypassCtx := store.WithRLSBypass(ctx)
			if modelID != "" && table != "" {
				var historical store.Record
				var found bool
				err := app.DB.WithHistoricalReadTx(bypassCtx, &targetTx, nil, func(tx *store.Tx) error {
					rec, gerr := tx.Get(table, modelID)
					if gerr == nil {
						historical = rec.Clone()
						found = true
					} else if !errors.Is(gerr, store.ErrNotFound) {
						return gerr
					}
					return nil
				})
				if err != nil {
					return nil, err
				}
				var beforeSnap map[string]any
				_ = app.DB.WithReadTx(bypassCtx, func(tx *store.Tx) error {
					if cur, gerr := tx.Get(table, modelID); gerr == nil {
						beforeSnap = map[string]any(cur.Clone())
					}
					return nil
				})
				if !found {
					if err := app.DB.WithTx(bypassCtx, func(tx *store.Tx) error {
						return tx.Delete(table, modelID)
					}); err != nil && !errors.Is(err, store.ErrNotFound) {
						return nil, err
					}
					return map[string]any{"deleted": true, "id": modelID, "target_tx": targetTx}, nil
				}
				if err := app.DB.WithTx(bypassCtx, func(tx *store.Tx) error {
					_, uerr := tx.Upsert(table, historical)
					return uerr
				}); err != nil {
					return nil, err
				}
				restoredMap := map[string]any(historical.Clone())
				diff := observe.ComputeTimeTravelDiff(table, modelID, targetTx, "RECOVER", beforeSnap, restoredMap)
				hub.RecordTimeTravelDiff(diff)
				return restoredMap, nil
			}
			if app.ModelEventHub != nil {
				newTxID, resolvedTxID, err := app.ModelEventHub.RecoverPointInTime(bypassCtx, PITRRecoverRequest{
					TargetTxID: targetTx,
				})
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"recovered":       true,
					"target_tx_id":    resolvedTxID,
					"recovered_tx_id": newTxID,
				}, nil
			}
			return nil, errors.New("table and model_id are required")
		})
	}

	// 3. Wire Live CDC Outbox & Webhook Deliveries + Interactive Dead-Letter Replay
	if app.DB != nil && app.Outbox != nil {
		_, _ = app.DB.Outbox().SubscribeCommitted(func(ctx context.Context, ev store.CDCOutboxEvent) {
			var traceID string
			if sc, ok := telemetry.SpanContextFromContext(ctx); ok {
				traceID = sc.TraceID
			}
			hub.RecordOutboxEvent(observe.OutboxInspectorRecord{
				OutboxID:  ev.ID,
				Timestamp: ev.CreatedAt,
				Topic:     ev.Topic,
				EventName: ev.EventName,
				Table:     ev.Table,
				Stage:     "committed",
				ModelID:   ev.ModelID,
				TenantID:  ev.TenantID,
				Status:    ev.Status,
				Attempts:  ev.Attempts,
				TraceID:   traceID,
				Payload:   ev.Payload,
			})
		})

		hub.SetOutboxReplayProvider(func(ctx context.Context, deliveryID string) (observe.OutboxInspectorRecord, error) {
			res, err := app.Outbox.ReplayDeadLetter(store.WithRLSBypass(ctx), strings.TrimSpace(deliveryID), true)
			if err != nil && res.DeliveryID == "" {
				return observe.OutboxInspectorRecord{}, err
			}
			rec := toOutboxInspectorRecordFromDelivery(res, "replayed")
			return rec, nil
		})
	}

	// 4. Wire Live AI Agent Execution Graphs & Interactive Human-in-the-Loop Approval Gate
	if app.Agents != nil && app.Agents.Runner != nil {
		app.Agents.Runner.Subscribe("", func(ev ai.AgentTraceEvent) {
			app.recordInspectorAgentEvent(ev)
		})

		hub.SetAgentApprovalProvider(func(ctx context.Context, runID string, approved bool, reviewer, reason string) (observe.AgentInspectorRecord, error) {
			st, err := app.Agents.SubmitApproval(store.WithRLSBypass(ctx), ai.ApprovalDecision{
				RunID:    strings.TrimSpace(runID),
				Approved: approved,
				Reviewer: reviewer,
				Comment:  reason,
			})
			if err != nil && !errors.Is(err, ai.ErrAgentApprovalRejected) && st == nil {
				return observe.AgentInspectorRecord{}, err
			}
			if st == nil {
				st, err = app.Agents.LoadRunState(store.WithRLSBypass(ctx), runID)
				if err != nil {
					return observe.AgentInspectorRecord{}, err
				}
			}
			return app.syncAgentStateToInspector(st), nil
		})
	}

	// 5. Wire Live W3C Distributed Trace Spans & Flamegraphs
	if app.Telemetry != nil {
		app.Telemetry.SubscribeLocalReadOnly(func(sp telemetry.SpanData) {
			if isInternalInspectorRoute(sp.Name) || isInternalInspectorRoute(sp.Operation) {
				return
			}
			durMs := sp.DurationMs
			if durMs <= 0 {
				durMs = 0.25
			}
			if app.hasActiveInspectorTraceListeners(hub) {
				var attrs map[string]string
				if len(sp.Attributes) > 0 {
					attrs = make(map[string]string, len(sp.Attributes))
					for k, v := range sp.Attributes {
						attrs[k] = formatInspectorAttrValue(v)
					}
				}
				hub.RecordSpan(observe.InspectorSpan{
					TraceID:      sp.TraceID,
					SpanID:       sp.SpanID,
					ParentSpanID: sp.ParentSpanID,
					Name:         sp.Name,
					Kind:         string(sp.Kind),
					ServiceName:  sp.ServiceName,
					Transport:    sp.Transport,
					Status:       string(sp.Status),
					StartTime:    sp.StartTime,
					EndTime:      sp.EndTime,
					DurationMs:   durMs,
					Attributes:   attrs,
					ErrorMessage: sp.StatusMessage,
				})
			} else {
				hub.RecordSpanStoreOnlyDiscard(observe.InspectorSpan{
					TraceID:       sp.TraceID,
					SpanID:        sp.SpanID,
					ParentSpanID:  sp.ParentSpanID,
					Name:          sp.Name,
					Kind:          string(sp.Kind),
					ServiceName:   sp.ServiceName,
					Transport:     sp.Transport,
					Status:        string(sp.Status),
					StartTime:     sp.StartTime,
					EndTime:       sp.EndTime,
					DurationMs:    durMs,
					RawAttributes: sp.Attributes,
					ErrorMessage:  sp.StatusMessage,
				})
			}
		}, false)
	}

	// 6. Stream all real-time InspectorEvents over /ws/live, SSE, and app.Events
	cancelInspectorSub, ch := hub.Subscribe(256)
	app.inspectorCancel = cancelInspectorSub
	go func() {
		for ev := range ch {
			if app.Live != nil && app.Live.Stats().ActiveSessions > 0 {
				// Diagnostics may contain query values, model changes and agent input.
				// Send only to explicitly subscribed, authorized inspector rooms.
				app.Live.BroadcastRoom("inspector:events", "inspector.event", ev)
				if ev.Channel != "" {
					app.Live.BroadcastRoom(ev.Channel, "inspector."+ev.Category, ev)
				}
			}
			if app.Realtime != nil && app.Realtime.Stats().ActiveClients > 0 {
				_, _ = app.PublishLiveEnvelope(context.Background(), "inspector:events", ev.Action, ev.ID, ev)
				if ev.Channel != "" {
					_, _ = app.PublishLiveEnvelope(context.Background(), ev.Channel, ev.Action, ev.ID, ev)
				}
			}
			if app.Events != nil {
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:    "inspector." + ev.Category,
					Source:  "inspector",
					Payload: ev,
				})
			}
		}
	}()

	// 7. Register reusable MVC operations (authenticated admin boundary enforced)
	requireOpAdmin := func(ctx context.Context, input map[string]any) error {
		var tok string
		if input != nil {
			tok, _ = input["auth_token"].(string)
		}
		return app.verifyInspectorAdmin(ctx, tok)
	}
	app.RegisterOperation("inspector.snapshot", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if err := requireOpAdmin(ctx, input); err != nil {
			return nil, err
		}
		return a.Inspector.Snapshot(), nil
	})
	app.RegisterOperation("inspector.timetravel.diff", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if err := requireOpAdmin(ctx, input); err != nil {
			return nil, err
		}
		table, _ := input["table"].(string)
		modelID, _ := input["model_id"].(string)
		fromTx := parseUint64Any(input["from_tx"])
		toTx := parseUint64Any(input["to_tx"])
		return a.Inspector.InspectTimeTravelDiff(ctx, table, modelID, fromTx, toTx)
	})
	app.RegisterOperation("inspector.timetravel.recover", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if err := requireOpAdmin(ctx, input); err != nil {
			return nil, err
		}
		table, _ := input["table"].(string)
		modelID, _ := input["model_id"].(string)
		targetTx := parseUint64Any(input["target_tx"])
		return a.Inspector.RecoverToTx(ctx, table, modelID, targetTx)
	})
	app.RegisterOperation("inspector.outbox.replay", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if err := requireOpAdmin(ctx, input); err != nil {
			return nil, err
		}
		deliveryID, _ := input["delivery_id"].(string)
		return a.Inspector.ReplayOutboxDeadLetter(ctx, deliveryID)
	})
	app.RegisterOperation("inspector.agents.approve", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if err := requireOpAdmin(ctx, input); err != nil {
			return nil, err
		}
		runID, _ := input["run_id"].(string)
		approved, _ := input["approved"].(bool)
		reviewer, _ := input["reviewer"].(string)
		reason, _ := input["reason"].(string)
		return a.Inspector.ApproveAgentGate(ctx, runID, approved, reviewer, reason)
	})
	app.RegisterOperation("inspector.hot_reload", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		if err := requireOpAdmin(ctx, input); err != nil {
			return nil, err
		}
		kind, _ := input["kind"].(string)
		path, _ := input["path"].(string)
		viewName, _ := input["view_name"].(string)
		message, _ := input["message"].(string)
		return a.TriggerHotReload(kind, path, viewName, message), nil
	})

	// 8. Mount HTTP & Unified Multiprotocol Routes
	app.registerInspectorHTTPRoutes()
	if app.UnifiedServer != nil {
		app.configureInspectorUnifiedRoutes(app.UnifiedServer)
	}
}

// TriggerHotReload bumps the View Engine's reload revision and emits a live HotReloadEvent
// through app.Inspector and /ws/live.
func (app *App) TriggerHotReload(kind, path, viewName, message string) observe.HotReloadEvent {
	if app != nil && app.Views != nil {
		app.Views.BumpReloadRevision()
	}
	if app != nil && app.Inspector != nil {
		return app.Inspector.TriggerHotReload(kind, path, viewName, message)
	}
	return observe.HotReloadEvent{
		Kind:      kind,
		Path:      path,
		ViewName:  viewName,
		Timestamp: time.Now().UTC(),
		Message:   message,
	}
}

func (app *App) recordInspectorWebhookDelivery(res resilience.WebhookDeliveryResult) {
	if app == nil || app.Inspector == nil {
		return
	}
	stage := "delivered"
	if res.Status != "delivered" {
		stage = "dead_letter"
	}
	app.Inspector.RecordOutboxEvent(toOutboxInspectorRecordFromDelivery(res, stage))
}

func toOutboxInspectorRecordFromDelivery(res resilience.WebhookDeliveryResult, stage string) observe.OutboxInspectorRecord {
	var payload map[string]any
	if len(res.Payload) > 0 {
		_ = json.Unmarshal(res.Payload, &payload)
	}
	ts := res.UpdatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return observe.OutboxInspectorRecord{
		OutboxID:        res.OutboxID,
		DeliveryID:      res.DeliveryID,
		Timestamp:       ts,
		Topic:           res.Topic,
		EventName:       res.EventName,
		Table:           res.Table,
		Stage:           stage,
		ModelID:         res.ModelID,
		TenantID:        res.TenantID,
		EndpointID:      res.EndpointID,
		EndpointURL:     res.EndpointURL,
		Status:          res.Status,
		Attempts:        res.Attempts,
		MaxAttempts:     res.MaxAttempts,
		StatusCode:      res.LastStatusCode,
		BreakerState:    string(res.BreakerState),
		DurationMs:      float64(res.Duration.Microseconds()) / 1000.0,
		SignatureHeader: res.SignatureHeader,
		Error:           res.LastError,
		Payload:         payload,
	}
}

func (app *App) recordInspectorAgentEvent(ev ai.AgentTraceEvent) {
	if app == nil || app.Inspector == nil {
		return
	}
	if st, err := app.Agents.LoadRunState(store.WithRLSBypass(context.Background()), ev.RunID); err == nil && st != nil {
		app.syncAgentStateToInspector(st)
		return
	}
	step := observe.InspectorAgentStep{
		Index:     int(ev.Sequence),
		Node:      ev.NodeID,
		Kind:      string(ev.Type),
		Thought:   ev.Thought,
		Timestamp: ev.Timestamp,
		Error:     ev.Error,
	}
	if ev.ToolCall != nil {
		step.ToolName = ev.ToolCall.Name
		var inMap map[string]any
		if len(ev.ToolCall.Arguments) > 0 {
			_ = json.Unmarshal(ev.ToolCall.Arguments, &inMap)
		}
		step.ToolInput = inMap
	}
	if ev.ToolResult != nil {
		step.ToolName = ev.ToolResult.Name
		step.ToolOutput = string(ev.ToolResult.Content)
	}
	app.Inspector.RecordAgentStep(ev.RunID, ev.GraphID, ev.TenantID, string(ev.Status), step)
}

func (app *App) syncAgentStateToInspector(st *ai.AgentRunState) observe.AgentInspectorRecord {
	if st == nil || app == nil || app.Inspector == nil {
		return observe.AgentInspectorRecord{}
	}
	steps := make([]observe.InspectorAgentStep, 0, len(st.Steps))
	totalDur := float64(st.UpdatedAt.Sub(st.CreatedAt).Microseconds()) / 1000.0
	if totalDur < 0 {
		totalDur = 0
	}
	for i, s := range st.Steps {
		var toolName string
		var toolIn map[string]any
		var toolOut any
		if s.FunctionCall != nil {
			toolName = s.FunctionCall.Name
			if len(s.FunctionCall.Arguments) > 0 {
				_ = json.Unmarshal(s.FunctionCall.Arguments, &toolIn)
			}
		}
		if s.FunctionResult != nil {
			if toolName == "" {
				toolName = s.FunctionResult.Name
			}
			toolOut = string(s.FunctionResult.Content)
		}
		steps = append(steps, observe.InspectorAgentStep{
			Index:      i + 1,
			Node:       st.CurrentNode,
			Kind:       string(s.Type),
			Thought:    s.ThoughtSummary,
			ToolName:   toolName,
			ToolInput:  toolIn,
			ToolOutput: toolOut,
			Timestamp:  st.UpdatedAt,
		})
	}
	return app.Inspector.RecordAgentRun(observe.AgentInspectorRecord{
		RunID:       st.RunID,
		GraphName:   st.GraphID,
		TenantID:    st.TenantID,
		Goal:        st.Prompt,
		Status:      string(st.Status),
		CurrentNode: st.CurrentNode,
		StepIndex:   len(steps),
		Steps:       steps,
		FinalAnswer: st.FinalOutput,
		Error:       st.Error,
		StartedAt:   st.CreatedAt,
		UpdatedAt:   st.UpdatedAt,
		DurationMs:  totalDur,
	})
}

func (app *App) registerInspectorHTTPRoutes() {
	if app == nil || app.Router == nil || app.Inspector == nil {
		return
	}
	baseHandler := app.Inspector.Handler()
	mountPrefix := func(prefix string) {
		adapt := func(w http.ResponseWriter, r *http.Request) {
			if !app.requireInspectorHTTPAdmin(w, r) {
				return
			}
			clone := r.Clone(r.Context())
			sub := strings.TrimPrefix(r.URL.Path, prefix)
			if sub == "" {
				sub = "/"
			}
			clone.URL.Path = app.Inspector.Config().ConsolePath + sub
			baseHandler.ServeHTTP(w, clone)
		}
		app.Router.Get(prefix, adapt)
		app.Router.Get(prefix+"/snapshot", adapt)
		app.Router.Get(prefix+"/toolbar", adapt)
		app.Router.Get(prefix+"/queries", adapt)
		app.Router.Get(prefix+"/timetravel", adapt)
		app.Router.Get(prefix+"/timetravel/diff", adapt)
		app.Router.Post(prefix+"/timetravel/diff", adapt)
		app.Router.Post(prefix+"/timetravel/recover", adapt)
		app.Router.Get(prefix+"/outbox", adapt)
		app.Router.Post(prefix+"/outbox/replay", adapt)
		app.Router.Get(prefix+"/agents", adapt)
		app.Router.Post(prefix+"/agents/approve", adapt)
		app.Router.Get(prefix+"/traces", adapt)
		app.Router.Get(prefix+"/flamegraph", adapt)
		app.Router.Get(prefix+"/hot-reload", adapt)
		app.Router.Post(prefix+"/hot-reload", adapt)
		app.Router.Get(prefix+"/rca", adapt)
		app.Router.Get(prefix+"/probes", adapt)
		app.Router.Get(prefix+"/profiler", adapt)
		app.Router.Get(prefix+"/otlp/logs", adapt)
	}
	mountPrefix("/_rawgo/inspector")
	mountPrefix("/api/inspector")

	// Also allow GET /api/inspector/flamegraph/:traceID
	app.Router.Get("/api/inspector/flamegraph/:traceID", func(w http.ResponseWriter, r *http.Request) {
		if !app.requireInspectorHTTPAdmin(w, r) {
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		traceID := parts[len(parts)-1]
		clone := r.Clone(r.Context())
		q := clone.URL.Query()
		q.Set("trace_id", traceID)
		clone.URL.RawQuery = q.Encode()
		clone.URL.Path = app.Inspector.Config().ConsolePath + "/flamegraph"
		baseHandler.ServeHTTP(w, clone)
	})
}

func (app *App) configureInspectorUnifiedRoutes(srv *rawunified.Server) {
	if app == nil || srv == nil || app.Inspector == nil {
		return
	}

	wsAuthErr := func(c *rawunified.WSContext, err error) error {
		if errors.Is(err, ErrInspectorForbidden) {
			return c.ReplyError(403, "FORBIDDEN", err.Error())
		}
		return c.ReplyError(401, "UNAUTHENTICATED", err.Error())
	}
	tcpAuthErr := func(c *rawunified.TCPContext, err error) error {
		if errors.Is(err, ErrInspectorForbidden) {
			return c.ReplyString(403, err.Error())
		}
		return c.ReplyString(401, err.Error())
	}
	udpAuthErr := func(c *rawunified.UDPContext, err error) error {
		code := uint16(401)
		if errors.Is(err, ErrInspectorForbidden) {
			code = 403
		}
		return c.ReplyJSON(code, map[string]any{"ok": false, "error": err.Error()})
	}

	// WebSocket routes
	srv.WS().On("inspector.snapshot", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
		}
		_ = c.Bind(&req)
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		return c.Reply(200, app.Inspector.Snapshot())
	})
	srv.WS().On("inspector.queries", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
		}
		_ = c.Bind(&req)
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		snap := app.Inspector.Snapshot()
		return c.Reply(200, map[string]any{"queries": snap.Queries, "summary": snap.Summary})
	})
	srv.WS().On("inspector.timetravel.diff", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Table     string `json:"table"`
			ModelID   string `json:"model_id"`
			FromTx    uint64 `json:"from_tx"`
			ToTx      uint64 `json:"to_tx"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		diff, err := app.Inspector.InspectTimeTravelDiff(c.Context(), req.Table, req.ModelID, req.FromTx, req.ToTx)
		if err != nil {
			return c.ReplyError(400, "TIMETRAVEL_DIFF_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "diff": diff})
	})
	srv.WS().On("inspector.timetravel.recover", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Table     string `json:"table"`
			ModelID   string `json:"model_id"`
			TargetTx  uint64 `json:"target_tx"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		restored, err := app.Inspector.RecoverToTx(c.Context(), req.Table, req.ModelID, req.TargetTx)
		if err != nil {
			return c.ReplyError(400, "TIMETRAVEL_RECOVER_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "restored": restored})
	})
	srv.WS().On("inspector.outbox.replay", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken  string `json:"auth_token,omitempty"`
			DeliveryID string `json:"delivery_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		rec, err := app.Inspector.ReplayOutboxDeadLetter(c.Context(), req.DeliveryID)
		if err != nil {
			return c.ReplyError(400, "OUTBOX_REPLAY_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "outbox_event": rec})
	})
	srv.WS().On("inspector.agents.approve", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			RunID     string `json:"run_id"`
			Approved  bool   `json:"approved"`
			Reviewer  string `json:"reviewer"`
			Reason    string `json:"reason"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_REQUEST", err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		rec, err := app.Inspector.ApproveAgentGate(c.Context(), req.RunID, req.Approved, req.Reviewer, req.Reason)
		if err != nil {
			return c.ReplyError(400, "AGENT_APPROVE_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"ok": true, "agent_run": rec})
	})
	srv.WS().On("inspector.flamegraph", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			TraceID   string `json:"trace_id"`
		}
		_ = c.Bind(&req)
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		snap := app.Inspector.Snapshot()
		var chosen observe.TraceInspectorRecord
		var found bool
		if req.TraceID != "" {
			chosen, found = app.Inspector.TraceByID(req.TraceID)
		} else if len(snap.Traces) > 0 {
			chosen = snap.Traces[0]
			found = true
		}
		if !found {
			svg, folded := observe.RenderInspectorFlamegraphSVG(req.TraceID, nil)
			return c.Reply(200, map[string]any{"trace_id": req.TraceID, "svg": svg, "folded_stacks": folded})
		}
		return c.Reply(200, map[string]any{
			"trace_id":      chosen.TraceID,
			"span_count":    chosen.SpanCount,
			"duration_ms":   chosen.DurationMs,
			"svg":           chosen.FlamegraphSVG,
			"folded_stacks": chosen.FoldedStacks,
		})
	})
	srv.WS().On("inspector.hot_reload", func(c *rawunified.WSContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Kind      string `json:"kind"`
			Path      string `json:"path"`
			ViewName  string `json:"view_name"`
			Message   string `json:"message"`
		}
		_ = c.Bind(&req)
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return wsAuthErr(c, err)
		}
		ev := app.TriggerHotReload(req.Kind, req.Path, req.ViewName, req.Message)
		return c.Reply(200, map[string]any{"ok": true, "hot_reload": ev})
	})

	// TCP Envelope v1 routes
	srv.TCP().Route("INSPECTOR.SNAPSHOT", func(c *rawunified.TCPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
		}
		if len(c.Envelope.Payload) > 0 {
			if err := c.Bind(&req); err != nil {
				return c.ReplyString(400, err.Error())
			}
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return tcpAuthErr(c, err)
		}
		snap := app.Inspector.Snapshot()
		return c.ReplyJSON(200, map[string]any{
			"summary":      snap.Summary,
			"service_name": snap.ServiceName,
			"queries":      len(snap.Queries),
			"diffs":        len(snap.TimeTravelDiffs),
			"outbox":       len(snap.OutboxEvents),
			"agents":       len(snap.AgentRuns),
			"traces":       len(snap.Traces),
		})
	})
	srv.TCP().Route("INSPECTOR.TIMETRAVEL.DIFF", func(c *rawunified.TCPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Table     string `json:"table"`
			ModelID   string `json:"model_id"`
			FromTx    uint64 `json:"from_tx"`
			ToTx      uint64 `json:"to_tx"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return tcpAuthErr(c, err)
		}
		diff, err := app.Inspector.InspectTimeTravelDiff(c.Context(), req.Table, req.ModelID, req.FromTx, req.ToTx)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "diff": diff})
	})
	srv.TCP().Route("INSPECTOR.TIMETRAVEL.RECOVER", func(c *rawunified.TCPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Table     string `json:"table"`
			ModelID   string `json:"model_id"`
			TargetTx  uint64 `json:"target_tx"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return tcpAuthErr(c, err)
		}
		restored, err := app.Inspector.RecoverToTx(c.Context(), req.Table, req.ModelID, req.TargetTx)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "restored": restored})
	})
	srv.TCP().Route("INSPECTOR.OUTBOX.REPLAY", func(c *rawunified.TCPContext) error {
		var req struct {
			AuthToken  string `json:"auth_token,omitempty"`
			DeliveryID string `json:"delivery_id"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return tcpAuthErr(c, err)
		}
		rec, err := app.Inspector.ReplayOutboxDeadLetter(c.Context(), req.DeliveryID)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "outbox_event": rec})
	})
	srv.TCP().Route("INSPECTOR.AGENTS.APPROVE", func(c *rawunified.TCPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			RunID     string `json:"run_id"`
			Approved  bool   `json:"approved"`
			Reviewer  string `json:"reviewer"`
			Reason    string `json:"reason"`
		}
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return tcpAuthErr(c, err)
		}
		rec, err := app.Inspector.ApproveAgentGate(c.Context(), req.RunID, req.Approved, req.Reviewer, req.Reason)
		if err != nil {
			return c.ReplyString(400, err.Error())
		}
		return c.ReplyJSON(200, map[string]any{"ok": true, "agent_run": rec})
	})
	srv.TCP().Route("INSPECTOR.HOT_RELOAD", func(c *rawunified.TCPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Kind      string `json:"kind"`
			Path      string `json:"path"`
			ViewName  string `json:"view_name"`
			Message   string `json:"message"`
		}
		if len(c.Envelope.Payload) > 0 {
			_ = c.Bind(&req)
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return tcpAuthErr(c, err)
		}
		ev := app.TriggerHotReload(req.Kind, req.Path, req.ViewName, req.Message)
		return c.ReplyJSON(200, map[string]any{"ok": true, "hot_reload": ev})
	})

	// UDP Envelope v1 routes
	srv.UDP().Route("INSPECTOR.SNAPSHOT", func(c *rawunified.UDPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return udpAuthErr(c, err)
		}
		c.MarkPeerVerified()
		snap := app.Inspector.Snapshot()
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{
			"ok":           true,
			"service_name": snap.ServiceName,
			"summary":      snap.Summary,
		})
	})
	srv.UDP().Route("INSPECTOR.HOT_RELOAD", func(c *rawunified.UDPContext) error {
		var req struct {
			AuthToken string `json:"auth_token,omitempty"`
			Kind      string `json:"kind"`
			Path      string `json:"path"`
			ViewName  string `json:"view_name"`
			Message   string `json:"message"`
		}
		if len(c.Payload) > 0 {
			_ = c.BindJSON(&req)
		}
		if err := app.verifyInspectorAdmin(c.Context(), req.AuthToken); err != nil {
			return udpAuthErr(c, err)
		}
		c.MarkPeerVerified()
		ev := app.TriggerHotReload(req.Kind, req.Path, req.ViewName, req.Message)
		return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true, "hot_reload": ev})
	})
}

func parseUint64Any(v any) uint64 {
	switch tv := v.(type) {
	case uint64:
		return tv
	case int:
		if tv > 0 {
			return uint64(tv)
		}
	case int64:
		if tv > 0 {
			return uint64(tv)
		}
	case float64:
		if tv > 0 {
			return uint64(tv)
		}
	case string:
		u, _ := strconv.ParseUint(strings.TrimSpace(tv), 10, 64)
		return u
	}
	return 0
}
