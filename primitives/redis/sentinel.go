package redis

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SentinelOptions configures high-availability Redis Sentinel discovery and failover.
type SentinelOptions struct {
	// MasterName is the monitored primary group name (e.g., "mymaster").
	MasterName string
	// SentinelAddrs lists one or more Sentinel host:port endpoints.
	SentinelAddrs []string

	// Optional dedicated credentials and TLS for Sentinel nodes (distinct from data nodes).
	SentinelUsername  string
	SentinelPassword  string
	SentinelTLSConfig *tls.Config

	// NodeOptions configures the pooled data-node *Client instances for Primary and Replicas.
	NodeOptions Options

	// ReplicaReads routes demonstrably read-only commands across discovered healthy replicas,
	// automatically falling back to the primary if no healthy replicas are available.
	ReplicaReads bool

	// MaxFailoverRetries bounds topology refresh + reroute attempts on READONLY/dial errors (default 3).
	MaxFailoverRetries int

	// DisablePubSubWatch disables background +switch-master Sentinel Pub/Sub push monitoring.
	DisablePubSubWatch bool

	// OnFailover is invoked whenever the active primary address changes.
	OnFailover func(oldAddr, newAddr string)
}

// SentinelTopologySnapshot reports the currently discovered Sentinel topology.
type SentinelTopologySnapshot struct {
	MasterName   string   `json:"master_name"`
	PrimaryAddr  string   `json:"primary_addr"`
	ReplicaAddrs []string `json:"replica_addrs"`
	Failovers    uint64   `json:"failovers"`
	LastRefresh  time.Time `json:"last_refresh"`
}

// SentinelClient provides Sentinel-backed primary/replica discovery, ROLE validation,
// +switch-master Pub/Sub failover detection, and automatic controlled reconnection.
// It embeds Commands so all typed Redis operations work identically to *Client.
type SentinelClient struct {
	Commands
	opts SentinelOptions

	mu           sync.RWMutex
	primaryAddr  string
	primary      *Client
	replicaAddrs []string
	replicas     []*Client
	lastRefresh  time.Time
	closed       bool

	refreshMu sync.Mutex // Serializes concurrent topology refreshes
	rrCounter atomic.Uint64
	failovers atomic.Uint64

	watchOnce sync.Once
	stopCh    chan struct{}
	watchDone chan struct{}
}

// NewSentinelClient creates a SentinelClient without opening network connections at construction time.
// Call Connect(ctx) to discover and validate the initial primary eagerly, or execute commands directly.
func NewSentinelClient(opts SentinelOptions) *SentinelClient {
	if opts.MaxFailoverRetries <= 0 {
		opts.MaxFailoverRetries = 3
	}
	sc := &SentinelClient{
		opts:      opts,
		stopCh:    make(chan struct{}),
		watchDone: make(chan struct{}),
	}
	sc.Commands = Commands{exec: sc}
	return sc
}

// Connect discovers the current primary (verifying ROLE == master), discovers replicas if configured,
// and starts background +switch-master failover monitoring (unless DisablePubSubWatch is true).
func (sc *SentinelClient) Connect(ctx context.Context) error {
	if strings.TrimSpace(sc.opts.MasterName) == "" || len(sc.opts.SentinelAddrs) == 0 {
		return fmt.Errorf("%w: SentinelOptions requires MasterName and SentinelAddrs", ErrMasterDown)
	}
	if err := sc.RefreshTopology(ctx); err != nil {
		return err
	}
	sc.ensureWatchStarted()
	return nil
}

// Topology returns a point-in-time snapshot of the discovered primary, replicas, and failover count.
func (sc *SentinelClient) Topology() SentinelTopologySnapshot {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	reps := make([]string, len(sc.replicaAddrs))
	copy(reps, sc.replicaAddrs)
	return SentinelTopologySnapshot{
		MasterName:   sc.opts.MasterName,
		PrimaryAddr:  sc.primaryAddr,
		ReplicaAddrs: reps,
		Failovers:    sc.failovers.Load(),
		LastRefresh:  sc.lastRefresh,
	}
}

