package redis

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// NumClusterSlots is the fixed hash-slot space of Redis Cluster.
const NumClusterSlots = 16384

// Precomputed XMODEM CRC16 lookup table (polynomial 0x1021) per Redis Cluster specification.
var crc16Tab = [256]uint16{
	0x0000, 0x1021, 0x2042, 0x3063, 0x4084, 0x50a5, 0x60c6, 0x70e7,
	0x8108, 0x9129, 0xa14a, 0xb16b, 0xc18c, 0xd1ad, 0xe1ce, 0xf1ef,
	0x1231, 0x0210, 0x3273, 0x2252, 0x52b5, 0x4294, 0x72f7, 0x62d6,
	0x9339, 0x8318, 0xb37b, 0xa35a, 0xd3bd, 0xc39c, 0xf3ff, 0xe3de,
	0x2462, 0x3443, 0x0420, 0x1401, 0x64e6, 0x74c7, 0x44a4, 0x5485,
	0xa56a, 0xb54b, 0x8528, 0x9509, 0xe5ee, 0xf5cf, 0xc5ac, 0xd58d,
	0x3653, 0x2672, 0x1611, 0x0630, 0x76d7, 0x66f6, 0x5695, 0x46b4,
	0xb75b, 0xa77a, 0x9719, 0x8738, 0xf7df, 0xe7fe, 0xd79d, 0xc7bc,
	0x48c4, 0x58e5, 0x6886, 0x78a7, 0x0840, 0x1861, 0x2802, 0x3823,
	0xc9cc, 0xd9ed, 0xe98e, 0xf9af, 0x8948, 0x9969, 0xa90a, 0xb92b,
	0x5af5, 0x4ad4, 0x7ab7, 0x6a96, 0x1a71, 0x0a50, 0x3a33, 0x2a12,
	0xdbfd, 0xcbdc, 0xfbbf, 0xeb9e, 0x9b79, 0x8b58, 0xbb3b, 0xab1a,
	0x6ca6, 0x7c87, 0x4ce4, 0x5cc5, 0x2c22, 0x3c03, 0x0c60, 0x1c41,
	0xedae, 0xfd8f, 0xcdec, 0xddcd, 0xad2a, 0xbd0b, 0x8d68, 0x9d49,
	0x7e97, 0x6eb6, 0x5ed5, 0x4ef4, 0x3e13, 0x2e32, 0x1e51, 0x0e70,
	0xff9f, 0xefbe, 0xdfdd, 0xcffc, 0xbf1b, 0xaf3a, 0x9f59, 0x8f78,
	0x9188, 0x81a9, 0xb1ca, 0xa1eb, 0xd10c, 0xc12d, 0xf14e, 0xe16f,
	0x1080, 0x00a1, 0x30c2, 0x20e3, 0x5004, 0x4025, 0x7046, 0x6067,
	0x83b9, 0x9398, 0xa3fb, 0xb3da, 0xc33d, 0xd31c, 0xe37f, 0xf35e,
	0x02b1, 0x1290, 0x22f3, 0x32d2, 0x4235, 0x5214, 0x6277, 0x7256,
	0xb5ea, 0xa5cb, 0x95a8, 0x8589, 0xf56e, 0xe54f, 0xd52c, 0xc50d,
	0x34e2, 0x24c3, 0x14a0, 0x0481, 0x7466, 0x6447, 0x5424, 0x4405,
	0xa7db, 0xb7fa, 0x8799, 0x97b8, 0xe75f, 0xf77e, 0xc71d, 0xd73c,
	0x26d3, 0x36f2, 0x0691, 0x16b0, 0x6657, 0x7676, 0x4615, 0x5634,
	0xd94c, 0xc96d, 0xf90e, 0xe92f, 0x99c8, 0x89e9, 0xb98a, 0xa9ab,
	0x5844, 0x4865, 0x7806, 0x6827, 0x18c0, 0x08e1, 0x3882, 0x28a3,
	0xcb7d, 0xdb5c, 0xeb3f, 0xfb1e, 0x8bf9, 0x9bd8, 0xabbb, 0xbb9a,
	0x4a75, 0x5a54, 0x6a37, 0x7a16, 0x0af1, 0x1ad0, 0x2ab3, 0x3a92,
	0xfd2e, 0xed0f, 0xdd6c, 0xcd4d, 0xbdaa, 0xad8b, 0x9de8, 0x8dc9,
	0x7c26, 0x6c07, 0x5c64, 0x4c45, 0x3ca2, 0x2c83, 0x1ce0, 0x0cc1,
	0xef1f, 0xff3e, 0xcf5d, 0xdf7c, 0xaf9b, 0xbfba, 0x8fd9, 0x9ff8,
	0x6e17, 0x7e36, 0x4e55, 0x5e74, 0x2e93, 0x3eb2, 0x0ed1, 0x1ef0,
}

