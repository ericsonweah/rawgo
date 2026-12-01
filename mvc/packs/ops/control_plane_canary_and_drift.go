package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

// ErrCanaryServiceNotFound is returned when querying or updating an unregistered burn-rate canary service.
var ErrCanaryServiceNotFound = errors.New("ops: burn-rate canary controller not found for service")

// CanaryStartRequest configures a new Google SRE multi-window burn-rate canary rollout for ServiceName.
type CanaryStartRequest struct {
	ServiceName   string                            `json:"service_name"`
	StableSlot    string                            `json:"stable_slot,omitempty"`
	CandidateSlot string                            `json:"candidate_slot,omitempty"`
	Policy        *deploy.MultiWindowBurnRatePolicy `json:"policy,omitempty"`
}

// CanaryOutcomeBatchRequest records one or more baseline/canary HTTP/RPC outcomes and optionally evaluates burn rates.
type CanaryOutcomeBatchRequest struct {
	ServiceName string                 `json:"service_name"`
	Cohort      deploy.CanaryCohort    `json:"cohort"`
	Count       int                    `json:"count,omitempty"`
	ErrorCount  int                    `json:"error_count,omitempty"`
	LatencyMS   float64                `json:"latency_ms"`
	Evaluate    bool                   `json:"evaluate,omitempty"`
}

// CanaryServiceStatus summarizes the active burn-rate canary rollout state and latest decision for a service.
type CanaryServiceStatus struct {
	ServiceName   string                            `json:"service_name"`
	StableSlot    string                            `json:"stable_slot"`
	CandidateSlot string                            `json:"candidate_slot"`
	Snapshot      deploy.TrafficSplitCanarySnapshot `json:"snapshot"`
	LastDecision  *deploy.BurnRateDecision          `json:"last_decision,omitempty"`
}

type managedCanaryEntry struct {
	serviceName   string
	stableSlot    string
	candidateSlot string
	ctrl          *deploy.TrafficSplitCanaryController
}

// CanaryRolloutRegistry manages per-service Google SRE multi-window burn-rate canary controllers.
type CanaryRolloutRegistry struct {
	mu      sync.RWMutex
	entries map[string]*managedCanaryEntry
	tracker *pm.RolloutSlotTracker
}

// NewCanaryRolloutRegistry creates a thread-safe CanaryRolloutRegistry synced to an optional RolloutSlotTracker.
func NewCanaryRolloutRegistry(tracker *pm.RolloutSlotTracker) *CanaryRolloutRegistry {
	return &CanaryRolloutRegistry{
		entries: make(map[string]*managedCanaryEntry),
		tracker: tracker,
	}
}

func (r *CanaryRolloutRegistry) syncSlotTracker(e *managedCanaryEntry, snap deploy.TrafficSplitCanarySnapshot) {
	if r == nil || r.tracker == nil || e == nil {
		return
	}
	r.tracker.RecordSlotUpdate(pm.RolloutSlotStatus{
		ServiceName:      e.serviceName,
		Phase:            string(snap.State),
		ActiveStableSlot: e.stableSlot,
		CandidateSlot:    e.candidateSlot,
		StableWeight:     snap.BaselineWeightBps / 100,
		CanaryWeight:     snap.CanaryWeightBps / 100,
		UpdatedAt:        snap.UpdatedAt,
	})
}

// Start initializes or replaces a TrafficSplitCanaryController for req.ServiceName.
func (r *CanaryRolloutRegistry) Start(req CanaryStartRequest) (CanaryServiceStatus, error) {
	svc := strings.TrimSpace(req.ServiceName)
	if svc == "" {
		return CanaryServiceStatus{}, fmt.Errorf("%w: service_name is required", deploy.ErrInvalidRollout)
	}
	stable := strings.TrimSpace(req.StableSlot)
	if stable == "" {
		stable = "blue"
	}
	cand := strings.TrimSpace(req.CandidateSlot)
	if cand == "" {
		cand = "green"
	}
	pol := deploy.DefaultMultiWindowBurnRatePolicy()
	if req.Policy != nil {
		pol = *req.Policy
	}
	ctrl, err := deploy.NewTrafficSplitCanaryController(pol)
	if err != nil {
		return CanaryServiceStatus{}, err
	}
	entry := &managedCanaryEntry{
		serviceName:   svc,
		stableSlot:    stable,
		candidateSlot: cand,
		ctrl:          ctrl,
	}
	r.mu.Lock()
	r.entries[svc] = entry
	r.mu.Unlock()

	snap := ctrl.Snapshot()
	r.syncSlotTracker(entry, snap)
	return CanaryServiceStatus{
		ServiceName:   svc,
		StableSlot:    stable,
		CandidateSlot: cand,
		Snapshot:      snap,
	}, nil
}