// PrimaryClient returns the active pooled *Client for the current Redis primary, discovering it if needed.
func (sc *SentinelClient) PrimaryClient(ctx context.Context) (*Client, error) {
	sc.mu.RLock()
	if sc.closed {
		sc.mu.RUnlock()
		return nil, ErrClosed
	}
	p := sc.primary
	sc.mu.RUnlock()
	if p != nil {
		return p, nil
	}
	if err := sc.RefreshTopology(ctx); err != nil {
		return nil, err
	}
	sc.ensureWatchStarted()
	sc.mu.RLock()
	p = sc.primary
	sc.mu.RUnlock()
	if p == nil {
		return nil, ErrMasterDown
	}
	return p, nil
}

// Do executes a command against the Sentinel-managed deployment, routing writes to the verified
// primary (and optionally read-only commands to replicas) while handling controlled failover.
func (sc *SentinelClient) Do(ctx context.Context, args ...any) (Value, error) {
	return sc.DoTimeout(ctx, 0, args...)
}

// DoTimeout executes a command with a per-call socket read timeout override.
func (sc *SentinelClient) DoTimeout(ctx context.Context, readTimeout time.Duration, args ...any) (Value, error) {
	if len(args) == 0 {
		return Value{}, fmt.Errorf("%w: empty command", ErrProtocol)
	}
	cmdName := strings.ToUpper(fmt.Sprint(args[0]))
	useReplica := sc.opts.ReplicaReads && isReadOnlyIdempotentCommand(cmdName)

	maxAttempts := sc.opts.MaxFailoverRetries
	var lastErr error

	for attempt := 0; attempt <= maxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleepWithJitter(ctx, attempt, 25*time.Millisecond, 300*time.Millisecond); err != nil {
				return Value{}, err
			}
			_ = sc.RefreshTopology(ctx)
		}

		if useReplica {
			if rep := sc.pickReplica(); rep != nil {
				v, err := rep.DoTimeout(ctx, readTimeout, args...)
				if err == nil {
					return v, nil
				}
				if _, isRE := AsRedisError(err); isRE && !IsLoadingOrBusyError(err) {
					return v, err
				}
				// Replica failed or loading; fall through seamlessly to Primary!
			}
		}

		prim, err := sc.PrimaryClient(ctx)
		if err != nil {
			lastErr = err
			continue
		}

		v, err := prim.DoTimeout(ctx, readTimeout, args...)
		if err == nil {
			return v, nil
		}
		lastErr = err

		// READONLY / MASTERDOWN is a server-side pre-execution rejection on a demoted primary:
		// zero state mutation occurred, so refreshing topology and rerouting to the new primary is safe!
		if IsReadOnlyError(err) || IsLoadingOrBusyError(err) {
			continue
		}
		// Never retry ambiguous post-write errors on non-idempotent commands!
		if IsAmbiguousOutcome(err) {
			return Value{}, err
		}
		if _, isRE := AsRedisError(err); isRE {
			return v, err
		}
		if !isRetryableNetError(err) || !isReadOnlyIdempotentCommand(cmdName) {
			return Value{}, err
		}
	}
	return Value{}, lastErr
}

// Subscribe opens a Pub/Sub session against the current Sentinel-discovered primary.
func (sc *SentinelClient) Subscribe(ctx context.Context, channels ...string) (*PubSub, error) {
	prim, err := sc.PrimaryClient(ctx)
	if err != nil {
		return nil, err
	}
	return prim.Subscribe(ctx, channels...)
}