func crc16String(s string) uint16 {
	var crc uint16
	for i := 0; i < len(s); i++ {
		crc = (crc << 8) ^ crc16Tab[((crc>>8)^uint16(s[i]))&0xff]
	}
	return crc
}

// ClusterSlot computes the Redis Cluster hash slot (0..16383) for key, honoring {hashtag}
// rules per the official Redis Cluster specification (empty "{}" hashes the full key).
func ClusterSlot(key string) uint16 {
	if s := strings.IndexByte(key, '{'); s >= 0 {
		if e := strings.IndexByte(key[s+1:], '}'); e > 0 {
			key = key[s+1 : s+1+e]
		}
	}
	return crc16String(key) & (NumClusterSlots - 1)
}

// SameSlot reports whether all provided keys hash to the exact same Redis Cluster slot.
func SameSlot(keys ...string) (uint16, bool) {
	if len(keys) == 0 {
		return 0, true
	}
	first := ClusterSlot(keys[0])
	for _, k := range keys[1:] {
		if ClusterSlot(k) != first {
			return 0, false
		}
	}
	return first, true
}

// ClusterOptions configures a 16384-slot sharded Redis Cluster client.
type ClusterOptions struct {
	// SeedAddrs lists one or more initial cluster host:port nodes used for CLUSTER SLOTS discovery.
	SeedAddrs []string
	// NodeOptions configures pooled per-node *Client instances (TLS, ACLs, timeouts, pool size).
	NodeOptions Options
	// ReplicaReads routes read-only idempotent commands to slot replicas (issuing READONLY on handshake).
	ReplicaReads bool
	// MaxRedirects bounds MOVED, ASK, TRYAGAIN, and failover hops per command (default 5).
	MaxRedirects int
	// AddrRemap optionally translates server-advertised internal IPs (e.g. Docker/NAT) to reachable host:port.
	AddrRemap func(addr string) string
}

// ClusterSlotRange describes an owned contiguous slot range for diagnostics.
type ClusterSlotRange struct {
	StartSlot    int      `json:"start_slot"`
	EndSlot      int      `json:"end_slot"`
	PrimaryAddr  string   `json:"primary_addr"`
	ReplicaAddrs []string `json:"replica_addrs,omitempty"`
}

// ClusterTopologyDiagnostics exposes live cluster slot coverage and redirection counters.
type ClusterTopologyDiagnostics struct {
	AssignedSlots  int                `json:"assigned_slots"`
	ActiveNodes    int                `json:"active_nodes"`
	Ranges         []ClusterSlotRange `json:"ranges"`
	RedirectsMoved uint64             `json:"redirects_moved"`
	RedirectsAsk   uint64             `json:"redirects_ask"`
	TopologyLoads  uint64             `json:"topology_loads"`
	LastRefresh    time.Time          `json:"last_refresh"`
}

type slotBinding struct {
	primary  *Client
	replicas []*Client
}

type clusterRoutingTable struct {
	slots       [NumClusterSlots]slotBinding
	ranges      []ClusterSlotRange
	assigned    int
	refreshedAt time.Time
}

// ClusterClient is a concurrency-safe, lock-free-routed Redis Cluster client supporting
// 16384 CRC16 hash slots, {hashtag} routing, MOVED and ASK redirection, replica reads,
// same-slot WATCH/MULTI/EXEC transactions, and concurrent multi-node ClusterPipelines.
type ClusterClient struct {
	Commands
	opts    ClusterOptions
	metrics Metrics

	table atomic.Pointer[clusterRoutingTable]

	nodesMu  sync.RWMutex
	primPool map[string]*Client
	repPool  map[string]*Client
	closed   bool

	refreshMu     sync.Mutex
	refreshInProg atomic.Bool
	topologyLoads atomic.Uint64
	rrCounter     atomic.Uint64
}

