package servicemesh

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrInvalidSnapshot    = errors.New("servicemesh: invalid xDS resource snapshot")
	ErrNoMatchingRoute    = errors.New("servicemesh: no matching L7 route")
	ErrNoHealthyEndpoints = errors.New("servicemesh: no healthy endpoints available in cluster")
	ErrClusterOverloaded  = errors.New("servicemesh: upstream cluster max in-flight exceeded")
)

// DefaultMaxMirrorHistory is the default circular ring buffer capacity for recorded ShadowMirrorEvents.
const DefaultMaxMirrorHistory = 256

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

// ClusterSpec defines a logical upstream service cluster, its outlier policy, and optional bulkhead limit.
type ClusterSpec struct {
	Name          string         `json:"name"`
	Endpoints     []EndpointSpec `json:"endpoints"`
	OutlierPolicy OutlierPolicy  `json:"outlier_policy"`
	MaxInFlight   int            `json:"max_in_flight,omitempty"`
}

// WeightedClusterTarget assigns a traffic split weight to an upstream cluster.
type WeightedClusterTarget struct {
	Cluster string `json:"cluster"`
	Weight  int    `json:"weight"`
}

// RouteSpec defines an L7 HTTP/RPC routing rule with weighted destinations, retries, and shadow mirroring.
type RouteSpec struct {
	Name          string                  `json:"name"`
	PathPrefix    string                  `json:"path_prefix"`
	Headers       map[string]string       `json:"headers,omitempty"`
	Targets       []WeightedClusterTarget `json:"targets"`
	MirrorCluster string                  `json:"mirror_cluster,omitempty"`
	MaxRetries    int                     `json:"max_retries,omitempty"`
	Timeout       time.Duration           `json:"timeout,omitempty"`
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

// ControlPlaneStats summarizes ControlPlane snapshot and ACK/NACK telemetry.
type ControlPlaneStats struct {
	LatestVersion      string `json:"latest_version"`
	SnapshotCount      int    `json:"snapshot_count"`
	RegisteredSidecars int    `json:"registered_sidecars"`
	TotalResponses     int    `json:"total_responses"`
	ACKCount           int    `json:"ack_count"`
	NACKCount          int    `json:"nack_count"`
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
		if c.MaxInFlight < 0 {
			return fmt.Errorf("%w: cluster %q has negative max_in_flight", ErrInvalidSnapshot, name)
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
	notifyCh  chan struct{}
}

// NewControlPlane creates a new xDS-style ControlPlane.
func NewControlPlane() *ControlPlane {
	return &ControlPlane{
		snapshots: make(map[string]ResourceSnapshot),
		sidecars:  make(map[string]*SidecarProxy),
		notifyCh:  make(chan struct{}),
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
	if cp.notifyCh != nil {
		close(cp.notifyCh)
	}
	cp.notifyCh = make(chan struct{})
	cp.mu.Unlock()
	return responses
}

// RecordDiscoveryResponse records a remote sidecar's ACK/NACK DiscoveryResponse in the ControlPlane history.
func (cp *ControlPlane) RecordDiscoveryResponse(resp DiscoveryResponse) {
	if resp.Timestamp.IsZero() {
		resp.Timestamp = time.Now().UTC()
	}
	cp.mu.Lock()
	cp.history = append(cp.history, resp)
	cp.mu.Unlock()
}

// LatestSnapshot returns the latest active ResourceSnapshot on the ControlPlane, if any.
func (cp *ControlPlane) LatestSnapshot() (ResourceSnapshot, bool) {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	if cp.latestVer == "" {
		return ResourceSnapshot{}, false
	}
	snap, ok := cp.snapshots[cp.latestVer]
	return snap, ok
}

// DiscoveryHistory returns a copy of all sidecar ACK/NACK responses recorded by the ControlPlane.
func (cp *ControlPlane) DiscoveryHistory() []DiscoveryResponse {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	out := make([]DiscoveryResponse, len(cp.history))
	copy(out, cp.history)
	return out
}

// Stats returns point-in-time snapshot and ACK/NACK counters for the ControlPlane.
func (cp *ControlPlane) Stats() ControlPlaneStats {
	cp.mu.RLock()
	defer cp.mu.RUnlock()
	ackCount := 0
	nackCount := 0
	for i := range cp.history {
		if cp.history[i].ACK {
			ackCount++
		} else {
			nackCount++
		}
	}
	return ControlPlaneStats{
		LatestVersion:      cp.latestVer,
		SnapshotCount:      len(cp.snapshots),
		RegisteredSidecars: len(cp.sidecars),
		TotalResponses:     len(cp.history),
		ACKCount:           ackCount,
		NACKCount:          nackCount,
	}
}

// ============================================================================
// 2. Sidecar Proxy: Lock-Free Peak-EWMA + P2C, Outlier Ejection & Ring Buffer
// ============================================================================

type endpointRuntime struct {
	specPtr          atomic.Pointer[EndpointSpec]
	ewmaLatencyBits  atomic.Uint64
	inFlight         atomic.Int64
	ejectedUntilNano atomic.Int64
	consecutive5xx   atomic.Int64
	ejectionCount    atomic.Int64
}

func newEndpointRuntime(spec EndpointSpec) *endpointRuntime {
	ep := &endpointRuntime{}
	specCopy := spec
	ep.specPtr.Store(&specCopy)
	ep.ewmaLatencyBits.Store(math.Float64bits(5.0))
	return ep
}

func (ep *endpointRuntime) isHealthyNano(nowNano int64) bool {
	until := ep.ejectedUntilNano.Load()
	return until == 0 || nowNano >= until
}

func (ep *endpointRuntime) p2cScore() float64 {
	lat := math.Float64frombits(ep.ewmaLatencyBits.Load())
	if lat <= 0 {
		lat = 1.0
	}
	active := float64(ep.inFlight.Load() + 1)
	spec := ep.specPtr.Load()
	w := float64(spec.Weight)
	if w <= 0 {
		w = 1.0
	}
	return (lat * active) / w
}

type clusterRuntime struct {
	name          string
	endpoints     []*endpointRuntime
	outlierPolicy OutlierPolicy
	maxInFlight   int
	inFlight      *atomic.Int64
}

type headerMatcher struct {
	canonicalKey string
	value        string
}

type compiledRoute struct {
	spec        RouteSpec
	declIndex   int
	headers     []headerMatcher
	totalWeight int
}

type compiledMeshState struct {
	snap     ResourceSnapshot
	clusters map[string]*clusterRuntime
	routes   []compiledRoute
}

// ShadowMirrorEvent records an asynchronously mirrored shadow request.
type ShadowMirrorEvent struct {
	RouteName      string    `json:"route_name"`
	MirrorCluster  string    `json:"mirror_cluster"`
	MirrorEndpoint string    `json:"mirror_endpoint"`
	Path           string    `json:"path"`
	Timestamp      time.Time `json:"timestamp"`
}

// SidecarStats reports point-in-time data-plane counters and active configuration version.
type SidecarStats struct {
	RequestsTotal         uint64 `json:"requests_total"`
	UpstreamErrorsTotal   uint64 `json:"upstream_errors_total"`
	RetriesTotal          uint64 `json:"retries_total"`
	OutlierEjectionsTotal uint64 `json:"outlier_ejections_total"`
	OverloadRejectsTotal  uint64 `json:"overload_rejects_total"`
	ShadowDispatchedTotal uint64 `json:"shadow_dispatched_total"`
	ShadowDroppedTotal    uint64 `json:"shadow_dropped_total"`
	ActiveVersion         string `json:"active_version"`
}

// SidecarProxy is an L7 data-plane proxy executing xDS routes, lock-free P2C + Peak-EWMA load balancing,
// outlier ejection, bulkhead enforcement, active health probing, and bounded shadow traffic mirroring.
type SidecarProxy struct {
	mu       sync.Mutex
	nodeID   string
	state    atomic.Pointer[compiledMeshState]
	rrCounter atomic.Uint64

	// Bounded circular ring buffer for mirrored events
	mirrorMu         sync.RWMutex
	maxMirrorHistory int
	mirrorRing       []ShadowMirrorEvent
	mirrorWriteIdx   int
	mirrorCount      int

	// Data-plane telemetry counters
	requestsTotal         atomic.Uint64
	upstreamErrorsTotal   atomic.Uint64
	retriesTotal          atomic.Uint64
	outlierEjectionsTotal atomic.Uint64
	overloadRejectsTotal  atomic.Uint64
	shadowDispatchedTotal atomic.Uint64
	shadowDroppedTotal    atomic.Uint64

	// Default pooled HTTP transport & background task coordination
	defaultTransportOnce sync.Once
	defaultTransport     *http.Transport
	defaultHandlerOnce   sync.Once
	defaultHandler       http.Handler
	defaultShadowSem     chan struct{}

	closeMu        sync.RWMutex
	closed         bool
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc
	proberCancel   context.CancelFunc
	bgWg           sync.WaitGroup
}

// NewSidecarProxy creates a new SidecarProxy for nodeID.
func NewSidecarProxy(nodeID string) *SidecarProxy {
	if strings.TrimSpace(nodeID) == "" {
		nodeID = "sidecar-default"
	}
	sCtx, sCancel := context.WithCancel(context.Background())
	sp := &SidecarProxy{
		nodeID:           strings.TrimSpace(nodeID),
		maxMirrorHistory: DefaultMaxMirrorHistory,
		defaultShadowSem: make(chan struct{}, DefaultMaxShadowConcurrency),
		shutdownCtx:      sCtx,
		shutdownCancel:   sCancel,
	}
	sp.state.Store(&compiledMeshState{
		clusters: make(map[string]*clusterRuntime),
	})
	return sp
}

// SetMaxMirrorHistory configures the bounded circular ring buffer capacity for ShadowMirrorEvents.
func (sp *SidecarProxy) SetMaxMirrorHistory(maxEvents int) {
	if maxEvents <= 0 {
		maxEvents = DefaultMaxMirrorHistory
	}
	sp.mirrorMu.Lock()
	existing := sp.mirroredEventsLocked()
	newRing := make([]ShadowMirrorEvent, maxEvents)
	if len(existing) > maxEvents {
		existing = existing[len(existing)-maxEvents:]
	}
	copy(newRing, existing)
	sp.mirrorRing = newRing
	sp.mirrorCount = len(existing)
	sp.mirrorWriteIdx = len(existing) % maxEvents
	sp.maxMirrorHistory = maxEvents
	sp.mirrorMu.Unlock()
}

// ApplySnapshot validates snap; if valid, compiles and activates it atomically and returns an ACK DiscoveryResponse.
// If invalid, retains the previous last-known-good snapshot and returns a NACK DiscoveryResponse.
func (sp *SidecarProxy) ApplySnapshot(snap ResourceSnapshot) DiscoveryResponse {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	prevState := sp.state.Load()
	prevVersion := ""
	if prevState != nil {
		prevVersion = prevState.snap.Version
	}

	if err := ValidateSnapshot(snap); err != nil {
		return DiscoveryResponse{
			NodeID:        sp.nodeID,
			Version:       snap.Version,
			ACK:           false,
			ErrorDetail:   err.Error(),
			ActiveVersion: prevVersion,
			Timestamp:     time.Now().UTC(),
		}
	}

	newClusters := make(map[string]*clusterRuntime, len(snap.Clusters))
	for _, cl := range snap.Clusters {
		clName := strings.TrimSpace(cl.Name)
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

		var prevCluster *clusterRuntime
		if prevState != nil {
			prevCluster = prevState.clusters[clName]
		}

		prevByID := make(map[string]*endpointRuntime)
		var clInFlight *atomic.Int64
		if prevCluster != nil {
			clInFlight = prevCluster.inFlight
			for _, prevEP := range prevCluster.endpoints {
				prevByID[prevEP.specPtr.Load().ID] = prevEP
			}
		}
		if clInFlight == nil {
			clInFlight = &atomic.Int64{}
		}

		eps := make([]*endpointRuntime, 0, len(cl.Endpoints))
		for _, epSpec := range cl.Endpoints {
			if existing, ok := prevByID[epSpec.ID]; ok {
				specCopy := epSpec
				existing.specPtr.Store(&specCopy)
				eps = append(eps, existing)
			} else {
				eps = append(eps, newEndpointRuntime(epSpec))
			}
		}

		newClusters[clName] = &clusterRuntime{
			name:          clName,
			endpoints:     eps,
			outlierPolicy: policy,
			maxInFlight:   cl.MaxInFlight,
			inFlight:      clInFlight,
		}
	}

	compiledRoutes := make([]compiledRoute, len(snap.Routes))
	for idx, rt := range snap.Routes {
		var hdrs []headerMatcher
		if len(rt.Headers) > 0 {
			hdrs = make([]headerMatcher, 0, len(rt.Headers))
			for k, v := range rt.Headers {
				hdrs = append(hdrs, headerMatcher{
					canonicalKey: http.CanonicalHeaderKey(k),
					value:        v,
				})
			}
			slices.SortFunc(hdrs, func(a, b headerMatcher) int {
				return cmp.Compare(a.canonicalKey, b.canonicalKey)
			})
		}
		totalWeight := 0
		for _, t := range rt.Targets {
			totalWeight += t.Weight
		}
		compiledRoutes[idx] = compiledRoute{
			spec:        rt,
			declIndex:   idx,
			headers:     hdrs,
			totalWeight: totalWeight,
		}
	}

	// Sort compiled routes: longest PathPrefix first, then more header matchers, then declaration order.
	slices.SortFunc(compiledRoutes, func(a, b compiledRoute) int {
		if len(a.spec.PathPrefix) != len(b.spec.PathPrefix) {
			if len(a.spec.PathPrefix) > len(b.spec.PathPrefix) {
				return -1
			}
			return 1
		}
		if len(a.headers) != len(b.headers) {
			if len(a.headers) > len(b.headers) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.declIndex, b.declIndex)
	})

	sp.state.Store(&compiledMeshState{
		snap:     snap,
		clusters: newClusters,
		routes:   compiledRoutes,
	})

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
	st := sp.state.Load()
	if st == nil {
		return ""
	}
	return st.snap.Version
}

// Stats returns a snapshot of the sidecar's atomic data-plane counters and active version.
func (sp *SidecarProxy) Stats() SidecarStats {
	return SidecarStats{
		RequestsTotal:         sp.requestsTotal.Load(),
		UpstreamErrorsTotal:   sp.upstreamErrorsTotal.Load(),
		RetriesTotal:          sp.retriesTotal.Load(),
		OutlierEjectionsTotal: sp.outlierEjectionsTotal.Load(),
		OverloadRejectsTotal:  sp.overloadRejectsTotal.Load(),
		ShadowDispatchedTotal: sp.shadowDispatchedTotal.Load(),
		ShadowDroppedTotal:    sp.shadowDroppedTotal.Load(),
		ActiveVersion:         sp.ActiveVersion(),
	}
}

func lookupCluster(st *compiledMeshState, clusterName string) *clusterRuntime {
	if st == nil {
		return nil
	}
	if cl, ok := st.clusters[clusterName]; ok {
		return cl
	}
	trimmed := strings.TrimSpace(clusterName)
	if trimmed != clusterName {
		return st.clusters[trimmed]
	}
	return nil
}

func selectEndpointFromCluster(cl *clusterRuntime, clusterName string, nowNano int64) (*endpointRuntime, EndpointSpec, error) {
	if cl == nil || len(cl.endpoints) == 0 {
		return nil, EndpointSpec{}, fmt.Errorf("%w: %s", ErrNoHealthyEndpoints, clusterName)
	}
	eps := cl.endpoints
	n := len(eps)

	if n == 1 {
		if eps[0].isHealthyNano(nowNano) {
			return eps[0], *eps[0].specPtr.Load(), nil
		}
		return nil, EndpointSpec{}, fmt.Errorf("%w: %s", ErrNoHealthyEndpoints, clusterName)
	}

	if n == 2 {
		h0 := eps[0].isHealthyNano(nowNano)
		h1 := eps[1].isHealthyNano(nowNano)
		if h0 && h1 {
			if eps[0].p2cScore() <= eps[1].p2cScore() {
				return eps[0], *eps[0].specPtr.Load(), nil
			}
			return eps[1], *eps[1].specPtr.Load(), nil
		}
		if h0 {
			return eps[0], *eps[0].specPtr.Load(), nil
		}
		if h1 {
			return eps[1], *eps[1].specPtr.Load(), nil
		}
		return nil, EndpointSpec{}, fmt.Errorf("%w: %s", ErrNoHealthyEndpoints, clusterName)
	}

	// Index-based P2C fast path (0 heap allocations)
	i := rand.IntN(n)
	j := (i + 1 + rand.IntN(n-1)) % n
	hi := eps[i].isHealthyNano(nowNano)
	hj := eps[j].isHealthyNano(nowNano)
	if hi && hj {
		if eps[i].p2cScore() <= eps[j].p2cScore() {
			return eps[i], *eps[i].specPtr.Load(), nil
		}
		return eps[j], *eps[j].specPtr.Load(), nil
	}

	// Fallback linear scan starting at random index i if one or both sampled endpoints are ejected
	var first, second *endpointRuntime
	for k := 0; k < n; k++ {
		cand := eps[(i+k)%n]
		if cand.isHealthyNano(nowNano) {
			if first == nil {
				first = cand
			} else {
				second = cand
				break
			}
		}
	}
	if first == nil {
		return nil, EndpointSpec{}, fmt.Errorf("%w: %s", ErrNoHealthyEndpoints, clusterName)
	}
	if second == nil || first.p2cScore() <= second.p2cScore() {
		return first, *first.specPtr.Load(), nil
	}
	return second, *second.specPtr.Load(), nil
}

// SelectEndpoint uses lock-free Power-of-Two-Choices (P2C) weighted by Peak-EWMA latency & active load
// to pick a non-ejected endpoint from clusterName at timestamp now in 0 heap allocations.
func (sp *SidecarProxy) SelectEndpoint(clusterName string, now time.Time) (EndpointSpec, error) {
	if now.IsZero() {
		now = time.Now()
	}
	st := sp.state.Load()
	cl := lookupCluster(st, clusterName)
	_, spec, err := selectEndpointFromCluster(cl, clusterName, now.UnixNano())
	return spec, err
}

// RecordOutcome updates Peak-EWMA latency atomically and evaluates consecutive-5xx outlier detection for endpointID.
// Returns true if the endpoint was ejected by outlier detection.
func (sp *SidecarProxy) RecordOutcome(clusterName, endpointID string, statusCode int, latency time.Duration, now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	st := sp.state.Load()
	cl := lookupCluster(st, clusterName)
	if cl == nil {
		return false
	}

	var target *endpointRuntime
	for _, ep := range cl.endpoints {
		if ep.specPtr.Load().ID == endpointID {
			target = ep
			break
		}
	}
	if target == nil {
		return false
	}

	latMs := float64(latency.Microseconds()) / 1000.0
	if latMs <= 0 {
		latMs = 0.5
	}
	const alpha = 0.3
	for {
		oldBits := target.ewmaLatencyBits.Load()
		oldLat := math.Float64frombits(oldBits)
		newLat := alpha*latMs + (1.0-alpha)*oldLat
		if target.ewmaLatencyBits.CompareAndSwap(oldBits, math.Float64bits(newLat)) {
			break
		}
	}

	policy := cl.outlierPolicy
	if statusCode >= 500 || statusCode < 100 {
		sp.upstreamErrorsTotal.Add(1)
		c5xx := target.consecutive5xx.Add(1)
		if policy.Consecutive5xx > 0 && int(c5xx) >= policy.Consecutive5xx {
			if target.consecutive5xx.CompareAndSwap(c5xx, 0) {
				ejCount := target.ejectionCount.Add(1)
				shift := ejCount - 1
				if shift < 0 {
					shift = 0
				} else if shift > 30 {
					shift = 30
				}
				ejectDur := policy.BaseEjectionTime * time.Duration(1<<uint(shift))
				if ejectDur <= 0 || ejectDur > policy.MaxEjectionTime {
					ejectDur = policy.MaxEjectionTime
				}
				target.ejectedUntilNano.Store(now.Add(ejectDur).UnixNano())
				sp.outlierEjectionsTotal.Add(1)
				return true
			}
		}
	} else {
		target.consecutive5xx.Store(0)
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

func (sp *SidecarProxy) matchRouteAndCluster(st *compiledMeshState, r *http.Request) (*compiledRoute, string, error) {
	if st == nil || len(st.routes) == 0 {
		return nil, "", ErrNoMatchingRoute
	}
	reqPath := ""
	if r.URL != nil {
		reqPath = r.URL.Path
	}

	var matched *compiledRoute
	for i := range st.routes {
		rt := &st.routes[i]
		if !strings.HasPrefix(reqPath, rt.spec.PathPrefix) {
			continue
		}
		headersMatch := true
		for j := range rt.headers {
			hm := &rt.headers[j]
			var got string
			if vals := r.Header[hm.canonicalKey]; len(vals) > 0 {
				got = vals[0]
			}
			if got != hm.value {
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
		return nil, "", ErrNoMatchingRoute
	}

	seq := sp.rrCounter.Add(1)
	bucket := int((seq - 1) % uint64(matched.totalWeight))
	chosenCluster := matched.spec.Targets[0].Cluster
	acc := 0
	for i := range matched.spec.Targets {
		t := &matched.spec.Targets[i]
		acc += t.Weight
		if bucket < acc {
			chosenCluster = t.Cluster
			break
		}
	}
	return matched, chosenCluster, nil
}

func (sp *SidecarProxy) recordMirrorEvent(ev ShadowMirrorEvent) {
	sp.mirrorMu.Lock()
	capN := sp.maxMirrorHistory
	if capN <= 0 {
		capN = DefaultMaxMirrorHistory
	}
	if len(sp.mirrorRing) != capN {
		sp.mirrorRing = make([]ShadowMirrorEvent, capN)
		sp.mirrorWriteIdx = 0
		sp.mirrorCount = 0
	}
	sp.mirrorRing[sp.mirrorWriteIdx] = ev
	sp.mirrorWriteIdx = (sp.mirrorWriteIdx + 1) % capN
	if sp.mirrorCount < capN {
		sp.mirrorCount++
	}
	sp.mirrorMu.Unlock()
}

// RouteRequest matches an HTTP request against compiled xDS routes (longest prefix first),
// selects a target cluster using deterministic weighted splitting, chooses the optimal healthy
// endpoint via lock-free P2C + Peak-EWMA, and records shadow traffic mirroring if configured.
func (sp *SidecarProxy) RouteRequest(r *http.Request, now time.Time) (RouteDecision, error) {
	if now.IsZero() {
		now = time.Now()
	}
	nowNano := now.UnixNano()
	st := sp.state.Load()

	matched, chosenCluster, err := sp.matchRouteAndCluster(st, r)
	if err != nil {
		return RouteDecision{}, err
	}

	cl := lookupCluster(st, chosenCluster)
	_, epSpec, err := selectEndpointFromCluster(cl, chosenCluster, nowNano)
	if err != nil {
		return RouteDecision{}, err
	}

	decision := RouteDecision{
		RouteName:   matched.spec.Name,
		ClusterName: chosenCluster,
		Endpoint:    epSpec,
	}

	if matched.spec.MirrorCluster != "" {
		mirrorCl := lookupCluster(st, matched.spec.MirrorCluster)
		if _, mirrorEP, mErr := selectEndpointFromCluster(mirrorCl, matched.spec.MirrorCluster, nowNano); mErr == nil {
			decision.Mirrored = true
			decision.MirrorEndpoint = mirrorEP.Address
			reqPath := ""
			if r.URL != nil {
				reqPath = r.URL.Path
			}
			sp.recordMirrorEvent(ShadowMirrorEvent{
				RouteName:      matched.spec.Name,
				MirrorCluster:  matched.spec.MirrorCluster,
				MirrorEndpoint: mirrorEP.Address,
				Path:           reqPath,
				Timestamp:      now,
			})
		}
	}
	return decision, nil
}

func (sp *SidecarProxy) mirroredEventsLocked() []ShadowMirrorEvent {
	if sp.mirrorCount == 0 || len(sp.mirrorRing) == 0 {
		return nil
	}
	out := make([]ShadowMirrorEvent, sp.mirrorCount)
	capN := len(sp.mirrorRing)
	if sp.mirrorCount < capN {
		copy(out, sp.mirrorRing[:sp.mirrorCount])
		return out
	}
	tailLen := capN - sp.mirrorWriteIdx
	copy(out, sp.mirrorRing[sp.mirrorWriteIdx:])
	copy(out[tailLen:], sp.mirrorRing[:sp.mirrorWriteIdx])
	return out
}

// MirroredEvents returns a chronological copy of recorded shadow mirror events (bounded by MaxMirrorHistory).
func (sp *SidecarProxy) MirroredEvents() []ShadowMirrorEvent {
	sp.mirrorMu.RLock()
	defer sp.mirrorMu.RUnlock()
	return sp.mirroredEventsLocked()
}

// Shutdown stops active health probers, cancels and drains in-flight shadow mirror requests
// within ctx's deadline, and closes idle pooled upstream connections.
func (sp *SidecarProxy) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sp.closeMu.Lock()
	if !sp.closed {
		sp.closed = true
		pCancel := sp.proberCancel
		sCancel := sp.shutdownCancel
		sp.proberCancel = nil
		sp.shutdownCancel = nil
		sp.closeMu.Unlock()
		if pCancel != nil {
			pCancel()
		}
		if sCancel != nil {
			sCancel()
		}
	} else {
		sp.closeMu.Unlock()
	}

	doneCh := make(chan struct{})
	go func() {
		sp.bgWg.Wait()
		close(doneCh)
	}()

	var waitErr error
	select {
	case <-doneCh:
	case <-ctx.Done():
		waitErr = ctx.Err()
	}

	if sp.defaultTransport != nil {
		sp.defaultTransport.CloseIdleConnections()
	}
	return waitErr
}

// Close stops active health probers, cancels and drains in-flight bounded shadow mirror requests,
// and closes idle pooled upstream connections.
func (sp *SidecarProxy) Close() error {
	return sp.Shutdown(context.Background())
}
