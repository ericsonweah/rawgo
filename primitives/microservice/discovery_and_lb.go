package microservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EndpointInstance represents a single discoverable instance of a microservice.
type EndpointInstance struct {
	ID             string            `json:"id"`
	ServiceName    string            `json:"service_name"`
	Version        string            `json:"version"`
	Addr           string            `json:"addr"` // e.g. "http://127.0.0.1:8081"
	Weight         int               `json:"weight"`
	Healthy        bool              `json:"healthy"`
	Zone           string            `json:"zone,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	LastHeartbeat  time.Time         `json:"last_heartbeat"`
	TTL            time.Duration     `json:"ttl"`
	ActiveRequests atomic.Int64      `json:"-"`
}

// IsExpired reports whether the instance's heartbeat TTL has elapsed as of now.
func (e *EndpointInstance) IsExpired(now time.Time) bool {
	if e == nil {
		return true
	}
	if e.TTL <= 0 || e.LastHeartbeat.IsZero() {
		return false
	}
	return now.Sub(e.LastHeartbeat) > e.TTL
}

// Clone returns a copy of EndpointInstance preserving its current ActiveRequests count.
func (e *EndpointInstance) Clone() *EndpointInstance {
	if e == nil {
		return nil
	}
	var meta map[string]string
	if len(e.Metadata) > 0 {
		meta = make(map[string]string, len(e.Metadata))
		for k, v := range e.Metadata {
			meta[k] = v
		}
	}
	cp := &EndpointInstance{
		ID:            e.ID,
		ServiceName:   e.ServiceName,
		Version:       e.Version,
		Addr:          e.Addr,
		Weight:        e.Weight,
		Healthy:       e.Healthy,
		Zone:          e.Zone,
		Metadata:      meta,
		LastHeartbeat: e.LastHeartbeat,
		TTL:           e.TTL,
	}
	cp.ActiveRequests.Store(e.ActiveRequests.Load())
	return cp
}

// Resolver resolves healthy EndpointInstances for a logical serviceName.
type Resolver interface {
	Resolve(ctx context.Context, serviceName string) ([]*EndpointInstance, error)
}

// ServiceRegistry extends Resolver with dynamic instance registration, heartbeating, and deregistration.
type ServiceRegistry interface {
	Resolver
	Register(ctx context.Context, inst *EndpointInstance) error
	Deregister(ctx context.Context, serviceName, instanceID string) error
	Heartbeat(ctx context.Context, serviceName, instanceID string) error
}

// ============================================================================
// 1. StaticResolver
// ============================================================================

// StaticResolver resolves services from an explicit static endpoint table.
type StaticResolver struct {
	mu        sync.RWMutex
	endpoints map[string][]*EndpointInstance
}

// NewStaticResolver creates a StaticResolver from a map of serviceName -> base URLs (e.g. `"http://127.0.0.1:9001"`).
func NewStaticResolver(routes map[string][]string) *StaticResolver {
	sr := &StaticResolver{
		endpoints: make(map[string][]*EndpointInstance, len(routes)),
	}
	for svc, addrs := range routes {
		sr.SetServiceEndpoints(svc, addrs...)
	}
	return sr
}

// SetServiceEndpoints updates the static endpoint URLs for serviceName.
func (sr *StaticResolver) SetServiceEndpoints(serviceName string, addrs ...string) {
	svc := strings.TrimSpace(serviceName)
	list := make([]*EndpointInstance, 0, len(addrs))
	for i, a := range addrs {
		clean := strings.TrimRight(strings.TrimSpace(a), "/")
		if clean == "" {
			continue
		}
		list = append(list, &EndpointInstance{
			ID:          fmt.Sprintf("%s-static-%d", svc, i+1),
			ServiceName: svc,
			Version:     "v1",
			Addr:        clean,
			Weight:      1,
			Healthy:     true,
			Zone:        "local",
		})
	}
	sr.mu.Lock()
	sr.endpoints[svc] = list
	sr.mu.Unlock()
}

// Resolve returns all healthy static instances for serviceName.
func (sr *StaticResolver) Resolve(ctx context.Context, serviceName string) ([]*EndpointInstance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sr.mu.RLock()
	list := sr.endpoints[strings.TrimSpace(serviceName)]
	var out []*EndpointInstance
	for _, inst := range list {
		if inst.Healthy {
			out = append(out, inst)
		}
	}
	sr.mu.RUnlock()
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: service %q", ErrNoHealthyEndpoints, serviceName)
	}
	return out, nil
}

// ============================================================================
// 2. InMemoryRegistry + HTTP Registry Server/Client
// ============================================================================

// InMemoryRegistry provides a dynamic, health-aware, TTL-expiring service registry
// that also implements `http.Handler` so remote processes can register and discover over HTTP.
type InMemoryRegistry struct {
	mu        sync.RWMutex
	services  map[string]map[string]*EndpointInstance // serviceName -> instanceID -> instance
	nowFunc   func() time.Time
}

// NewInMemoryRegistry creates a new dynamic InMemoryRegistry.
func NewInMemoryRegistry() *InMemoryRegistry {
	return &InMemoryRegistry{
		services: make(map[string]map[string]*EndpointInstance),
		nowFunc:  time.Now,
	}
}

// Register adds or updates an EndpointInstance in the registry.
func (r *InMemoryRegistry) Register(ctx context.Context, inst *EndpointInstance) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if inst == nil || strings.TrimSpace(inst.ServiceName) == "" || strings.TrimSpace(inst.Addr) == "" {
		return errors.New("microservice: Register requires ServiceName and Addr")
	}
	svc := strings.TrimSpace(inst.ServiceName)
	id := strings.TrimSpace(inst.ID)
	if id == "" {
		id = svc + "-" + inst.Addr
	}
	now := r.nowFunc().UTC()
	cp := inst.Clone()
	cp.ID = id
	cp.ServiceName = svc
	cp.Addr = strings.TrimRight(strings.TrimSpace(inst.Addr), "/")
	if cp.Weight <= 0 {
		cp.Weight = 1
	}
	cp.LastHeartbeat = now

	r.mu.Lock()
	if r.services[svc] == nil {
		r.services[svc] = make(map[string]*EndpointInstance)
	}
	// Preserve existing ActiveRequests if re-registering same instance ID
	if prev, ok := r.services[svc][id]; ok {
		cp.ActiveRequests.Store(prev.ActiveRequests.Load())
	}
	r.services[svc][id] = cp
	r.mu.Unlock()
	return nil
}

// Deregister removes an instance from the registry.
func (r *InMemoryRegistry) Deregister(ctx context.Context, serviceName, instanceID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	svc := strings.TrimSpace(serviceName)
	id := strings.TrimSpace(instanceID)
	r.mu.Lock()
	if m := r.services[svc]; m != nil {
		delete(m, id)
		if len(m) == 0 {
			delete(r.services, svc)
		}
	}
	r.mu.Unlock()
	return nil
}

// Heartbeat refreshes the LastHeartbeat timestamp and marks the instance healthy.
func (r *InMemoryRegistry) Heartbeat(ctx context.Context, serviceName, instanceID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	svc := strings.TrimSpace(serviceName)
	id := strings.TrimSpace(instanceID)
	now := r.nowFunc().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.services[svc]
	if m == nil || m[id] == nil {
		return fmt.Errorf("microservice: instance %q of service %q not registered", id, svc)
	}
	m[id].LastHeartbeat = now
	m[id].Healthy = true
	return nil
}

// SetInstanceHealth explicitly marks a registered instance as healthy or unhealthy.
func (r *InMemoryRegistry) SetInstanceHealth(serviceName, instanceID string, healthy bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.services[strings.TrimSpace(serviceName)]; m != nil {
		if inst := m[strings.TrimSpace(instanceID)]; inst != nil {
			inst.Healthy = healthy
		}
	}
}

// PruneStale removes all instances whose TTL has expired as of now and returns the count removed.
func (r *InMemoryRegistry) PruneStale(now time.Time) int {
	if now.IsZero() {
		now = r.nowFunc().UTC()
	}
	removed := 0
	r.mu.Lock()
	for svc, m := range r.services {
		for id, inst := range m {
			if inst.IsExpired(now) {
				delete(m, id)
				removed++
			}
		}
		if len(m) == 0 {
			delete(r.services, svc)
		}
	}
	r.mu.Unlock()
	return removed
}

// Resolve returns all healthy, non-expired EndpointInstances for serviceName sorted by ID.
func (r *InMemoryRegistry) Resolve(ctx context.Context, serviceName string) ([]*EndpointInstance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	svc := strings.TrimSpace(serviceName)
	now := r.nowFunc().UTC()

	r.mu.RLock()
	m := r.services[svc]
	var out []*EndpointInstance
	for _, inst := range m {
		if inst.Healthy && !inst.IsExpired(now) {
			out = append(out, inst)
		}
	}
	r.mu.RUnlock()

	if len(out) == 0 {
		return nil, fmt.Errorf("%w: service %q", ErrNoHealthyEndpoints, svc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// StartHealthProber launches a background loop that probes `/_ms/readyz` on all registered instances
// and updates their Healthy status until ctx is canceled.
func (r *InMemoryRegistry) StartHealthProber(ctx context.Context, interval time.Duration, client *http.Client) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.probeAllOnce(ctx, client)
			}
		}
	}()
}

func (r *InMemoryRegistry) probeAllOnce(ctx context.Context, client *http.Client) {
	r.mu.RLock()
	var targets []*EndpointInstance
	for _, m := range r.services {
		for _, inst := range m {
			targets = append(targets, inst.Clone())
		}
	}
	r.mu.RUnlock()

	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.Addr+"/_ms/readyz", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			r.SetInstanceHealth(t.ServiceName, t.ID, false)
			continue
		}
		_ = resp.Body.Close()
		r.SetInstanceHealth(t.ServiceName, t.ID, resp.StatusCode == http.StatusOK)
	}
}

// ServeHTTP exposes the InMemoryRegistry over HTTP:
//   - POST /register
//   - POST /heartbeat
//   - POST /deregister
//   - GET  /resolve?service=<name>
func (r *InMemoryRegistry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	switch {
	case req.Method == http.MethodPost && req.URL.Path == "/register":
		var inst EndpointInstance
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&inst); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if err := r.Register(req.Context(), &inst); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "registered"})

	case req.Method == http.MethodPost && req.URL.Path == "/heartbeat":
		var body struct {
			ServiceName string `json:"service_name"`
			InstanceID  string `json:"instance_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 16<<10)).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := r.Heartbeat(req.Context(), body.ServiceName, body.InstanceID); err != nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})

	case req.Method == http.MethodPost && req.URL.Path == "/deregister":
		var body struct {
			ServiceName string `json:"service_name"`
			InstanceID  string `json:"instance_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 16<<10)).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = r.Deregister(req.Context(), body.ServiceName, body.InstanceID)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "deregistered"})

	case req.Method == http.MethodGet && req.URL.Path == "/resolve":
		svc := req.URL.Query().Get("service")
		list, err := r.Resolve(req.Context(), svc)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(list)

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// HTTPRegistryClient implements ServiceRegistry over HTTP against a remote InMemoryRegistry server.
type HTTPRegistryClient struct {
	baseURL string
	client  *http.Client
}

// NewHTTPRegistryClient creates a client for a remote HTTP ServiceRegistry.
func NewHTTPRegistryClient(baseURL string, client *http.Client) *HTTPRegistryClient {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPRegistryClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  client,
	}
}

func (c *HTTPRegistryClient) Register(ctx context.Context, inst *EndpointInstance) error {
	raw, err := json.Marshal(inst)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/register", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("microservice: registry register status %d", resp.StatusCode)
	}
	return nil
}

func (c *HTTPRegistryClient) Heartbeat(ctx context.Context, serviceName, instanceID string) error {
	raw, _ := json.Marshal(map[string]string{"service_name": serviceName, "instance_id": instanceID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/heartbeat", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("microservice: registry heartbeat status %d", resp.StatusCode)
	}
	return nil
}

func (c *HTTPRegistryClient) Deregister(ctx context.Context, serviceName, instanceID string) error {
	raw, _ := json.Marshal(map[string]string{"service_name": serviceName, "instance_id": instanceID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/deregister", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func (c *HTTPRegistryClient) Resolve(ctx context.Context, serviceName string) ([]*EndpointInstance, error) {
	u := c.baseURL + "/resolve?service=" + url.QueryEscape(serviceName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: service %q", ErrNoHealthyEndpoints, serviceName)
	}
	var list []*EndpointInstance
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%w: service %q", ErrNoHealthyEndpoints, serviceName)
	}
	return list, nil
}

// ============================================================================
// 3. DNSResolver (Native DNS Host / Port Resolution with Refresh Cache)
// ============================================================================

// DNSResolver resolves service names via Go's native `net.Resolver` (with configurable scheme, port, and cache TTL).
type DNSResolver struct {
	Scheme      string
	DefaultPort int
	CacheTTL    time.Duration
	LookupHost  func(ctx context.Context, host string) ([]string, error)

	mu    sync.RWMutex
	cache map[string]dnsCacheEntry
}

type dnsCacheEntry struct {
	instances []*EndpointInstance
	expiresAt time.Time
}

// NewDNSResolver creates a DNSResolver with a default 10s cache TTL.
func NewDNSResolver(scheme string, defaultPort int, cacheTTL time.Duration) *DNSResolver {
	if strings.TrimSpace(scheme) == "" {
		scheme = "http"
	}
	if defaultPort <= 0 {
		defaultPort = 8080
	}
	if cacheTTL <= 0 {
		cacheTTL = 10 * time.Second
	}
	return &DNSResolver{
		Scheme:      scheme,
		DefaultPort: defaultPort,
		CacheTTL:    cacheTTL,
		LookupHost:  net.DefaultResolver.LookupHost,
		cache:       make(map[string]dnsCacheEntry),
	}
}

// Resolve resolves serviceName via DNS A/AAAA records (returning cached results or stale-if-error fallback).
func (d *DNSResolver) Resolve(ctx context.Context, serviceName string) ([]*EndpointInstance, error) {
	host := strings.TrimSpace(serviceName)
	port := d.DefaultPort
	if h, pStr, err := net.SplitHostPort(host); err == nil {
		host = h
		if p, perr := strconv.Atoi(pStr); perr == nil && p > 0 {
			port = p
		}
	}
	now := time.Now().UTC()
	d.mu.RLock()
	entry, ok := d.cache[serviceName]
	d.mu.RUnlock()
	if ok && now.Before(entry.expiresAt) && len(entry.instances) > 0 {
		return entry.instances, nil
	}

	lookupFn := d.LookupHost
	if lookupFn == nil {
		lookupFn = net.DefaultResolver.LookupHost
	}
	addrs, err := lookupFn(ctx, host)
	if err != nil || len(addrs) == 0 {
		// Stale-if-error fallback
		if ok && len(entry.instances) > 0 {
			return entry.instances, nil
		}
		return nil, fmt.Errorf("%w: DNS lookup for %q failed: %v", ErrNoHealthyEndpoints, serviceName, err)
	}

	list := make([]*EndpointInstance, 0, len(addrs))
	for i, ip := range addrs {
		hostPort := net.JoinHostPort(ip, strconv.Itoa(port))
		list = append(list, &EndpointInstance{
			ID:          fmt.Sprintf("%s-dns-%d", serviceName, i+1),
			ServiceName: serviceName,
			Version:     "v1",
			Addr:        d.Scheme + "://" + hostPort,
			Weight:      1,
			Healthy:     true,
		})
	}
	d.mu.Lock()
	d.cache[serviceName] = dnsCacheEntry{
		instances: list,
		expiresAt: now.Add(d.CacheTTL),
	}
	d.mu.Unlock()
	return list, nil
}

// ============================================================================
// Load Balancing Strategies
// ============================================================================

// LoadBalancer selects one EndpointInstance from a non-empty candidate slice.
type LoadBalancer interface {
	Select(serviceName string, candidates []*EndpointInstance) (*EndpointInstance, error)
}

// 1. RoundRobinBalancer distributes requests evenly using lock-free atomic counters.
type RoundRobinBalancer struct {
	mu       sync.RWMutex
	counters map[string]*atomic.Uint64
}

// NewRoundRobinBalancer creates a RoundRobinBalancer.
func NewRoundRobinBalancer() *RoundRobinBalancer {
	return &RoundRobinBalancer{
		counters: make(map[string]*atomic.Uint64),
	}
}

func (b *RoundRobinBalancer) Select(serviceName string, candidates []*EndpointInstance) (*EndpointInstance, error) {
	if len(candidates) == 0 {
		return nil, ErrNoHealthyEndpoints
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	b.mu.RLock()
	ctr, ok := b.counters[serviceName]
	b.mu.RUnlock()
	if !ok {
		b.mu.Lock()
		if ctr, ok = b.counters[serviceName]; !ok {
			ctr = &atomic.Uint64{}
			b.counters[serviceName] = ctr
		}
		b.mu.Unlock()
	}
	idx := (ctr.Add(1) - 1) % uint64(len(candidates))
	return candidates[idx], nil
}

// 2. WeightedRoundRobinBalancer implements smooth weighted round-robin selection based on `EndpointInstance.Weight`.
type WeightedRoundRobinBalancer struct {
	mu      sync.Mutex
	weights map[string]map[string]int // serviceName -> instanceID -> currentWeight
}

// NewWeightedRoundRobinBalancer creates a smooth WeightedRoundRobinBalancer.
func NewWeightedRoundRobinBalancer() *WeightedRoundRobinBalancer {
	return &WeightedRoundRobinBalancer{
		weights: make(map[string]map[string]int),
	}
}

func (b *WeightedRoundRobinBalancer) Select(serviceName string, candidates []*EndpointInstance) (*EndpointInstance, error) {
	if len(candidates) == 0 {
		return nil, ErrNoHealthyEndpoints
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	cwMap := b.weights[serviceName]
	if cwMap == nil {
		cwMap = make(map[string]int, len(candidates))
		b.weights[serviceName] = cwMap
	}

	totalWeight := 0
	var best *EndpointInstance
	bestCW := 0
	for i, inst := range candidates {
		w := inst.Weight
		if w <= 0 {
			w = 1
		}
		totalWeight += w
		cw := cwMap[inst.ID] + w
		cwMap[inst.ID] = cw
		if i == 0 || cw > bestCW {
			best = inst
			bestCW = cw
		}
	}
	if best != nil {
		cwMap[best.ID] -= totalWeight
	}
	return best, nil
}

// 3. LeastLoadedBalancer chooses the instance with the fewest in-flight ActiveRequests,
// breaking ties via round-robin to prevent thundering herds on newly idle instances.
type LeastLoadedBalancer struct {
	rr *RoundRobinBalancer
}

// NewLeastLoadedBalancer creates a LeastLoadedBalancer.
func NewLeastLoadedBalancer() *LeastLoadedBalancer {
	return &LeastLoadedBalancer{rr: NewRoundRobinBalancer()}
}

func (b *LeastLoadedBalancer) Select(serviceName string, candidates []*EndpointInstance) (*EndpointInstance, error) {
	if len(candidates) == 0 {
		return nil, ErrNoHealthyEndpoints
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	startInst, _ := b.rr.Select(serviceName, candidates)
	startIdx := 0
	for i, c := range candidates {
		if c == startInst {
			startIdx = i
			break
		}
	}

	var best *EndpointInstance
	var bestLoad int64
	n := len(candidates)
	for offset := 0; offset < n; offset++ {
		inst := candidates[(startIdx+offset)%n]
		load := inst.ActiveRequests.Load()
		if offset == 0 || load < bestLoad {
			best = inst
			bestLoad = load
		}
	}
	return best, nil
}

// 4. RandomBalancer selects an instance pseudo-randomly using a lock-free atomic xorshift64* state.
type RandomBalancer struct {
	state atomic.Uint64
}

// NewRandomBalancer creates a lock-free RandomBalancer.
func NewRandomBalancer(seed uint64) *RandomBalancer {
	if seed == 0 {
		seed = uint64(time.Now().UnixNano()) | 1
	}
	rb := &RandomBalancer{}
	rb.state.Store(seed)
	return rb
}

func (b *RandomBalancer) Select(_ string, candidates []*EndpointInstance) (*EndpointInstance, error) {
	if len(candidates) == 0 {
		return nil, ErrNoHealthyEndpoints
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	for {
		old := b.state.Load()
		x := old
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		if b.state.CompareAndSwap(old, x) {
			idx := (x * 0x2545F4914F6CDD1D) % uint64(len(candidates))
			return candidates[idx], nil
		}
	}
}

// 5. ZoneAwareBalancer prefers healthy instances in localZone before falling back to cross-zone instances.
type ZoneAwareBalancer struct {
	localZone string
	inner     LoadBalancer
}

// NewZoneAwareBalancer wraps inner with local-zone affinity.
func NewZoneAwareBalancer(localZone string, inner LoadBalancer) *ZoneAwareBalancer {
	if inner == nil {
		inner = NewRoundRobinBalancer()
	}
	return &ZoneAwareBalancer{
		localZone: strings.TrimSpace(localZone),
		inner:     inner,
	}
}

func (b *ZoneAwareBalancer) Select(serviceName string, candidates []*EndpointInstance) (*EndpointInstance, error) {
	if len(candidates) == 0 {
		return nil, ErrNoHealthyEndpoints
	}
	if b.localZone != "" {
		var local []*EndpointInstance
		for _, c := range candidates {
			if strings.EqualFold(c.Zone, b.localZone) {
				local = append(local, c)
			}
		}
		if len(local) > 0 {
			return b.inner.Select(serviceName, local)
		}
	}
	return b.inner.Select(serviceName, candidates)
}