// NewClusterClient constructs a ClusterClient without opening network connections at construction time.
// Call Connect(ctx) to load initial CLUSTER SLOTS eagerly, or execute commands directly.
func NewClusterClient(opts ClusterOptions) *ClusterClient {
	if opts.MaxRedirects <= 0 {
		opts.MaxRedirects = 5
	}
	// Cluster mode strictly uses DB 0 per Redis Cluster specification
	opts.NodeOptions.DB = 0

	cc := &ClusterClient{
		opts:     opts,
		primPool: make(map[string]*Client),
		repPool:  make(map[string]*Client),
	}
	cc.Commands = Commands{exec: cc}
	return cc
}

// Connect discovers the initial 16384-slot topology from SeedAddrs and verifies connectivity.
func (cc *ClusterClient) Connect(ctx context.Context) error {
	if len(cc.opts.SeedAddrs) == 0 {
		return fmt.Errorf("%w: ClusterOptions.SeedAddrs cannot be empty", ErrMasterDown)
	}
	return cc.RefreshTopology(ctx)
}

// Diagnostics returns a snapshot of slot coverage, active node pools, and MOVED/ASK counters.
func (cc *ClusterClient) Diagnostics() ClusterTopologyDiagnostics {
	var d ClusterTopologyDiagnostics
	if t := cc.table.Load(); t != nil {
		d.AssignedSlots = t.assigned
		d.Ranges = append([]ClusterSlotRange(nil), t.ranges...)
		d.LastRefresh = t.refreshedAt
	}
	cc.nodesMu.RLock()
	d.ActiveNodes = len(cc.primPool) + len(cc.repPool)
	cc.nodesMu.RUnlock()

	d.RedirectsMoved = cc.metrics.redirectsMoved.Load()
	d.RedirectsAsk = cc.metrics.redirectsAsk.Load()
	d.TopologyLoads = cc.topologyLoads.Load()
	return d
}

// RefreshTopology queries CLUSTER SLOTS from known nodes or SeedAddrs and atomically installs
// an updated lock-free 16384-slot routing table.
func (cc *ClusterClient) RefreshTopology(ctx context.Context) error {
	cc.refreshMu.Lock()
	defer cc.refreshMu.Unlock()

	cc.nodesMu.RLock()
	if cc.closed {
		cc.nodesMu.RUnlock()
		return ErrClosed
	}
	candidates := make([]string, 0, len(cc.primPool)+len(cc.opts.SeedAddrs))
	for addr := range cc.primPool {
		candidates = append(candidates, addr)
	}
	cc.nodesMu.RUnlock()

	for _, seed := range cc.opts.SeedAddrs {
		candidates = append(candidates, cc.remapAddr(seed))
	}

	var lastErr error
	seen := make(map[string]struct{}, len(candidates))
	for _, addr := range candidates {
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}

		node, err := cc.getOrCreateNode(addr, false)
		if err != nil {
			lastErr = err
			continue
		}
		v, err := node.Do(ctx, "CLUSTER", "SLOTS")
		if err != nil {
			lastErr = err
			continue
		}
		rt, err := cc.parseClusterSlots(v)
		if err != nil {
			lastErr = err
			continue
		}
		cc.table.Store(rt)
		cc.topologyLoads.Add(1)
		return nil
	}
	if lastErr != nil {
		return fmt.Errorf("%w: cluster topology discovery failed: %v", ErrMasterDown, lastErr)
	}
	return ErrMasterDown
}

func (cc *ClusterClient) triggerAsyncRefresh() {
	if !cc.refreshInProg.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer cc.refreshInProg.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = cc.RefreshTopology(ctx)
	}()
}

