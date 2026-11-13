package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	rawtest "github.com/ericsonweah/rawgo/primitives/test"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// ChaosCoordinator integrates primitives/resilience.ChaosEngine and
// primitives/test Jepsen/Knossos/Elle-style linearizability and invariant verifiers
// with RawGo MVC's ClusterMesh, ReBAC zookies, and Saga orchestrator.
type ChaosCoordinator struct {
	mu           sync.Mutex
	app          *App
	Engine       *resilience.ChaosEngine
	clockTick    int64
	registers    map[string]any
	Operations   []rawtest.HistoryOp
	ZookieTraces []rawtest.ReBACZookieHistoryEvent
}

func (app *App) configureChaosIntegration() error {
	coord := &ChaosCoordinator{
		app:       app,
		Engine:    resilience.NewChaosEngine(1337),
		registers: make(map[string]any),
	}
	app.Chaos = coord
	app.registerChaosRoutes()
	return nil
}

func (cc *ChaosCoordinator) nextTickLocked() int64 {
	cc.clockTick++
	return cc.clockTick
}

// RecordClusterPut executes a ClusterMesh register Put operation through the Chaos fault injector
// and records its invocation and completion in the Jepsen/Knossos history log.
func (cc *ChaosCoordinator) RecordClusterPut(ctx context.Context, clientID int, targetNode, key string, val any) error {
	if targetNode == "" && cc.app != nil && cc.app.Cluster != nil {
		targetNode = cc.app.Cluster.NodeID()
	}
	cc.mu.Lock()
	invokeTime := cc.nextTickLocked()
	opID := len(cc.Operations) + 1
	cc.mu.Unlock()

	srcNode := fmt.Sprintf("client-%d", clientID)
	_, _, err := cc.Engine.InterceptTransport(ctx, "cluster", srcNode, targetNode, "PUT:"+key, []byte(fmt.Sprint(val)))
	if err != nil {
		return err
	}

	cc.mu.Lock()
	cc.registers[key] = val
	completeTime := cc.nextTickLocked()
	cc.Operations = append(cc.Operations, rawtest.HistoryOp{
		ID:           opID,
		ClientID:     srcNode,
		NodeID:       targetNode,
		OpType:       "write",
		Input:        fmt.Sprint(val),
		InvokeTime:   invokeTime,
		CompleteTime: completeTime,
	})
	cc.mu.Unlock()
	return nil
}

// RecordClusterGet executes a ClusterMesh register Get operation through the Chaos fault injector
// and records its invocation and observed value in the Jepsen/Knossos history log.
func (cc *ChaosCoordinator) RecordClusterGet(ctx context.Context, clientID int, targetNode, key string) (any, bool, error) {
	if targetNode == "" && cc.app != nil && cc.app.Cluster != nil {
		targetNode = cc.app.Cluster.NodeID()
	}
	cc.mu.Lock()
	invokeTime := cc.nextTickLocked()
	opID := len(cc.Operations) + 1
	cc.mu.Unlock()

	srcNode := fmt.Sprintf("client-%d", clientID)
	_, _, err := cc.Engine.InterceptTransport(ctx, "cluster", srcNode, targetNode, "GET:"+key, nil)
	if err != nil {
		return nil, false, err
	}

	cc.mu.Lock()
	val, ok := cc.registers[key]
	outStr := ""
	if ok && val != nil {
		outStr = fmt.Sprint(val)
	}
	completeTime := cc.nextTickLocked()
	cc.Operations = append(cc.Operations, rawtest.HistoryOp{
		ID:           opID,
		ClientID:     srcNode,
		NodeID:       targetNode,
		OpType:       "read",
		Output:       outStr,
		InvokeTime:   invokeTime,
		CompleteTime: completeTime,
	})
	cc.mu.Unlock()
	return val, ok, nil
}

// VerifyClusterLinearizability checks the recorded history against the given StateModel (defaults to RegisterModel).
func (cc *ChaosCoordinator) VerifyClusterLinearizability(model rawtest.StateModel) rawtest.LinearizabilityResult {
	if model == nil {
		model = rawtest.RegisterModel("")
	}
	cc.mu.Lock()
	ops := append([]rawtest.HistoryOp(nil), cc.Operations...)
	cc.mu.Unlock()
	return rawtest.CheckLinearizability(ops, model)
}

// RecordReBACZookieTrace records a ReBAC mutation or check observation for monotonic zookie verification.
func (cc *ChaosCoordinator) RecordReBACZookieTrace(ev rawtest.ReBACZookieHistoryEvent) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.ZookieTraces = append(cc.ZookieTraces, ev)
}

