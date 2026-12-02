package redis

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/redis module.
const Version = "0.2.0"

// ============================================================================
// 1. Redis 6.2+/7.0+ Full XAUTOCLAIM Result & Dead-Letter Stream Sweeper
// ============================================================================

// XAutoClaimOutput captures the full 3-element Redis 6.2+/7.0+ XAUTOCLAIM reply:
// [nextStartID, claimedMessagesOrIDs, deletedIDs].
type XAutoClaimOutput struct {
	NextStartID string          `json:"next_start_id"`
	Messages    []StreamMessage `json:"messages,omitempty"`
	ClaimedIDs  []string        `json:"claimed_ids,omitempty"`
	DeletedIDs  []string        `json:"deleted_ids,omitempty"`
}

// XAutoClaimResult executes XAUTOCLAIM (including optional COUNT and JUSTID) and decodes
// all three RESP2/RESP3 reply elements (next cursor, claimed messages/IDs, and deleted PEL IDs).
func (c Commands) XAutoClaimResult(ctx context.Context, a XAutoClaimArgs) (XAutoClaimOutput, error) {
	start := a.Start
	if start == "" {
		start = "0-0"
	}
	args := make([]any, 0, 9)
	args = append(args, "XAUTOCLAIM", a.Stream, a.Group, a.Consumer, a.MinIdle.Milliseconds(), start)
	if a.Count > 0 {
		args = append(args, "COUNT", a.Count)
	}
	if a.JustID {
		args = append(args, "JUSTID")
	}

	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return XAutoClaimOutput{}, err
	}
	vals, err := v.AsValues()
	if err != nil || len(vals) < 2 {
		return XAutoClaimOutput{}, fmt.Errorf("%w: malformed XAUTOCLAIM reply", ErrProtocol)
	}

	out := XAutoClaimOutput{
		NextStartID: vals[0].String(),
	}
	if a.JustID {
		ids, idErr := vals[1].AsStringSlice()
		if idErr != nil {
			return XAutoClaimOutput{}, idErr
		}
		out.ClaimedIDs = ids
		if len(ids) > 0 {
			if cl, ok := c.exec.(*Client); ok {
				cl.metrics.streamsClaimed.Add(uint64(len(ids)))
			}
		}
	} else {
		msgs, mErr := decodeStreamMessages(a.Stream, vals[1])
		if mErr != nil {
			return XAutoClaimOutput{}, mErr
		}
		out.Messages = msgs
		if len(msgs) > 0 {
			if cl, ok := c.exec.(*Client); ok {
				cl.metrics.streamsClaimed.Add(uint64(len(msgs)))
			}
		}
	}
	if len(vals) >= 3 {
		if delIDs, dErr := vals[2].AsStringSlice(); dErr == nil {
			out.DeletedIDs = delIDs
		}
	}
	return out, nil
}

// DeadLetterSweepConfig configures consumer-group poison-message PEL sweeping.
type DeadLetterSweepConfig struct {
	Stream        string
	Group         string
	SweeperID     string
	DLQStream     string
	MinIdle       time.Duration
	MaxDeliveries int64
	BatchCount    int64
}