// RefreshTopology queries Sentinels for the current primary and replicas, verifies primary ROLE == "master",
// and swaps node connection pools atomically on failover.
func (sc *SentinelClient) RefreshTopology(ctx context.Context) error {
	sc.refreshMu.Lock()
	defer sc.refreshMu.Unlock()

	sc.mu.RLock()
	if sc.closed {
		sc.mu.RUnlock()
		return ErrClosed
	}
	sc.mu.RUnlock()

	var discoveredPrimary string
	var discoveredReplicas []string
	var lastErr error

	for _, sAddr := range sc.opts.SentinelAddrs {
		sClient := sc.newSentinelNodeClient(sAddr)
		pAddr, err := sc.queryPrimaryFromSentinel(ctx, sClient)
		if err != nil {
			_ = sClient.Close()
			lastErr = err
			continue
		}
		if sc.opts.ReplicaReads {
			discoveredReplicas, _ = sc.queryReplicasFromSentinel(ctx, sClient)
		}
		_ = sClient.Close()

		// Verify the candidate primary actually reports ROLE == "master" (split-brain defense!)
		candClient := sc.newDataNodeClient(pAddr, false)
		roleInfo, rErr := candClient.Role(ctx)
		if rErr != nil {
			_ = candClient.Close()
			lastErr = rErr
			continue
		}
		if roleInfo.Role != "master" {
			_ = candClient.Close()
			lastErr = fmt.Errorf("%w: sentinel candidate %s reported role %q instead of master", ErrMasterDown, pAddr, roleInfo.Role)
			continue
		}
		discoveredPrimary = pAddr
		sc.installTopology(discoveredPrimary, candClient, discoveredReplicas)
		return nil
	}

	if lastErr != nil {
		return fmt.Errorf("%w: %v", ErrMasterDown, lastErr)
	}
	return ErrMasterDown
}

func (sc *SentinelClient) installTopology(newPrimaryAddr string, verifiedClient *Client, newReplicaAddrs []string) {
	var toClose []*Client
	var oldPrimaryAddr string
	failedOver := false

	sc.mu.Lock()
	if sc.closed {
		sc.mu.Unlock()
		_ = verifiedClient.Close()
		return
	}

	oldPrimaryAddr = sc.primaryAddr
	if sc.primary != nil && sc.primaryAddr == newPrimaryAddr {
		// Same primary address; keep warm existing pool and close temporary verification client
		toClose = append(toClose, verifiedClient)
	} else {
		if sc.primary != nil {
			toClose = append(toClose, sc.primary)
			failedOver = true
		}
		sc.primaryAddr = newPrimaryAddr
		sc.primary = verifiedClient
	}

	if sc.opts.ReplicaReads {
		oldRepMap := make(map[string]*Client, len(sc.replicas))
		for i, addr := range sc.replicaAddrs {
			if i < len(sc.replicas) {
				oldRepMap[addr] = sc.replicas[i]
			}
		}
		nextReps := make([]*Client, 0, len(newReplicaAddrs))
		nextAddrs := make([]string, 0, len(newReplicaAddrs))
		for _, rAddr := range newReplicaAddrs {
			if rAddr == newPrimaryAddr {
				continue
			}
			nextAddrs = append(nextAddrs, rAddr)
			if existing, ok := oldRepMap[rAddr]; ok {
				nextReps = append(nextReps, existing)
				delete(oldRepMap, rAddr)
			} else {
				nextReps = append(nextReps, sc.newDataNodeClient(rAddr, true))
			}
		}
		for _, stale := range oldRepMap {
			toClose = append(toClose, stale)
		}
		sc.replicaAddrs = nextAddrs
		sc.replicas = nextReps
	}
	sc.lastRefresh = time.Now()
	sc.mu.Unlock()

	for _, c := range toClose {
		_ = c.Close()
	}

	if failedOver {
		sc.failovers.Add(1)
		if sc.opts.OnFailover != nil {
			sc.opts.OnFailover(oldPrimaryAddr, newPrimaryAddr)
		}
	}
}

func (sc *SentinelClient) pickReplica() *Client {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if len(sc.replicas) == 0 {
		return nil
	}
	idx := sc.rrCounter.Add(1) - 1
	return sc.replicas[int(idx%uint64(len(sc.replicas)))]
}

func (sc *SentinelClient) newSentinelNodeClient(addr string) *Client {
	return NewClient(Options{
		Addr:         addr,
		Username:     sc.opts.SentinelUsername,
		Password:     sc.opts.SentinelPassword,
		TLSConfig:    sc.opts.SentinelTLSConfig,
		Protocol:     2, // Sentinel speaks RESP2 across Redis versions
		MaxConns:     2,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
		MaxRetries:   -1,
	})
}

func (sc *SentinelClient) newDataNodeClient(addr string, isReplica bool) *Client {
	o := sc.opts.NodeOptions
	o.Addr = addr
	if isReplica {
		// Note: standalone Redis replicas don't require READONLY (that's Cluster), so keep ReadOnly=false
		o.ReadOnly = false
	}
	return NewClient(o)
}