func (cc *ClusterClient) parseClusterSlots(v Value) (*clusterRoutingTable, error) {
	entries, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	rt := &clusterRoutingTable{
		refreshedAt: time.Now(),
	}

	for _, item := range entries {
		fields, err := item.AsValues()
		if err != nil || len(fields) < 3 {
			continue
		}
		startSlot, err1 := fields[0].AsInt64()
		endSlot, err2 := fields[1].AsInt64()
		if err1 != nil || err2 != nil || startSlot < 0 || endSlot >= NumClusterSlots || startSlot > endSlot {
			continue
		}
		primAddr, ok := parseClusterNodeEndpoint(fields[2])
		if !ok {
			continue
		}
		primAddr = cc.remapAddr(primAddr)
		primClient, err := cc.getOrCreateNode(primAddr, false)
		if err != nil {
			return nil, err
		}

		var repClients []*Client
		var repAddrs []string
		for _, repVal := range fields[3:] {
			rAddr, rOK := parseClusterNodeEndpoint(repVal)
			if !rOK {
				continue
			}
			rAddr = cc.remapAddr(rAddr)
			repAddrs = append(repAddrs, rAddr)
			if cc.opts.ReplicaReads {
				if rc, rErr := cc.getOrCreateNode(rAddr, true); rErr == nil {
					repClients = append(repClients, rc)
				}
			}
		}

		rt.ranges = append(rt.ranges, ClusterSlotRange{
			StartSlot:    int(startSlot),
			EndSlot:      int(endSlot),
			PrimaryAddr:  primAddr,
			ReplicaAddrs: repAddrs,
		})

		binding := slotBinding{
			primary:  primClient,
			replicas: repClients,
		}
		for s := int(startSlot); s <= int(endSlot); s++ {
			if rt.slots[s].primary == nil {
				rt.assigned++
			}
			rt.slots[s] = binding
		}
	}

	if rt.assigned == 0 {
		return nil, fmt.Errorf("%w: CLUSTER SLOTS returned 0 assigned slots", ErrMasterDown)
	}
	return rt, nil
}

func parseClusterNodeEndpoint(v Value) (string, bool) {
	parts, err := v.AsValues()
	if err != nil || len(parts) < 2 {
		return "", false
	}
	host := parts[0].String()
	port, err := parts[1].AsInt64()
	if err != nil || port <= 0 {
		return "", false
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.FormatInt(port, 10)), true
}

func (cc *ClusterClient) remapAddr(addr string) string {
	if cc.opts.AddrRemap != nil {
		return cc.opts.AddrRemap(addr)
	}
	return addr
}

func (cc *ClusterClient) getOrCreateNode(addr string, replicaReadOnly bool) (*Client, error) {
	addr = cc.remapAddr(addr)
	cc.nodesMu.RLock()
	if cc.closed {
		cc.nodesMu.RUnlock()
		return nil, ErrClosed
	}
	poolMap := cc.primPool
	if replicaReadOnly {
		poolMap = cc.repPool
	}
	if existing, ok := poolMap[addr]; ok {
		cc.nodesMu.RUnlock()
		return existing, nil
	}
	cc.nodesMu.RUnlock()

	cc.nodesMu.Lock()
	defer cc.nodesMu.Unlock()
	if cc.closed {
		return nil, ErrClosed
	}
	poolMap = cc.primPool
	if replicaReadOnly {
		poolMap = cc.repPool
	}
	if existing, ok := poolMap[addr]; ok {
		return existing, nil
	}

	nodeOpts := cc.opts.NodeOptions
	nodeOpts.Addr = addr
	nodeOpts.DB = 0
	nodeOpts.ReadOnly = replicaReadOnly
	client := NewClient(nodeOpts)
	poolMap[addr] = client
	return client, nil
}

func (cc *ClusterClient) updateMovedSlot(slot int, addr string) (*Client, error) {
	node, err := cc.getOrCreateNode(addr, false)
	if err != nil {
		return nil, err
	}
	old := cc.table.Load()
	var cp clusterRoutingTable
	if old != nil {
		cp = *old
	}
	if slot >= 0 && slot < NumClusterSlots {
		if cp.slots[slot].primary == nil {
			cp.assigned++
		}
		cp.slots[slot].primary = node
	}
	cc.table.Store(&cp)
	cc.triggerAsyncRefresh()
	return node, nil
}

// Do routes any single-key, same-slot multi-key, or keyless command across the 16384-slot cluster,
// transparently handling MOVED, ASK (ASKING + retry), TRYAGAIN, and primary failover.
func (cc *ClusterClient) Do(ctx context.Context, args ...any) (Value, error) {
	return cc.DoTimeout(ctx, 0, args...)
}