// RecordAndMaybeEvaluate records outcomes against req.ServiceName and optionally runs Evaluate().
func (r *CanaryRolloutRegistry) RecordAndMaybeEvaluate(req CanaryOutcomeBatchRequest) (CanaryServiceStatus, error) {
	svc := strings.TrimSpace(req.ServiceName)
	r.mu.RLock()
	entry, ok := r.entries[svc]
	r.mu.RUnlock()
	if !ok {
		return CanaryServiceStatus{}, fmt.Errorf("%w: %q", ErrCanaryServiceNotFound, svc)
	}

	cohort := req.Cohort
	if cohort != deploy.CohortCanary {
		cohort = deploy.CohortBaseline
	}
	n := req.Count
	if n <= 0 {
		n = 1
	}
	lat := time.Duration(req.LatencyMS * float64(time.Millisecond))
	if lat < 0 {
		lat = 0
	}
	for i := 0; i < n; i++ {
		isErr := i < req.ErrorCount
		entry.ctrl.RecordOutcome(cohort, isErr, lat)
	}

	var lastDec *deploy.BurnRateDecision
	if req.Evaluate {
		dec, err := entry.ctrl.Evaluate()
		if err != nil {
			return CanaryServiceStatus{}, err
		}
		lastDec = &dec
	}
	snap := entry.ctrl.Snapshot()
	r.syncSlotTracker(entry, snap)
	if lastDec == nil {
		if d, has := entry.ctrl.LastDecision(); has {
			lastDec = &d
		}
	}
	return CanaryServiceStatus{
		ServiceName:   entry.serviceName,
		StableSlot:    entry.stableSlot,
		CandidateSlot: entry.candidateSlot,
		Snapshot:      snap,
		LastDecision:  lastDec,
	}, nil
}

// Status returns the current CanaryServiceStatus for serviceName.
func (r *CanaryRolloutRegistry) Status(serviceName string) (CanaryServiceStatus, error) {
	svc := strings.TrimSpace(serviceName)
	r.mu.RLock()
	entry, ok := r.entries[svc]
	r.mu.RUnlock()
	if !ok {
		return CanaryServiceStatus{}, fmt.Errorf("%w: %q", ErrCanaryServiceNotFound, svc)
	}
	snap := entry.ctrl.Snapshot()
	var lastDec *deploy.BurnRateDecision
	if d, has := entry.ctrl.LastDecision(); has {
		lastDec = &d
	}
	return CanaryServiceStatus{
		ServiceName:   entry.serviceName,
		StableSlot:    entry.stableSlot,
		CandidateSlot: entry.candidateSlot,
		Snapshot:      snap,
		LastDecision:  lastDec,
	}, nil
}

// SelfHealHandler executes convergence for a drifted resource kind registered on ops.Pack.
type SelfHealHandler func(ctx context.Context, finding reconcile.DriftFinding) error

// RegisterSelfHealer registers a transport-agnostic convergence callback for resource kind (e.g. "release", "waf_policy").
func (p *Pack) RegisterSelfHealer(kind string, fn SelfHealHandler) {
	if p == nil || fn == nil {
		return
	}
	cleanKind := strings.ToLower(strings.TrimSpace(kind))
	if cleanKind == "" {
		return
	}
	p.healMu.Lock()
	if p.healers == nil {
		p.healers = make(map[string]SelfHealHandler)
	}
	p.healers[cleanKind] = fn
	p.healMu.Unlock()
}

