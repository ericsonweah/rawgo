package servicemesh

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrInvalidSnapshot    = errors.New("servicemesh: invalid xDS resource snapshot")
	ErrNoMatchingRoute    = errors.New("servicemesh: no matching L7 route")
	ErrNoHealthyEndpoints = errors.New("servicemesh: no healthy endpoints available in cluster")
)

// ============================================================================
// 1. xDS-Style Resource Snapshot, Control Plane & ACK/NACK Validation
// ============================================================================

// EndpointSpec describes a single upstream service instance in a Cluster.
type EndpointSpec struct {
	ID      string            `json:"id"`
	Address string            `json:"address"`
	Weight  int               `json:"weight"`
	Zone    string            `json:"zone,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// OutlierPolicy configures passive health checking and automatic endpoint ejection.
type OutlierPolicy struct {
	Consecutive5xx   int           `json:"consecutive_5xx"`
	BaseEjectionTime time.Duration `json:"base_ejection_time"`
	MaxEjectionTime  time.Duration `json:"max_ejection_time"`
}

// ClusterSpec defines a logical upstream service cluster and its outlier detection policy.
type ClusterSpec struct {
	Name          string         `json:"name"`
	Endpoints     []EndpointSpec `json:"endpoints"`
	OutlierPolicy OutlierPolicy  `json:"outlier_policy"`
}

// WeightedClusterTarget assigns a traffic split weight to an upstream cluster.
type WeightedClusterTarget struct {
	Cluster string `json:"cluster"`
	Weight  int    `json:"weight"`
}

// RouteSpec defines an L7 HTTP/RPC routing rule with weighted destinations, retries, and shadow mirroring.
type RouteSpec struct {
	Name            string                  `json:"name"`
	PathPrefix      string                  `json:"path_prefix"`
	Headers         map[string]string       `json:"headers,omitempty"`
	Targets         []WeightedClusterTarget `json:"targets"`
	MirrorCluster   string                  `json:"mirror_cluster,omitempty"`
	MaxRetries      int                     `json:"max_retries,omitempty"`
	Timeout         time.Duration           `json:"timeout,omitempty"`
}

// ResourceSnapshot is a versioned xDS configuration bundle of Routes and Clusters.
type ResourceSnapshot struct {
	Version   string        `json:"version"`
	Routes    []RouteSpec   `json:"routes"`
	Clusters  []ClusterSpec `json:"clusters"`
	CreatedAt time.Time     `json:"created_at"`
}

// DiscoveryResponse records a sidecar's ACK or NACK response to an xDS ResourceSnapshot push.
type DiscoveryResponse struct {
	NodeID        string    `json:"node_id"`
	Version       string    `json:"version"`
	ACK           bool      `json:"ack"`
	ErrorDetail   string    `json:"error_detail,omitempty"`
	ActiveVersion string    `json:"active_version"`
	Timestamp     time.Time `json:"timestamp"`
}

// ValidateSnapshot verifies referential integrity between routes, weighted targets, mirror clusters, and endpoints.
func ValidateSnapshot(snap ResourceSnapshot) error {
	if strings.TrimSpace(snap.Version) == "" {
		return fmt.Errorf("%w: empty version", ErrInvalidSnapshot)
	}
	clusters := make(map[string]ClusterSpec, len(snap.Clusters))
	for _, c := range snap.Clusters {
		name := strings.TrimSpace(c.Name)
		if name == "" || len(c.Endpoints) == 0 {
			return fmt.Errorf("%w: cluster %q must have at least one endpoint", ErrInvalidSnapshot, name)
		}
		clusters[name] = c
	}
	for _, r := range snap.Routes {
		if strings.TrimSpace(r.PathPrefix) == "" || len(r.Targets) == 0 {
			return fmt.Errorf("%w: route %q missing path_prefix or targets", ErrInvalidSnapshot, r.Name)
		}
		totalWeight := 0
		for _, t := range r.Targets {
			if _, ok := clusters[t.Cluster]; !ok {
				return fmt.Errorf("%w: route %q references unknown cluster %q", ErrInvalidSnapshot, r.Name, t.Cluster)
			}
			if t.Weight < 0 {
				return fmt.Errorf("%w: negative target weight in route %q", ErrInvalidSnapshot, r.Name)
			}
			totalWeight += t.Weight
		}
		if totalWeight <= 0 {
			return fmt.Errorf("%w: route %q target weights must sum to > 0", ErrInvalidSnapshot, r.Name)
		}
		if r.MirrorCluster != "" {
			if _, ok := clusters[r.MirrorCluster]; !ok {
				return fmt.Errorf("%w: route %q references unknown mirror_cluster %q", ErrInvalidSnapshot, r.Name, r.MirrorCluster)
			}
		}
	}
	return nil
}

// ControlPlane manages xDS ResourceSnapshots and pushes updates to registered SidecarProxies.
type ControlPlane struct {
	mu        sync.RWMutex
	snapshots map[string]ResourceSnapshot
	latestVer string
	sidecars  map[string]*SidecarProxy
	history   []DiscoveryResponse
}

// NewControlPlane creates a new xDS-style ControlPlane.
func NewControlPlane() *ControlPlane {
	return &ControlPlane{
		snapshots: make(map[string]ResourceSnapshot),
		sidecars:  make(map[string]*SidecarProxy),
	}
}

// RegisterSidecar attaches a SidecarProxy to receive xDS configuration pushes.
func (cp *ControlPlane) RegisterSidecar(sidecar *SidecarProxy) {
	cp.mu.Lock()
	cp.sidecars[sidecar.nodeID] = sidecar
	latest, hasLatest := cp.snapshots[cp.latestVer]
	cp.mu.Unlock()

	if hasLatest {
		resp := sidecar.ApplySnapshot(latest)
		cp.mu.Lock()
		cp.history = append(cp.history, resp)
		cp.mu.Unlock()
	}
}

// PublishSnapshot stores a ResourceSnapshot and pushes it to all registered sidecars, recording ACK/NACK responses.
func (cp *ControlPlane) PublishSnapshot(snap ResourceSnapshot) []DiscoveryResponse {
	if snap.CreatedAt.IsZero() {
		snap.CreatedAt = time.Now().UTC()
	}
	cp.mu.Lock()
	cp.snapshots[snap.Version] = snap
	sidecars := make([]*SidecarProxy, 0, len(cp.sidecars))
	for _, s := range cp.sidecars {
		sidecars = append(sidecars, s)
	}
	cp.mu.Unlock()

	responses := make([]DiscoveryResponse, 0, len(sidecars))
	allAck := true
	for _, sc := range sidecars {
		resp := sc.ApplySnapshot(snap)
		if !resp.ACK {
			allAck = false
		}
		responses = append(responses, resp)
	}

	cp.mu.Lock()
	if allAck {
		cp.latestVer = snap.Version
	}
	cp.history = append(cp.history, responses...)
	cp.mu.Unlock()
	return responses
}

// DiscoveryHistory returns a copy of all sidecar ACK/NACK responses recorded by the ControlPlane.
func (cp *ControlPlane) DiscoveryHistory() []DiscoveryResponse {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	out := make([]DiscoveryResponse, len(cp.history))
	copy(out, cp.history)
	return out
}

// ============================================================================
// 2. Sidecar Proxy: Peak-EWMA + P2C Load Balancer, Outlier Ejection & Shadowing
// ============================================================================

type endpointRuntime struct {
	spec           EndpointSpec
	mu             sync.Mutex
	ewmaLatencyMs  float64
	inFlight       int64
	consecutive5xx int
	ejectionCount  int
	ejectedUntil   time.Time
}

func (ep *endpointRuntime) isHealthy(now time.Time) bool {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	return now.After(ep.ejectedUntil) || now.Equal(ep.ejectedUntil)
}

func (ep *endpointRuntime) p2cScore() float64 {
	ep.mu.Lock()
	lat := ep.ewmaLatencyMs
	ep.mu.Unlock()
	if lat <= 0 {
		lat = 1.0
	}
	active := float64(atomic.LoadInt64(&ep.inFlight) + 1)
	w := float64(ep.spec.Weight)
	if w <= 0 {
		w = 1.0
	}
	return (lat * active) / w
}

// ShadowMirrorEvent records an asynchronously mirrored shadow request.
type ShadowMirrorEvent struct {
	RouteName      string    `json:"route_name"`
	MirrorCluster  string    `json:"mirror_cluster"`
	MirrorEndpoint string    `json:"mirror_endpoint"`
	Path           string    `json:"path"`
	Timestamp      time.Time `json:"timestamp"`
}

// SidecarProxy is an L7 data-plane proxy executing xDS routes, P2C + Peak-EWMA load balancing,
// outlier ejection, and shadow traffic mirroring.
type SidecarProxy struct {
	mu             sync.RWMutex
	nodeID         string
	activeSnap     ResourceSnapshot
	endpoints      map[string][]*endpointRuntime // clusterName -> runtime endpoints
	outlierConfigs map[string]OutlierPolicy
	rrCounter      uint64
	mirroredEvents []ShadowMirrorEvent
}

// NewSidecarProxy creates a new SidecarProxy for nodeID.
func NewSidecarProxy(nodeID string) *SidecarProxy {
	if strings.TrimSpace(nodeID) == "" {
		nodeID = "sidecar-default"
	}
	return &SidecarProxy{
		nodeID:         strings.TrimSpace(nodeID),
		endpoints:      make(map[string][]*endpointRuntime),
		outlierConfigs: make(map[string]OutlierPolicy),
	}
}

// ApplySnapshot validates snap; if valid, activates it and returns an ACK DiscoveryResponse.
// If invalid, retains the previous last-known-good snapshot and returns a NACK DiscoveryResponse.
func (sp *SidecarProxy) ApplySnapshot(snap ResourceSnapshot) DiscoveryResponse {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	if err := ValidateSnapshot(snap); err != nil {
		return DiscoveryResponse{
			NodeID:        sp.nodeID,
			Version:       snap.Version,
			ACK:           false,
			ErrorDetail:   err.Error(),
			ActiveVersion: sp.activeSnap.Version,
			Timestamp:     time.Now().UTC(),
		}
	}

	newEndpoints := make(map[string][]*endpointRuntime, len(snap.Clusters))
	newOutliers := make(map[string]OutlierPolicy, len(snap.Clusters))
	for _, cl := range snap.Clusters {
		policy := cl.OutlierPolicy
		if policy.Consecutive5xx <= 0 {
			policy.Consecutive5xx = 3
		}
		if policy.BaseEjectionTime <= 0 {
			policy.BaseEjectionTime = 30 * time.Second
		}
		if policy.MaxEjectionTime <= 0 {
			policy.MaxEjectionTime = 5 * time.Minute
		}
		newOutliers[cl.Name] = policy

		// Preserve existing EWMA/ejection state for unchanged endpoint IDs
		prevByID := make(map[string]*endpointRuntime)
		for _, prev := range sp.endpoints[cl.Name] {
			prevByID[prev.spec.ID] = prev
		}

		eps := make([]*endpointRuntime, 0, len(cl.Endpoints))
		for _, epSpec := range cl.Endpoints {
			if existing, ok := prevByID[epSpec.ID]; ok {
				existing.mu.Lock()
				existing.spec = epSpec
				existing.mu.Unlock()
				eps = append(eps, existing)
			} else {
				eps = append(eps, &endpointRuntime{
					spec:          epSpec,
					ewmaLatencyMs: 5.0,
				})
			}
		}
		newEndpoints[cl.Name] = eps
	}

	sp.activeSnap = snap
	sp.endpoints = newEndpoints
	sp.outlierConfigs = newOutliers

	return DiscoveryResponse{
		NodeID:        sp.nodeID,
		Version:       snap.Version,
		ACK:           true,
		ActiveVersion: snap.Version,
		Timestamp:     time.Now().UTC(),
	}
}

// ActiveVersion returns the currently active xDS snapshot version on the sidecar.
func (sp *SidecarProxy) ActiveVersion() string {
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	return sp.activeSnap.Version
}

// SelectEndpoint uses Power-of-Two-Choices (P2C) weighted by Peak-EWMA latency & active load
// to pick a non-ejected endpoint from clusterName at timestamp now.
func (sp *SidecarProxy) SelectEndpoint(clusterName string, now time.Time) (EndpointSpec, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sp.mu.RLock()
	eps := sp.endpoints[strings.TrimSpace(clusterName)]
	sp.mu.RUnlock()

	var healthy []*endpointRuntime
	for _, ep := range eps {
		if ep.isHealthy(now) {
			healthy = append(healthy, ep)
		}
	}
	if len(healthy) == 0 {
		return EndpointSpec{}, fmt.Errorf("%w: %s", ErrNoHealthyEndpoints, clusterName)
	}
	if len(healthy) == 1 {
		return healthy[0].spec, nil
	}
	if len(healthy) == 2 {
		if healthy[0].p2cScore() <= healthy[1].p2cScore() {
			return healthy[0].spec, nil
		}
		return healthy[1].spec, nil
	}

	// Pick two distinct candidates
	i := rand.IntN(len(healthy))
	j := (i + 1 + rand.IntN(len(healthy)-1)) % len(healthy)
	if healthy[i].p2cScore() <= healthy[j].p2cScore() {
		return healthy[i].spec, nil
	}
	return healthy[j].spec, nil
}

// RecordOutcome updates Peak-EWMA latency and evaluates consecutive-5xx outlier detection for endpointID.
// Returns true if the endpoint was ejected by outlier detection.
func (sp *SidecarProxy) RecordOutcome(clusterName, endpointID string, statusCode int, latency time.Duration, now time.Time) bool {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sp.mu.RLock()
	eps := sp.endpoints[strings.TrimSpace(clusterName)]
	policy := sp.outlierConfigs[strings.TrimSpace(clusterName)]
	sp.mu.RUnlock()

	var target *endpointRuntime
	for _, ep := range eps {
		if ep.spec.ID == endpointID {
			target = ep
			break
		}
	}
	if target == nil {
		return false
	}

	target.mu.Lock()
	defer target.mu.Unlock()

	latMs := float64(latency.Microseconds()) / 1000.0
	if latMs <= 0 {
		latMs = 0.5
	}
	// Peak-EWMA update (alpha = 0.3 for fast reaction to latency spikes)
	const alpha = 0.3
	target.ewmaLatencyMs = alpha*latMs + (1.0-alpha)*target.ewmaLatencyMs

	if statusCode >= 500 {
		target.consecutive5xx++
		if policy.Consecutive5xx > 0 && target.consecutive5xx >= policy.Consecutive5xx {
			target.ejectionCount++
			target.consecutive5xx = 0
			mult := time.Duration(math.Pow(2, float64(target.ejectionCount-1)))
			ejectDur := policy.BaseEjectionTime * mult
			if ejectDur > policy.MaxEjectionTime {
				ejectDur = policy.MaxEjectionTime
			}
			target.ejectedUntil = now.Add(ejectDur)
			return true
		}
	} else {
		target.consecutive5xx = 0
	}
	return false
}

// RouteDecision describes the resolved cluster, endpoint, and shadow mirror selected for an L7 request.
type RouteDecision struct {
	RouteName      string       `json:"route_name"`
	ClusterName    string       `json:"cluster_name"`
	Endpoint       EndpointSpec `json:"endpoint"`
	Mirrored       bool         `json:"mirrored"`
	MirrorEndpoint string       `json:"mirror_endpoint,omitempty"`
}

// RouteRequest matches an HTTP request against the active xDS routes, selects a target cluster
// using deterministic weighted splitting, chooses the optimal healthy endpoint via P2C + Peak-EWMA,
// and triggers shadow traffic mirroring if configured on the route.
func (sp *SidecarProxy) RouteRequest(r *http.Request, now time.Time) (RouteDecision, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sp.mu.RLock()
	routes := sp.activeSnap.Routes
	sp.mu.RUnlock()

	var matched *RouteSpec
	for i := range routes {
		rt := &routes[i]
		if !strings.HasPrefix(r.URL.Path, rt.PathPrefix) {
			continue
		}
		headersMatch := true
		for hk, hv := range rt.Headers {
			if r.Header.Get(hk) != hv {
				headersMatch = false
				break
			}
		}
		if headersMatch {
			matched = rt
			break
		}
	}
	if matched == nil {
		return RouteDecision{}, ErrNoMatchingRoute
	}

	// Deterministic weighted cluster selection
	totalWeight := 0
	for _, t := range matched.Targets {
		totalWeight += t.Weight
	}
	seq := atomic.AddUint64(&sp.rrCounter, 1)
	bucket := int((seq - 1) % uint64(totalWeight))
	chosenCluster := matched.Targets[0].Cluster
	acc := 0
	for _, t := range matched.Targets {
		acc += t.Weight
		if bucket < acc {
			chosenCluster = t.Cluster
			break
		}
	}

	ep, err := sp.SelectEndpoint(chosenCluster, now)
	if err != nil {
		return RouteDecision{}, err
	}

	decision := RouteDecision{
		RouteName:   matched.Name,
		ClusterName: chosenCluster,
		Endpoint:    ep,
	}

	if matched.MirrorCluster != "" {
		if mirrorEP, mErr := sp.SelectEndpoint(matched.MirrorCluster, now); mErr == nil {
			decision.Mirrored = true
			decision.MirrorEndpoint = mirrorEP.Address
			sp.mu.Lock()
			sp.mirroredEvents = append(sp.mirroredEvents, ShadowMirrorEvent{
				RouteName:      matched.Name,
				MirrorCluster:  matched.MirrorCluster,
				MirrorEndpoint: mirrorEP.Address,
				Path:           r.URL.Path,
				Timestamp:      now,
			})
			sp.mu.Unlock()
		}
	}
	return decision, nil
}

// MirroredEvents returns a copy of all shadow traffic mirror events emitted by the sidecar.
func (sp *SidecarProxy) MirroredEvents() []ShadowMirrorEvent {
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	out := make([]ShadowMirrorEvent, len(sp.mirroredEvents))
	copy(out, sp.mirroredEvents)
	return out
}
