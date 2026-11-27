package control

import (
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// AutoscalerPolicy configures PID + cooldown-stabilized horizontal replica scaling for a workload.
type AutoscalerPolicy struct {
	ScopeID                  string  `json:"scope_id"`
	Enabled                  bool    `json:"enabled"`
	MinReplicas              int     `json:"min_replicas"`
	MaxReplicas              int     `json:"max_replicas"`
	TargetP95LatencyMS       float64 `json:"target_p95_latency_ms"`
	TargetInFlightPerReplica float64 `json:"target_in_flight_per_replica"`
	TargetQueueLag           float64 `json:"target_queue_lag"`
	Kp                       float64 `json:"kp"`
	Ki                       float64 `json:"ki"`
	Kd                       float64 `json:"kd"`
	ScaleUpCooldownSec       int     `json:"scale_up_cooldown_sec"`
	ScaleDownCooldownSec     int     `json:"scale_down_cooldown_sec"`
	MaxStepUp                int     `json:"max_step_up"`
	MaxStepDown              int     `json:"max_step_down"`
}

// WorkloadLoadSample provides live p95 latency, active in-flight concurrency, and queue backlog depth.
type WorkloadLoadSample struct {
	CurrentReplicas int       `json:"current_replicas"`
	P95LatencyMS    float64   `json:"p95_latency_ms"`
	ActiveInFlight  int64     `json:"active_in_flight"`
	QueueLag        int64     `json:"queue_lag"`
	SampledAt       time.Time `json:"sampled_at"`
}

// AutoscaleDecision records one closed-loop PID replica scaling evaluation.
type AutoscaleDecision struct {
	ScopeID                string    `json:"scope_id"`
	Action                 string    `json:"action"` // "scale_out", "scale_in", "hold_cooldown", "steady"
	PreviousReplicas       int       `json:"previous_replicas"`
	DesiredReplicas        int       `json:"desired_replicas"`
	CompositeLoadPct       int       `json:"composite_load_pct"`
	CapacityAllocationPct  int       `json:"capacity_allocation_pct"`
	SmoothedError          float64   `json:"smoothed_error"`
	PIDOutput              float64   `json:"pid_output"`
	DominantSignal         string    `json:"dominant_signal"`
	P95LatencyMS           float64   `json:"p95_latency_ms"`
	ActiveInFlight         int64     `json:"active_in_flight"`
	QueueLag               int64     `json:"queue_lag"`
	Reason                 string    `json:"reason"`
	EvaluatedAt            time.Time `json:"evaluated_at"`
}

type autoscalerSlot struct {
	mu              sync.Mutex
	policy          AutoscalerPolicy
	currentReplicas int
	smoothedRatio   float64
	initialized     bool
	integralErr     float64
	prevErr         float64
	lastScaleUp     time.Time
	lastScaleDown   time.Time
	history         []AutoscaleDecision
}

// ReplicaAutoscalerRegistry coordinates PID + cooldown-stabilized horizontal replica scaling across workloads.
type ReplicaAutoscalerRegistry struct {
	mu     sync.RWMutex
	scopes map[string]*autoscalerSlot
}

// NewReplicaAutoscalerRegistry creates an isolated, zero-goroutine ReplicaAutoscalerRegistry.
func NewReplicaAutoscalerRegistry() *ReplicaAutoscalerRegistry {
	return &ReplicaAutoscalerRegistry{
		scopes: make(map[string]*autoscalerSlot),
	}
}

func normalizeAutoscalerPolicy(pol AutoscalerPolicy) AutoscalerPolicy {
	pol.ScopeID = strings.TrimSpace(pol.ScopeID)
	if pol.MinReplicas < 1 {
		pol.MinReplicas = 1
	}
	if pol.MaxReplicas < pol.MinReplicas {
		pol.MaxReplicas = max(pol.MinReplicas, 6)
	}
	if pol.TargetP95LatencyMS <= 0 {
		pol.TargetP95LatencyMS = 120.0
	}
	if pol.TargetInFlightPerReplica <= 0 {
		pol.TargetInFlightPerReplica = 16.0
	}
	if pol.TargetQueueLag <= 0 {
		pol.TargetQueueLag = 25.0
	}
	if pol.Kp <= 0 {
		pol.Kp = 1.6
	}
	if pol.Ki < 0 {
		pol.Ki = 0.25
	}
	if pol.Kd < 0 {
		pol.Kd = 0.20
	}
	if pol.ScaleUpCooldownSec < 0 {
		pol.ScaleUpCooldownSec = 0
	}
	if pol.ScaleDownCooldownSec < 0 {
		pol.ScaleDownCooldownSec = 0
	}
	if pol.MaxStepUp <= 0 {
		pol.MaxStepUp = 3
	}
	if pol.MaxStepDown <= 0 {
		pol.MaxStepDown = 1
	}
	return pol
}

// ConfigurePolicy installs or updates a workload's PID replica autoscaling policy.
func (r *ReplicaAutoscalerRegistry) ConfigurePolicy(pol AutoscalerPolicy) AutoscalerPolicy {
	pol = normalizeAutoscalerPolicy(pol)
	r.mu.Lock()
	slot := r.scopes[pol.ScopeID]
	if slot == nil {
		slot = &autoscalerSlot{currentReplicas: pol.MinReplicas}
		r.scopes[pol.ScopeID] = slot
	}
	r.mu.Unlock()

	slot.mu.Lock()
	slot.policy = pol
	if slot.currentReplicas < pol.MinReplicas {
		slot.currentReplicas = pol.MinReplicas
	} else if slot.currentReplicas > pol.MaxReplicas {
		slot.currentReplicas = pol.MaxReplicas
	}
	slot.mu.Unlock()
	return pol
}

// EvaluateSample runs one closed-loop PID + asymmetric cooldown stabilization step on sample.
func (r *ReplicaAutoscalerRegistry) EvaluateSample(scopeID string, sample WorkloadLoadSample) AutoscaleDecision {
	now := sample.SampledAt
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	scope := strings.TrimSpace(scopeID)
	r.mu.RLock()
	slot := r.scopes[scope]
	r.mu.RUnlock()
	if slot == nil {
		return AutoscaleDecision{
			ScopeID:          scope,
			Action:           "steady",
			PreviousReplicas: max(1, sample.CurrentReplicas),
			DesiredReplicas:  max(1, sample.CurrentReplicas),
			EvaluatedAt:      now,
		}
	}

	slot.mu.Lock()
	defer slot.mu.Unlock()
	pol := slot.policy
	cur := sample.CurrentReplicas
	if cur <= 0 {
		cur = slot.currentReplicas
	}
	if cur < pol.MinReplicas {
		cur = pol.MinReplicas
	}

	latRatio := sample.P95LatencyMS / pol.TargetP95LatencyMS
	infRatio := (float64(sample.ActiveInFlight) / float64(max(1, cur))) / pol.TargetInFlightPerReplica
	lagRatio := (float64(sample.QueueLag) / float64(max(1, cur))) / pol.TargetQueueLag

	domSignal := "p95_latency"
	rawRatio := latRatio
	if infRatio > rawRatio {
		rawRatio = infRatio
		domSignal = "in_flight_concurrency"
	}
	if lagRatio > rawRatio {
		rawRatio = lagRatio
		domSignal = "queue_lag_backlog"
	}

	// Smooth transient measurement spikes (Kalman-like innovation gain alpha = 0.65)
	if !slot.initialized {
		slot.smoothedRatio = rawRatio
		slot.initialized = true
	} else {
		slot.smoothedRatio = 0.65*rawRatio + 0.35*slot.smoothedRatio
	}

	// Error > 0 means overloaded (need more replicas); Error < 0 means underutilized
	errTerm := slot.smoothedRatio - 1.0
	slot.integralErr = math.Max(-1.5, math.Min(2.5, slot.integralErr+errTerm*0.5))
	derivErr := errTerm - slot.prevErr
	slot.prevErr = errTerm

	pidOut := pol.Kp*errTerm + pol.Ki*slot.integralErr + pol.Kd*derivErr
	rawDelta := 0
	if errTerm > 0.10 {
		rawDelta = max(1, int(math.Ceil(pidOut)))
		if rawDelta > pol.MaxStepUp {
			rawDelta = pol.MaxStepUp
		}
	} else if errTerm < -0.30 && cur > pol.MinReplicas {
		rawDelta = -min(pol.MaxStepDown, max(1, int(math.Floor(-pidOut))))
	}

	desired := cur
	action := "steady"
	reason := "workload within target SLO band"

	if !pol.Enabled {
		reason = "autoscaler paused"
	} else if rawDelta > 0 {
		candidate := min(pol.MaxReplicas, cur+rawDelta)
		if candidate > cur {
			if pol.ScaleUpCooldownSec > 0 && !slot.lastScaleUp.IsZero() && now.Sub(slot.lastScaleUp) < time.Duration(pol.ScaleUpCooldownSec)*time.Second {
				action = "hold_cooldown"
				reason = "scale-out suppressed by stabilization cooldown"
			} else {
				desired = candidate
				action = "scale_out"
				slot.lastScaleUp = now
				reason = "PID scale-out triggered by " + domSignal
			}
		} else {
			reason = "already at max_replicas ceiling"
		}
	} else if rawDelta < 0 {
		candidate := max(pol.MinReplicas, cur+rawDelta)
		if candidate < cur {
			if pol.ScaleDownCooldownSec > 0 && !slot.lastScaleDown.IsZero() && now.Sub(slot.lastScaleDown) < time.Duration(pol.ScaleDownCooldownSec)*time.Second {
				action = "hold_cooldown"
				reason = "scale-in suppressed by conservative downscale cooldown"
			} else {
				desired = candidate
				action = "scale_in"
				slot.lastScaleDown = now
				reason = "PID scale-in after sustained low utilization"
			}
		}
	}

	slot.currentReplicas = desired
	loadPct := max(0, min(300, int(math.Round(slot.smoothedRatio*100.0))))
	capPct := int(math.Round((float64(desired) / float64(max(1, pol.MaxReplicas))) * 100.0))

	dec := AutoscaleDecision{
		ScopeID:               scope,
		Action:                action,
		PreviousReplicas:      cur,
		DesiredReplicas:       desired,
		CompositeLoadPct:      loadPct,
		CapacityAllocationPct: capPct,
		SmoothedError:         math.Round(errTerm*1000) / 1000,
		PIDOutput:             math.Round(pidOut*1000) / 1000,
		DominantSignal:        domSignal,
		P95LatencyMS:          sample.P95LatencyMS,
		ActiveInFlight:        sample.ActiveInFlight,
		QueueLag:              sample.QueueLag,
		Reason:                reason,
		EvaluatedAt:           now,
	}
	slot.history = append([]AutoscaleDecision{dec}, slot.history...)
	if len(slot.history) > 16 {
		slot.history = slot.history[:16]
	}
	return dec
}

// History returns the current replica count and recent closed-loop scaling decisions for scopeID.
func (r *ReplicaAutoscalerRegistry) History(scopeID string) (int, []AutoscaleDecision) {
	r.mu.RLock()
	slot := r.scopes[strings.TrimSpace(scopeID)]
	r.mu.RUnlock()
	if slot == nil {
		return 1, nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.currentReplicas, slices.Clone(slot.history)
}