// VerifyReBACZookies checks that all recorded or provided ReBAC zookie traces satisfy causal consistency.
func (cc *ChaosCoordinator) VerifyReBACZookies(traces []rawtest.ReBACZookieHistoryEvent) rawtest.ZookieVerificationResult {
	if len(traces) == 0 {
		cc.mu.Lock()
		traces = append([]rawtest.ReBACZookieHistoryEvent(nil), cc.ZookieTraces...)
		cc.mu.Unlock()
	}
	return rawtest.VerifyReBACZookieConsistency(traces)
}

// ConvertSagaExecutionToTrace converts a reconcile.SagaExecution into a rawtest.SagaTraceRecord.
func ConvertSagaExecutionToTrace(exec reconcile.SagaExecution) rawtest.SagaTraceRecord {
	var events []rawtest.SagaStepEvent
	nameToIdx := make(map[string]int, len(exec.Steps))
	nameToCompIdem := make(map[string]string, len(exec.Steps))
	for _, st := range exec.Steps {
		nameToIdx[st.Name] = st.Index
		nameToCompIdem[st.Name] = st.CompensateIdempotencyKey
		if st.Status == reconcile.SagaStepCompleted || st.Status == reconcile.SagaStepCompensated || st.Status == reconcile.SagaStepCompensating || st.Status == reconcile.SagaStepCompensationFailed {
			events = append(events, rawtest.SagaStepEvent{
				StepIndex:      st.Index,
				StepName:       st.Name,
				Phase:          "forward",
				Status:         "succeeded",
				IdempotencyKey: st.ForwardIdempotencyKey,
			})
		} else if st.Status == reconcile.SagaStepFailed {
			events = append(events, rawtest.SagaStepEvent{
				StepIndex:      st.Index,
				StepName:       st.Name,
				Phase:          "forward",
				Status:         "failed",
				IdempotencyKey: st.ForwardIdempotencyKey,
			})
		}
	}
	for _, compName := range exec.CompensationOrder {
		events = append(events, rawtest.SagaStepEvent{
			StepIndex:      nameToIdx[compName],
			StepName:       compName,
			Phase:          "compensate",
			Status:         "compensated",
			IdempotencyKey: nameToCompIdem[compName],
		})
	}
	return rawtest.SagaTraceRecord{
		SagaID:      exec.SagaID,
		Status:      string(exec.Status),
		PivotIndex:  exec.PivotIndex,
		PivotPassed: exec.PivotPassed,
		Events:      events,
	}
}

// VerifyLiveSagas inspects all saga executions in app.Sagas (plus any extra traces)
// and verifies reverse-order compensation and pivot-point-of-no-return invariants.
func (cc *ChaosCoordinator) VerifyLiveSagas(ctx context.Context, extraTraces ...rawtest.SagaTraceRecord) (rawtest.SagaInvariantResult, error) {
	var traces []rawtest.SagaTraceRecord
	if cc.app != nil && cc.app.Sagas != nil {
		execs, err := cc.app.Sagas.List(ctx, reconcile.SagaFilter{})
		if err != nil {
			return rawtest.SagaInvariantResult{}, err
		}
		for _, ex := range execs {
			traces = append(traces, ConvertSagaExecutionToTrace(ex))
		}
	}
	traces = append(traces, extraTraces...)
	return rawtest.VerifySagaInvariants(traces), nil
}