func (sc *SentinelClient) queryPrimaryFromSentinel(ctx context.Context, sClient *Client) (string, error) {
	v, err := sClient.Do(ctx, "SENTINEL", "get-master-addr-by-name", sc.opts.MasterName)
	if err != nil {
		return "", err
	}
	if v.IsNull() {
		return "", fmt.Errorf("sentinel unknown master %q", sc.opts.MasterName)
	}
	parts, err := v.AsStringSlice()
	if err != nil || len(parts) < 2 {
		return "", fmt.Errorf("invalid sentinel master address reply")
	}
	return net.JoinHostPort(parts[0], parts[1]), nil
}

func (sc *SentinelClient) queryReplicasFromSentinel(ctx context.Context, sClient *Client) ([]string, error) {
	v, err := sClient.Do(ctx, "SENTINEL", "replicas", sc.opts.MasterName)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	var addrs []string
	for _, elem := range vals {
		m, err := elem.AsStringMap()
		if err != nil {
			continue
		}
		flags := m["flags"]
		if strings.Contains(flags, "s_down") || strings.Contains(flags, "o_down") || strings.Contains(flags, "disconnected") {
			continue
		}
		if linkStatus := m["master-link-status"]; linkStatus != "" && linkStatus != "ok" {
			continue
		}
		if roleRep := m["role-reported"]; roleRep != "" && roleRep != "slave" && roleRep != "replica" {
			continue
		}
		ip, port := m["ip"], m["port"]
		if ip != "" && port != "" {
			addrs = append(addrs, net.JoinHostPort(ip, port))
		}
	}
	return addrs, nil
}

func (sc *SentinelClient) ensureWatchStarted() {
	if sc.opts.DisablePubSubWatch || len(sc.opts.SentinelAddrs) == 0 {
		return
	}
	sc.watchOnce.Do(func() {
		go sc.watchSwitchMasterLoop()
	})
}

func (sc *SentinelClient) watchSwitchMasterLoop() {
	defer close(sc.watchDone)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-sc.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	idx := 0
	for {
		if ctx.Err() != nil {
			return
		}
		sAddr := sc.opts.SentinelAddrs[idx%len(sc.opts.SentinelAddrs)]
		idx++

		sClient := sc.newSentinelNodeClient(sAddr)
		ps, err := sClient.NewPubSub(ctx, PubSubOptions{DisableAutoReconnect: true})
		if err != nil {
			_ = sClient.Close()
			if sleepWithJitter(ctx, 1, 100*time.Millisecond, time.Second) != nil {
				return
			}
			continue
		}

		if err := ps.Subscribe(ctx, "+switch-master"); err != nil {
			_ = ps.Close()
			_ = sClient.Close()
			if sleepWithJitter(ctx, 1, 100*time.Millisecond, time.Second) != nil {
				return
			}
			continue
		}

		psClosed := false
		for !psClosed {
			select {
			case <-sc.stopCh:
				_ = ps.Close()
				_ = sClient.Close()
				return
			case msg, ok := <-ps.Channel():
				if !ok {
					psClosed = true
					break
				}
				// Payload format: "<master-name> <old-ip> <old-port> <new-ip> <new-port>"
				fields := strings.Fields(msg.Payload)
				if len(fields) >= 5 && fields[0] == sc.opts.MasterName {
					refCtx, refCancel := context.WithTimeout(ctx, 5*time.Second)
					_ = sc.RefreshTopology(refCtx)
					refCancel()
				}
			}
		}
		_ = ps.Close()
		_ = sClient.Close()
	}
}

// Close stops Sentinel Pub/Sub watchers and closes all Primary and Replica connection pools.
func (sc *SentinelClient) Close() error {
	sc.mu.Lock()
	if sc.closed {
		sc.mu.Unlock()
		return nil
	}
	sc.closed = true
	prim := sc.primary
	sc.primary = nil
	reps := sc.replicas
	sc.replicas = nil
	close(sc.stopCh)
	sc.mu.Unlock()

	started := true
	sc.watchOnce.Do(func() {
		started = false
		close(sc.watchDone)
	})
	if started {
		<-sc.watchDone
	}

	var firstErr error
	if prim != nil {
		if err := prim.Close(); err != nil {
			firstErr = err
		}
	}
	for _, r := range reps {
		if err := r.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