// DoTimeout routes a cluster command with an explicit socket read timeout override.
func (cc *ClusterClient) DoTimeout(ctx context.Context, readTimeout time.Duration, args ...any) (Value, error) {
	if len(args) == 0 {
		return Value{}, fmt.Errorf("%w: empty command", ErrProtocol)
	}
	cmdName := strings.ToUpper(fmt.Sprint(args[0]))
	keys := extractCommandKeys(cmdName, args)

	var slot uint16
	hasKey := len(keys) > 0
	if hasKey {
		s, ok := SameSlot(keys...)
		if !ok {
			return Value{}, ErrCrossSlot
		}
		slot = s
	}

	if cc.table.Load() == nil {
		if err := cc.RefreshTopology(ctx); err != nil {
			return Value{}, err
		}
	}

	useReplica := hasKey && cc.opts.ReplicaReads && isReadOnlyIdempotentCommand(cmdName)
	var targetNode *Client
	asking := false
	var lastErr error

	for redirect := 0; redirect <= cc.opts.MaxRedirects; redirect++ {
		if targetNode == nil {
			rt := cc.table.Load()
			if rt == nil {
				if err := cc.RefreshTopology(ctx); err != nil {
					return Value{}, err
				}
				rt = cc.table.Load()
			}
			if hasKey {
				b := rt.slots[slot]
				if useReplica && len(b.replicas) > 0 && redirect == 0 {
					idx := cc.rrCounter.Add(1) - 1
					targetNode = b.replicas[int(idx%uint64(len(b.replicas)))]
				} else {
					targetNode = b.primary
				}
			} else {
				targetNode = cc.anyPrimaryNode()
			}
		}

		if targetNode == nil {
			if err := cc.RefreshTopology(ctx); err != nil {
				return Value{}, err
			}
			continue
		}

		var val Value
		var err error
		if asking {
			asking = false
			val, err = execAskingCommand(ctx, targetNode, readTimeout, args...)
		} else {
			val, err = targetNode.DoTimeout(ctx, readTimeout, args...)
		}
		if err == nil {
			return val, nil
		}
		lastErr = err

		// 1. MOVED <slot> <addr>: permanent slot ownership change (0 state mutation occurred on wrong shard)
		if movedSlot, movedAddr, isMoved := IsMovedError(err); isMoved {
			cc.metrics.redirectsMoved.Add(1)
			nextNode, nErr := cc.updateMovedSlot(movedSlot, movedAddr)
			if nErr != nil {
				return Value{}, nErr
			}
			targetNode = nextNode
			continue
		}

		// 2. ASK <slot> <addr>: transient live-migration redirect requiring ASKING prefix on target
		if _, askAddr, isAsk := IsAskError(err); isAsk {
			cc.metrics.redirectsAsk.Add(1)
			nextNode, nErr := cc.getOrCreateNode(askAddr, false)
			if nErr != nil {
				return Value{}, nErr
			}
			targetNode = nextNode
			asking = true
			continue
		}

		// 3. TRYAGAIN / CLUSTERDOWN / LOADING / READONLY (demoted primary)
		if IsLoadingOrBusyError(err) || IsReadOnlyError(err) {
			targetNode = nil
			useReplica = false
			if sErr := sleepWithJitter(ctx, redirect+1, 15*time.Millisecond, 200*time.Millisecond); sErr != nil {
				return Value{}, sErr
			}
			_ = cc.RefreshTopology(ctx)
			continue
		}

		// Never retry post-write ambiguous outcomes for non-idempotent commands!
		if IsAmbiguousOutcome(err) {
			return Value{}, err
		}

		// Normal application-level Redis errors (-WRONGTYPE, -NOSCRIPT, -ERR syntax) return immediately
		if _, isRE := AsRedisError(err); isRE {
			return val, err
		}

		// Dial/network error before write (or on read-only idempotent command): refresh topology and try new owner
		if isRetryableNetError(err) && isReadOnlyIdempotentCommand(cmdName) {
			targetNode = nil
			useReplica = false
			_ = cc.RefreshTopology(ctx)
			continue
		}
		return Value{}, err
	}

	return Value{}, fmt.Errorf("%w (last error: %v)", ErrMaxRedirects, lastErr)
}