func (app *App) registerChaosRoutes() {
	if app.Router == nil || app.Chaos == nil {
		return
	}

	handleRules := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			rules := app.Chaos.Engine.ListRules()
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":    true,
				"stats": app.Chaos.Engine.Stats(),
				"count": len(rules),
				"rules": rules,
			})
			return
		}
		var rule resilience.ChaosRule
		if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		saved := app.Chaos.Engine.AddRule(rule)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"rule": saved,
		})
	}

	handlePartition := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NodeA      string `json:"node_a"`
			NodeB      string `json:"node_b"`
			Asymmetric bool   `json:"asymmetric"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		app.Chaos.Engine.PartitionLink(req.NodeA, req.NodeB, req.Asymmetric)
		if app.Live != nil {
			_, _ = app.PublishLiveEnvelope(r.Context(), "chaos:events", "chaos.partition.created", req.NodeA+"->"+req.NodeB, req)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "partitioned": req})
	}

	handleHeal := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NodeA string `json:"node_a"`
			NodeB string `json:"node_b"`
			All   bool   `json:"all"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.All || (req.NodeA == "" && req.NodeB == "") {
			app.Chaos.Engine.ClearRules()
		} else {
			app.Chaos.Engine.HealLink(req.NodeA, req.NodeB)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	}

	handleClockSkew := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NodeID string `json:"node_id"`
			SkewMs int64  `json:"skew_ms"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		skew := time.Duration(req.SkewMs) * time.Millisecond
		app.Chaos.Engine.SetNodeClockSkew(req.NodeID, skew)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"node_id":   req.NodeID,
			"skew_ms":   req.SkewMs,
			"node_time": app.Chaos.Engine.NowForNode(req.NodeID),
		})
	}

	handleVerifyLinearizability := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Operations   []rawtest.HistoryOp `json:"operations"`
			InitialValue string              `json:"initial_value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ops := req.Operations
		if len(ops) == 0 {
			app.Chaos.mu.Lock()
			ops = append([]rawtest.HistoryOp(nil), app.Chaos.Operations...)
			app.Chaos.mu.Unlock()
		}
		report := rawtest.CheckLinearizability(ops, rawtest.RegisterModel(req.InitialValue))
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": report,
		})
	}

	handleVerifyReBAC := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Traces []rawtest.ReBACZookieHistoryEvent `json:"traces"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		report := app.Chaos.VerifyReBACZookies(req.Traces)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": report,
		})
	}

	handleVerifySagas := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Traces []rawtest.SagaTraceRecord `json:"traces"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		report, err := app.Chaos.VerifyLiveSagas(r.Context(), req.Traces...)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": report,
		})
	}

	app.Router.Get("/api/chaos/rules", handleRules)
	app.Router.Post("/api/chaos/rules", handleRules)
	app.Router.Get("/_rawgo/chaos/rules", handleRules)
	app.Router.Post("/_rawgo/chaos/rules", handleRules)
	app.Router.Post("/api/chaos/partition", handlePartition)
	app.Router.Post("/_rawgo/chaos/partition", handlePartition)
	app.Router.Post("/api/chaos/heal", handleHeal)
	app.Router.Post("/_rawgo/chaos/heal", handleHeal)
	app.Router.Post("/api/chaos/clock-skew", handleClockSkew)
	app.Router.Post("/_rawgo/chaos/clock-skew", handleClockSkew)
	app.Router.Post("/api/chaos/verify/linearizability", handleVerifyLinearizability)
	app.Router.Post("/_rawgo/chaos/verify/linearizability", handleVerifyLinearizability)
	app.Router.Post("/api/chaos/verify/rebac-zookies", handleVerifyReBAC)
	app.Router.Post("/_rawgo/chaos/verify/rebac-zookies", handleVerifyReBAC)
	app.Router.Post("/api/chaos/verify/sagas", handleVerifySagas)
	app.Router.Post("/_rawgo/chaos/verify/sagas", handleVerifySagas)

	app.RegisterOperation("chaos.partition", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		nodeA, _ := req["node_a"].(string)
		nodeB, _ := req["node_b"].(string)
		asym, _ := req["asymmetric"].(bool)
		a.Chaos.Engine.PartitionLink(nodeA, nodeB, asym)
		return map[string]any{"ok": true, "node_a": nodeA, "node_b": nodeB, "asymmetric": asym}, nil
	})
	app.RegisterOperation("chaos.heal", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		a.Chaos.Engine.ClearRules()
		return map[string]any{"ok": true}, nil
	})
	app.RegisterOperation("chaos.verify", func(ctx context.Context, a *App, req map[string]any) (any, error) {
		linReport := a.Chaos.VerifyClusterLinearizability(nil)
		zookieReport := a.Chaos.VerifyReBACZookies(nil)
		sagaReport, err := a.Chaos.VerifyLiveSagas(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":              true,
			"linearizability": linReport,
			"rebac_zookies":   zookieReport,
			"sagas":           sagaReport,
		}, nil
	})

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("chaos.verify", func(c *rawunified.WSContext) error {
			linReport := app.Chaos.VerifyClusterLinearizability(nil)
			zookieReport := app.Chaos.VerifyReBACZookies(nil)
			sagaReport, _ := app.Chaos.VerifyLiveSagas(c.Context())
			return c.Reply(200, map[string]any{
				"ok":              true,
				"linearizability": linReport,
				"rebac_zookies":   zookieReport,
				"sagas":           sagaReport,
			})
		})
		app.UnifiedServer.TCP().Route("CHAOS.VERIFY", func(c *rawunified.TCPContext) error {
			linReport := app.Chaos.VerifyClusterLinearizability(nil)
			zookieReport := app.Chaos.VerifyReBACZookies(nil)
			sagaReport, _ := app.Chaos.VerifyLiveSagas(c.Context())
			return c.ReplyJSON(200, map[string]any{
				"ok":              true,
				"linearizability": linReport,
				"rebac_zookies":   zookieReport,
				"sagas":           sagaReport,
			})
		})
	}
}