// SweepStreamDeadLetters inspects pending entries in Group on Stream and moves entries
// whose DeliveryCount >= MaxDeliveries (and idle >= MinIdle) to DLQStream before XACKing
// them from the source consumer group.
func (c Commands) SweepStreamDeadLetters(ctx context.Context, cfg DeadLetterSweepConfig) (int, error) {
	if cfg.Stream == "" || cfg.Group == "" {
		return 0, fmt.Errorf("%w: Stream and Group are required", ErrProtocol)
	}
	dlq := cfg.DLQStream
	if dlq == "" {
		dlq = cfg.Stream + ":dlq"
	}
	sweeper := cfg.SweeperID
	if sweeper == "" {
		sweeper = "dlq-sweeper"
	}
	maxDeliv := cfg.MaxDeliveries
	if maxDeliv <= 0 {
		maxDeliv = 5
	}
	batch := cfg.BatchCount
	if batch <= 0 {
		batch = 100
	}

	pending, err := c.XPendingExt(ctx, cfg.Stream, cfg.Group, "-", "+", batch, cfg.MinIdle, "")
	if err != nil {
		return 0, err
	}
	var poisonIDs []string
	delivMap := make(map[string]int64)
	for _, p := range pending {
		if p.DeliveryCount >= maxDeliv && p.Idle >= cfg.MinIdle {
			poisonIDs = append(poisonIDs, p.ID)
			delivMap[p.ID] = p.DeliveryCount
		}
	}
	if len(poisonIDs) == 0 {
		return 0, nil
	}

	claimed, err := c.XClaim(ctx, cfg.Stream, cfg.Group, sweeper, cfg.MinIdle, poisonIDs...)
	if err != nil {
		return 0, err
	}
	moved := 0
	for _, msg := range claimed {
		fields := make(map[string]any, len(msg.Values)+4)
		for k, v := range msg.Values {
			fields[k] = v
		}
		fields["_dlq_source_stream"] = cfg.Stream
		fields["_dlq_source_group"] = cfg.Group
		fields["_dlq_original_id"] = msg.ID
		fields["_dlq_deliveries"] = strconv.FormatInt(delivMap[msg.ID]+1, 10)

		if _, err := c.XAdd(ctx, XAddArgs{
			Stream:    dlq,
			ValuesMap: fields,
		}); err != nil {
			return moved, err
		}
		if _, err := c.XAck(ctx, cfg.Stream, cfg.Group, msg.ID); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}

// ============================================================================
// 2. Lua-Free Optimistic WATCH/MULTI/EXEC Compare-And-Swap & Compare-And-Delete
// ============================================================================

// CompareAndSwapTx atomically replaces key's value with nextVal (and optional ttl)
// ONLY if its current value equals expected, using pure Redis WATCH/MULTI/EXEC
// transactions (requiring zero Lua EVAL/EVALSHA privileges!).
func (c *Client) CompareAndSwapTx(ctx context.Context, key, expected, nextVal string, ttl time.Duration, maxRetries ...int) (bool, error) {
	attempts := 8
	if len(maxRetries) > 0 && maxRetries[0] > 0 {
		attempts = maxRetries[0]
	}
	swapped := false
	_, err := c.RunTxWithRetry(ctx, attempts, []string{key}, func(conn *PinnedConn, pipe *Pipeline) error {
		swapped = false
		curVal, gErr := conn.Do(ctx, "GET", key)
		if gErr != nil {
			if errors.Is(gErr, ErrNil) {
				return nil
			}
			return gErr
		}
		if curVal.IsNull() || curVal.String() != expected {
			return nil
		}
		pipe.Set(key, nextVal, ttl)
		swapped = true
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrWatchConflict) {
			return false, err
		}
		return false, err
	}
	return swapped, nil
}

// CompareAndDeleteTx atomically deletes key ONLY if its current value equals expectedToken,
// using pure WATCH/MULTI/EXEC without Lua scripting.
func (c *Client) CompareAndDeleteTx(ctx context.Context, key, expectedToken string, maxRetries ...int) (bool, error) {
	attempts := 8
	if len(maxRetries) > 0 && maxRetries[0] > 0 {
		attempts = maxRetries[0]
	}
	deleted := false
	_, err := c.RunTxWithRetry(ctx, attempts, []string{key}, func(conn *PinnedConn, pipe *Pipeline) error {
		deleted = false
		curVal, gErr := conn.Do(ctx, "GET", key)
		if gErr != nil {
			if errors.Is(gErr, ErrNil) {
				return nil
			}
			return gErr
		}
		if curVal.IsNull() || curVal.String() != expectedToken {
			return nil
		}
		pipe.Del(key)
		deleted = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return deleted, nil
}

// ============================================================================
// 3. Redis 6+ Client-Assisted Tracking L1 Cache (ClientTrackingCache)
// ============================================================================

type trackedEntry struct {
	val       string
	expiresAt int64
}

type trackingFlight struct {
	done chan struct{}
	val  string
	err  error

	mu            sync.Mutex
	activeWaiters int
	cancelLeader  context.CancelFunc
}

// ClientTrackingCacheStats reports L1 client-side tracking cache metrics.
type ClientTrackingCacheStats struct {
	L1Hits        uint64 `json:"l1_hits"`
	RemoteFetches uint64 `json:"remote_fetches"`
	Invalidations uint64 `json:"invalidations"`
	Entries       int    `json:"entries"`
}

// ClientTrackingCache maintains a bounded in-memory L1 read cache in front of a Redis
// Client that automatically processes RESP3 Push ("invalidate") or Pub/Sub invalidations
// and coalesces concurrent misses per key via singleflight.
type ClientTrackingCache struct {
	client   *Client
	localTTL time.Duration
	maxItems int

	mu    sync.RWMutex
	items map[string]trackedEntry

	flightMu sync.Mutex
	inflight map[string]*trackingFlight

	invEpoch      atomic.Uint64
	l1Hits        atomic.Uint64
	remoteFetches atomic.Uint64
	invalidations atomic.Uint64
}

// NewClientTrackingCache creates a client-side tracking cache backed by client.
func NewClientTrackingCache(client *Client, maxItems int, localTTL time.Duration) *ClientTrackingCache {
	if maxItems <= 0 {
		maxItems = 4096
	}
	if localTTL <= 0 {
		localTTL = 30 * time.Second
	}
	return &ClientTrackingCache{
		client:   client,
		localTTL: localTTL,
		maxItems: maxItems,
		items:    make(map[string]trackedEntry, min(maxItems, 256)),
		inflight: make(map[string]*trackingFlight),
	}
}

// HandlePushFrame processes a RESP3 ">2\r\n$10\r\ninvalidate\r\n..." push frame from Redis
// (such as Options.OnPush) and evicts invalidated keys immediately from L1 memory.
func (tc *ClientTrackingCache) HandlePushFrame(push Value) {
	if push.Type != TypePush || len(push.Array) < 2 {
		return
	}
	if push.Array[0].String() != "invalidate" {
		return
	}
	if push.Array[1].IsNull() {
		tc.FlushAll()
		return
	}
	if keys, err := push.Array[1].AsStringSlice(); err == nil && len(keys) > 0 {
		tc.Invalidate(keys...)
	}
}

// Invalidate immediately evicts keys from the local L1 cache.
func (tc *ClientTrackingCache) Invalidate(keys ...string) {
	if len(keys) == 0 {
		return
	}
	tc.mu.Lock()
	tc.invEpoch.Add(1)
	for _, k := range keys {
		if _, ok := tc.items[k]; ok {
			delete(tc.items, k)
			tc.invalidations.Add(1)
		}
	}
	tc.mu.Unlock()
}

// FlushAll clears all locally cached keys (e.g. on Redis FLUSHDB null-invalidation push).
func (tc *ClientTrackingCache) FlushAll() {
	tc.mu.Lock()
	tc.invEpoch.Add(1)
	n := len(tc.items)
	clear(tc.items)
	tc.mu.Unlock()
	if n > 0 {
		tc.invalidations.Add(uint64(n))
	}
}

// Get returns key from L1 memory on a valid hit (0 network I/O), or fetches from Redis GET
// with per-key singleflight miss coalescing and caches the result up to localTTL.
func (tc *ClientTrackingCache) Get(ctx context.Context, key string) (string, error) {
	nowNano := time.Now().UnixNano()
	tc.mu.RLock()
	ent, ok := tc.items[key]
	tc.mu.RUnlock()
	if ok && nowNano < ent.expiresAt {
		tc.l1Hits.Add(1)
		return ent.val, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	tc.flightMu.Lock()
	tc.mu.RLock()
	ent, ok = tc.items[key]
	tc.mu.RUnlock()
	if ok && time.Now().UnixNano() < ent.expiresAt {
		tc.flightMu.Unlock()
		tc.l1Hits.Add(1)
		return ent.val, nil
	}

	if flight, dup := tc.inflight[key]; dup {
		if flight.cancelLeader != nil {
			flight.mu.Lock()
			if flight.activeWaiters > 0 {
				flight.activeWaiters++
			}
			flight.mu.Unlock()
		}
		tc.flightMu.Unlock()
		if ctx.Done() == nil {
			<-flight.done
			return flight.val, flight.err
		}
		select {
		case <-flight.done:
			return flight.val, flight.err
		case <-ctx.Done():
			if flight.cancelLeader != nil {
				flight.mu.Lock()
				flight.activeWaiters--
				if flight.activeWaiters == 0 {
					flight.cancelLeader()
				}
				flight.mu.Unlock()
			}
			return "", ctx.Err()
		}
	}

	if ctx.Done() == nil {
		flight := &trackingFlight{done: make(chan struct{})}
		tc.inflight[key] = flight
		tc.flightMu.Unlock()

		val, err := tc.fetchAndStore(ctx, key)
		flight.val = val
		flight.err = err
		tc.flightMu.Lock()
		delete(tc.inflight, key)
		tc.flightMu.Unlock()
		close(flight.done)
		return val, err
	}

	leaderCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	flight := &trackingFlight{
		done:          make(chan struct{}),
		activeWaiters: 1,
		cancelLeader:  cancel,
	}
	tc.inflight[key] = flight
	tc.flightMu.Unlock()

	go func() {
		defer cancel()
		val, err := tc.fetchAndStore(leaderCtx, key)
		flight.val = val
		flight.err = err
		tc.flightMu.Lock()
		delete(tc.inflight, key)
		tc.flightMu.Unlock()
		close(flight.done)
	}()

	select {
	case <-flight.done:
		return flight.val, flight.err
	case <-ctx.Done():
		flight.mu.Lock()
		flight.activeWaiters--
		if flight.activeWaiters == 0 {
			flight.cancelLeader()
		}
		flight.mu.Unlock()
		return "", ctx.Err()
	}
}

func (tc *ClientTrackingCache) fetchAndStore(ctx context.Context, key string) (string, error) {
	startEpoch := tc.invEpoch.Load()
	tc.remoteFetches.Add(1)
	v, err := tc.client.Do(ctx, "GET", key)
	if err != nil {
		return "", err
	}
	if v.IsNull() {
		return "", ErrNil
	}
	val := v.String()

	exp := time.Now().Add(tc.localTTL).UnixNano()
	tc.mu.Lock()
	if tc.invEpoch.Load() == startEpoch {
		if len(tc.items) >= tc.maxItems {
			for victim := range tc.items {
				delete(tc.items, victim)
				break
			}
		}
		tc.items[key] = trackedEntry{val: val, expiresAt: exp}
	}
	tc.mu.Unlock()
	return val, nil
}

// Stats returns point-in-time counters for ClientTrackingCache.
func (tc *ClientTrackingCache) Stats() ClientTrackingCacheStats {
	tc.mu.RLock()
	n := len(tc.items)
	tc.mu.RUnlock()
	return ClientTrackingCacheStats{
		L1Hits:        tc.l1Hits.Load(),
		RemoteFetches: tc.remoteFetches.Load(),
		Invalidations: tc.invalidations.Load(),
		Entries:       n,
	}
}