func execAskingCommand(ctx context.Context, node *Client, readTimeout time.Duration, args ...any) (Value, error) {
	pc, _, err := node.pool.acquire(ctx)
	if err != nil {
		return Value{}, err
	}
	defer func() {
		node.pool.release(pc, pc.isTainted())
	}()

	pipe := node.Pipeline()
	pipe.Do("ASKING")
	cmdRes := pipe.Do(args...)
	if readTimeout != 0 {
		// Apply custom timeout via execRoundTrip fallback after ASKING
		if _, aErr := node.pool.execRoundTrip(ctx, pc, 0, "ASKING"); aErr != nil {
			return Value{}, aErr
		}
		return node.pool.execRoundTrip(ctx, pc, readTimeout, args...)
	}
	_, _ = pipe.execOnConn(ctx, pc)
	return cmdRes.Val, cmdRes.Err
}

func (cc *ClusterClient) anyPrimaryNode() *Client {
	cc.nodesMu.RLock()
	defer cc.nodesMu.RUnlock()
	for _, n := range cc.primPool {
		return n
	}
	return nil
}

// NodeForKey returns the pooled primary *Client currently owning key's hash slot.
func (cc *ClusterClient) NodeForKey(ctx context.Context, key string) (*Client, error) {
	if cc.table.Load() == nil {
		if err := cc.RefreshTopology(ctx); err != nil {
			return nil, err
		}
	}
	rt := cc.table.Load()
	if rt == nil {
		return nil, ErrMasterDown
	}
	slot := ClusterSlot(key)
	if rt.slots[slot].primary == nil {
		return nil, ErrMasterDown
	}
	return rt.slots[slot].primary, nil
}

// Tx executes an atomic WATCH / MULTI / EXEC transaction on a single cluster shard,
// verifying that all watchKeys and queued commands belong to the same hash slot (or {hashtag}).
func (cc *ClusterClient) Tx(ctx context.Context, watchKeys []string, build func(conn *PinnedConn, pipe *Pipeline) error) ([]Value, error) {
	if len(watchKeys) == 0 {
		return nil, fmt.Errorf("%w: ClusterClient.Tx requires at least one watchKey (or hashtag anchor key) to pin a slot", ErrCrossSlot)
	}
	slot, ok := SameSlot(watchKeys...)
	if !ok {
		return nil, ErrCrossSlot
	}
	node, err := cc.NodeForKey(ctx, watchKeys[0])
	if err != nil {
		return nil, err
	}
	return node.Tx(ctx, watchKeys, func(conn *PinnedConn, pipe *Pipeline) error {
		if err := build(conn, pipe); err != nil {
			return err
		}
		for _, c := range pipe.cmds {
			cArgs := c.ensureArgs()
			if len(cArgs) == 0 {
				continue
			}
			cName := extractCommandNameUpper(cArgs[0])
			cKeys := extractCommandKeys(cName, cArgs)
			for _, k := range cKeys {
				if ClusterSlot(k) != slot {
					return ErrCrossSlot
				}
			}
		}
		return nil
	})
}

// MGetSharded fans out GET requests across multiple cluster slots concurrently via ClusterPipeline.
// Unlike single-slot MGet, MGetSharded is NOT a single-shard atomic snapshot across nodes.
func (cc *ClusterClient) MGetSharded(ctx context.Context, keys ...string) ([]Value, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	cp := cc.Pipeline()
	for _, k := range keys {
		cp.Get(k)
	}
	return cp.Exec(ctx)
}

// DelSharded deletes keys spanning multiple cluster slots concurrently via ClusterPipeline.
func (cc *ClusterClient) DelSharded(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	cp := cc.Pipeline()
	for _, k := range keys {
		cp.Do("DEL", k)
	}
	vals, err := cp.Exec(ctx)
	var sum int64
	for _, v := range vals {
		if n, nErr := v.AsInt64(); nErr == nil {
			sum += n
		}
	}
	return sum, err
}

// SSubscribe opens a Redis 7+ sharded Pub/Sub session routed directly to shardChannel's slot owner.
func (cc *ClusterClient) SSubscribe(ctx context.Context, shardChannel string) (*PubSub, error) {
	node, err := cc.NodeForKey(ctx, shardChannel)
	if err != nil {
		return nil, err
	}
	return node.SSubscribe(ctx, shardChannel)
}