// EvaluateAndSelfHealDrift evaluates desired-vs-observed ResourceSpecs and optionally executes EffectLedger-audited self-healing.
func (p *Pack) EvaluateAndSelfHealDrift(ctx context.Context, specs []reconcile.ResourceSpec, heal bool) (reconcile.DriftEvaluationReport, *reconcile.SelfHealExecutionReport, error) {
	drift := reconcile.EvaluateDesiredStateDrift(specs, time.Now().UTC())
	if !heal || drift.DriftedCount == 0 {
		return drift, nil, nil
	}
	healRep, err := reconcile.ExecuteSelfHealWithLedger(ctx, p.EffectLedger, drift.Findings, func(hCtx context.Context, f reconcile.DriftFinding) error {
		p.healMu.RLock()
		fn := p.healers[strings.ToLower(strings.TrimSpace(f.Kind))]
		fallback := p.healers["*"]
		p.healMu.RUnlock()
		if fn != nil {
			return fn(hCtx, f)
		}
		if fallback != nil {
			return fallback(hCtx, f)
		}
		return nil
	})
	return drift, healRep, err
}

func decodeMapInput[T any](input map[string]any, dst *T) error {
	if len(input) == 0 {
		return nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (p *Pack) attachControlPlaneCanaryAndDrift(app *core.App) {
	// 1. Kubernetes / Load-Balancer /livez & /readyz + Drain operations
	app.Router.Handle(http.MethodGet, "/_packs/ops/livez", p.DrainGate.LivezHandler())
	app.Router.Handle(http.MethodGet, "/_packs/ops/readyz", p.DrainGate.ReadyzHandler())

	app.RegisterOperation("ops.health.livez", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.DrainGate.EvaluateLiveness(), nil
	})
	app.RegisterOperation("ops.health.readyz", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.DrainGate.EvaluateReadiness(), nil
	})
	app.RegisterOperation("ops.health.drain", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		resume, _ := input["resume"].(bool)
		if resume {
			p.DrainGate.Resume()
		} else {
			reason, _ := input["reason"].(string)
			p.DrainGate.BeginDrain(reason)
		}
		return p.DrainGate.EvaluateReadiness(), nil
	})

	// 2. Multi-Window Burn-Rate Canary Rollout operations & HTTP endpoints
	app.RegisterOperation("ops.canary.start", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		var req CanaryStartRequest
		if err := decodeMapInput(input, &req); err != nil {
			return nil, err
		}
		return p.Canaries.Start(req)
	})
	app.RegisterOperation("ops.canary.record", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		var req CanaryOutcomeBatchRequest
		if err := decodeMapInput(input, &req); err != nil {
			return nil, err
		}
		return p.Canaries.RecordAndMaybeEvaluate(req)
	})
	app.RegisterOperation("ops.canary.status", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		svc, _ := input["service_name"].(string)
		return p.Canaries.Status(svc)
	})

	app.Router.Handle(http.MethodPost, "/_packs/ops/canary/start", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CanaryStartRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		st, err := p.Canaries.Start(req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ops/canary/record", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CanaryOutcomeBatchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		st, err := p.Canaries.RecordAndMaybeEvaluate(req)
		if err != nil {
			code := http.StatusUnprocessableEntity
			if errors.Is(err, ErrCanaryServiceNotFound) {
				code = http.StatusNotFound
			}
			_ = rawhttp.JSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}))

	app.Router.Handle(http.MethodGet, "/_packs/ops/canary/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svc := r.URL.Query().Get("service")
		st, err := p.Canaries.Status(svc)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}))

	// 3. Desired-vs-Observed Drift Evaluation & EffectLedger Self-Heal endpoints
	type driftRequest struct {
		Specs []reconcile.ResourceSpec `json:"specs"`
		Heal  bool                     `json:"heal,omitempty"`
	}
	app.RegisterOperation("ops.reconcile.drift", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var req driftRequest
		if err := decodeMapInput(input, &req); err != nil {
			return nil, err
		}
		drift, healRep, err := p.EvaluateAndSelfHealDrift(ctx, req.Specs, req.Heal)
		return map[string]any{"drift": drift, "self_heal": healRep}, err
	})

	app.Router.Handle(http.MethodPost, "/_packs/ops/reconcile/drift", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req driftRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		drift, healRep, err := p.EvaluateAndSelfHealDrift(r.Context(), req.Specs, req.Heal)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "drift": drift, "self_heal": healRep})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"drift": drift, "self_heal": healRep})
	}))
}