// ----------------------------------------------------------------------------
// Sharded Multi-Node ClusterPipeline
// ----------------------------------------------------------------------------

// ClusterPipeline groups queued commands by hash-slot primary node, flushes per-node
// pipelines concurrently, handles per-command MOVED/ASK redirects, and preserves result order.
type ClusterPipeline struct {
	cluster *ClusterClient
	cmds    []*CmdResult
}

// Pipeline creates a multi-node sharded ClusterPipeline.
func (cc *ClusterClient) Pipeline() *ClusterPipeline {
	return &ClusterPipeline{cluster: cc}
}

func (cp *ClusterPipeline) Do(args ...any) *CmdResult {
	res := &CmdResult{Args: args}
	cp.cmds = append(cp.cmds, res)
	return res
}

func (cp *ClusterPipeline) Get(key string) *CmdResult { return cp.Do("GET", key) }
func (cp *ClusterPipeline) Set(key string, val any, ttl time.Duration) *CmdResult {
	if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		return cp.Do("SET", key, val, "PX", ms)
	}
	return cp.Do("SET", key, val)
}
func (cp *ClusterPipeline) Incr(key string) *CmdResult { return cp.Do("INCR", key) }

// Exec dispatches grouped node pipelines in parallel and reconciles any MOVED/ASK redirects.
func (cp *ClusterPipeline) Exec(ctx context.Context) ([]Value, error) {
	if len(cp.cmds) == 0 {
		return nil, nil
	}
	if cp.cluster.table.Load() == nil {
		if err := cp.cluster.RefreshTopology(ctx); err != nil {
			return nil, err
		}
	}
	rt := cp.cluster.table.Load()
	if rt == nil {
		return nil, ErrMasterDown
	}

	type indexedCmd struct {
		idx int
		res *CmdResult
	}
	byNode := make(map[*Client][]indexedCmd)
	var fallbackIdx []int

	for i, cmd := range cp.cmds {
		if len(cmd.Args) == 0 {
			cmd.Err = fmt.Errorf("%w: empty pipeline command", ErrProtocol)
			continue
		}
		cName := strings.ToUpper(fmt.Sprint(cmd.Args[0]))
		keys := extractCommandKeys(cName, cmd.Args)
		if len(keys) > 1 {
			if _, ok := SameSlot(keys...); !ok {
				cmd.Err = ErrCrossSlot
				continue
			}
		}
		var node *Client
		if len(keys) > 0 {
			node = rt.slots[ClusterSlot(keys[0])].primary
		} else {
			node = cp.cluster.anyPrimaryNode()
		}
		if node == nil {
			fallbackIdx = append(fallbackIdx, i)
			continue
		}
		byNode[node] = append(byNode[node], indexedCmd{idx: i, res: cmd})
	}

	var wg sync.WaitGroup
	for node, batch := range byNode {
		wg.Add(1)
		go func(n *Client, items []indexedCmd) {
			defer wg.Done()
			p := n.Pipeline()
			futures := make([]*CmdResult, len(items))
			for j, it := range items {
				futures[j] = p.Do(it.res.Args...)
			}
			_, pErr := p.Exec(ctx)
			for j, it := range items {
				f := futures[j]
				if f.Err != nil {
					it.res.Err = f.Err
					it.res.Val = f.Val
				} else if pErr != nil && f.Val.Type == TypeInvalid {
					it.res.Err = pErr
				} else {
					it.res.Val = f.Val
				}
			}
		}(node, batch)
	}
	wg.Wait()

	// Reconcile unrouted commands or MOVED/ASK redirects via ClusterClient.Do
	for i, cmd := range cp.cmds {
		_, isMoved := false, false
		if cmd.Err != nil {
			_, _, isMoved = IsMovedError(cmd.Err)
			if !isMoved {
				_, _, isMoved = IsAskError(cmd.Err)
			}
		}
		needFallback := isMoved
		if !needFallback {
			for _, fi := range fallbackIdx {
				if fi == i {
					needFallback = true
					break
				}
			}
		}
		if needFallback {
			v, err := cp.cluster.Do(ctx, cmd.Args...)
			cmd.Val = v
			cmd.Err = err
		}
	}

	out := make([]Value, len(cp.cmds))
	var firstErr error
	for i, cmd := range cp.cmds {
		out[i] = cmd.Val
		if cmd.Err != nil && firstErr == nil {
			firstErr = cmd.Err
		}
	}
	return out, firstErr
}

// Close closes all pooled primary and replica node connections in the cluster.
func (cc *ClusterClient) Close() error {
	cc.nodesMu.Lock()
	if cc.closed {
		cc.nodesMu.Unlock()
		return nil
	}
	cc.closed = true
	var toClose []*Client
	for _, n := range cc.primPool {
		toClose = append(toClose, n)
	}
	for _, n := range cc.repPool {
		toClose = append(toClose, n)
	}
	cc.primPool = nil
	cc.repPool = nil
	cc.nodesMu.Unlock()

	var firstErr error
	for _, n := range toClose {
		if err := n.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// extractCommandKeys extracts key names from standard Redis commands for Cluster slot calculation.
func extractCommandKeys(cmd string, args []any) []string {
	if len(args) < 2 {
		return nil
	}
	switch cmd {
	case "PING", "ECHO", "AUTH", "HELLO", "SELECT", "READONLY", "READWRITE", "ASKING",
		"INFO", "DBSIZE", "FLUSHDB", "FLUSHALL", "TIME", "ROLE", "CLIENT", "CONFIG",
		"CLUSTER", "SENTINEL", "SCRIPT", "FUNCTION", "MULTI", "EXEC", "DISCARD", "UNWATCH", "QUIT":
		return nil

	case "EVAL", "EVALSHA", "EVAL_RO", "EVALSHA_RO", "FCALL", "FCALL_RO":
		if len(args) < 3 {
			return nil
		}
		numKeys, err := strconv.Atoi(fmt.Sprint(args[2]))
		if err != nil || numKeys <= 0 || 3+numKeys > len(args) {
			return nil
		}
		out := make([]string, numKeys)
		for i := 0; i < numKeys; i++ {
			out[i] = fmt.Sprint(args[3+i])
		}
		return out

	case "XGROUP", "XINFO":
		// XGROUP CREATE <stream> <group> ... / XINFO GROUPS <stream>
		if len(args) >= 3 {
			return []string{fmt.Sprint(args[2])}
		}
		return nil

	case "XREAD", "XREADGROUP":
		for i := 1; i < len(args); i++ {
			if strings.EqualFold(fmt.Sprint(args[i]), "STREAMS") {
				rem := args[i+1:]
				half := len(rem) / 2
				if half <= 0 {
					return nil
				}
				out := make([]string, half)
				for j := 0; j < half; j++ {
					out[j] = fmt.Sprint(rem[j])
				}
				return out
			}
		}
		return nil

	case "MGET", "DEL", "UNLINK", "EXISTS", "TOUCH", "WATCH",
		"SINTER", "SUNION", "SDIFF", "SINTERSTORE", "SUNIONSTORE", "SDIFFSTORE",
		"PFCOUNT", "PFMERGE":
		out := make([]string, len(args)-1)
		for i := 1; i < len(args); i++ {
			out[i-1] = fmt.Sprint(args[i])
		}
		return out

	case "MSET", "MSETNX":
		var out []string
		for i := 1; i < len(args); i += 2 {
			out = append(out, fmt.Sprint(args[i]))
		}
		return out

	case "RENAME", "RENAMENX", "SMOVE", "LMOVE", "BLMOVE", "COPY":
		if len(args) >= 3 {
			return []string{fmt.Sprint(args[1]), fmt.Sprint(args[2])}
		}
		return []string{fmt.Sprint(args[1])}

	case "BITOP":
		if len(args) >= 3 {
			out := make([]string, len(args)-2)
			for i := 2; i < len(args); i++ {
				out[i-2] = fmt.Sprint(args[i])
			}
			return out
		}
		return nil

	case "BLPOP", "BRPOP", "BZPOPMIN", "BZPOPMAX":
		if len(args) >= 3 {
			out := make([]string, len(args)-2)
			for i := 1; i < len(args)-1; i++ {
				out[i-1] = fmt.Sprint(args[i])
			}
			return out
		}
		return nil

	default:
		// Standard single-key Redis command convention: args[1] is the key!
		return []string{fmt.Sprint(args[1])}
	}
}
