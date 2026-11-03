package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// StreamMessage represents a single entry in a Redis Stream.
type StreamMessage struct {
	ID     string            `json:"id"`
	Stream string            `json:"stream,omitempty"`
	Values map[string]string `json:"values"`
}

// StreamBatch groups StreamMessages returned for a single stream key by XREAD or XREADGROUP.
type StreamBatch struct {
	Stream   string          `json:"stream"`
	Messages []StreamMessage `json:"messages"`
}

// XAddArgs configures XADD stream appends and optional bounded trimming.
type XAddArgs struct {
	Stream     string
	ID         string // Defaults to "*" when empty
	NoMkStream bool
	MaxLen     int64  // > 0 applies MAXLEN [~] MaxLen
	MinID      string // Non-empty applies MINID [~] MinID
	Approx     bool   // Uses "~" approximate trimming when true
	Values     []any  // Alternating field, value pairs (or use ValuesMap)
	ValuesMap  map[string]any
}

// XReadArgs configures XREAD across one or more streams.
type XReadArgs struct {
	// Streams contains stream names followed by their starting IDs, e.g. []string{"s1", "s2", "0-0", "$"}
	Streams []string
	Count   int64
	// Block == 0 means non-blocking XREAD! Use Block > 0 for bounded block, or Block < 0 for BLOCK 0 (unbounded server block bounded by ctx).
	Block time.Duration
}

// XReadGroupArgs configures consumer-group XREADGROUP consumption.
type XReadGroupArgs struct {
	Group    string
	Consumer string
	// Streams contains stream names followed by IDs (typically ">"), e.g. []string{"orders", ">"}
	Streams []string
	Count   int64
	// Block == 0 means non-blocking; Block > 0 blocks up to Block; Block < 0 sends BLOCK 0 bounded by ctx.
	Block time.Duration
	NoAck bool
}

// XPendingSummary summarizes pending entries in a consumer group.
type XPendingSummary struct {
	Count     int64            `json:"count"`
	LowerID   string           `json:"lower_id"`
	HigherID  string           `json:"higher_id"`
	Consumers map[string]int64 `json:"consumers"`
}

// XPendingItem describes an individual unacknowledged stream entry from XPENDING <stream> <group> <start> <end> <count>.
type XPendingItem struct {
	ID            string        `json:"id"`
	Consumer      string        `json:"consumer"`
	Idle          time.Duration `json:"idle"`
	DeliveryCount int64         `json:"delivery_count"`
}

// XAutoClaimArgs configures XAUTOCLAIM (Redis 6.2+) recovery of idle pending messages.
type XAutoClaimArgs struct {
	Stream   string
	Group    string
	Consumer string
	MinIdle  time.Duration
	Start    string // Defaults to "0-0"
	Count    int64
}

// XInfoGroupInfo describes a consumer group returned by XINFO GROUPS.
type XInfoGroupInfo struct {
	Name            string `json:"name"`
	Consumers       int64  `json:"consumers"`
	Pending         int64  `json:"pending"`
	LastDeliveredID string `json:"last_delivered_id"`
	EntriesRead     int64  `json:"entries_read"`
	Lag             int64  `json:"lag"`
}

// ----------------------------------------------------------------------------
// Stream Commands on Commands (Available on Client, SentinelClient, ClusterClient)
// ----------------------------------------------------------------------------

// XAdd appends an entry to a Redis Stream and returns its assigned entry ID.
func (c Commands) XAdd(ctx context.Context, a XAddArgs) (string, error) {
	if a.Stream == "" {
		return "", fmt.Errorf("%w: XAdd requires Stream name", ErrProtocol)
	}
	args := make([]any, 0, 10+len(a.Values)+len(a.ValuesMap)*2)
	args = append(args, "XADD", a.Stream)
	if a.NoMkStream {
		args = append(args, "NOMKSTREAM")
	}
	if a.MaxLen > 0 {
		args = append(args, "MAXLEN")
		if a.Approx {
			args = append(args, "~")
		}
		args = append(args, a.MaxLen)
	} else if a.MinID != "" {
		args = append(args, "MINID")
		if a.Approx {
			args = append(args, "~")
		}
		args = append(args, a.MinID)
	}
	id := a.ID
	if id == "" {
		id = "*"
	}
	args = append(args, id)
	args = append(args, a.Values...)
	for k, v := range a.ValuesMap {
		args = append(args, k, v)
	}

	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return "", err
	}
	if v.IsNull() {
		return "", ErrNil
	}
	return v.AsString()
}

// XLen returns the number of entries in stream.
func (c Commands) XLen(ctx context.Context, stream string) (int64, error) {
	v, err := c.exec.Do(ctx, "XLEN", stream)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XDel removes entries by ID from stream and returns the number of deleted entries.
func (c Commands) XDel(ctx context.Context, stream string, ids ...string) (int64, error) {
	args := make([]any, 0, 2+len(ids))
	args = append(args, "XDEL", stream)
	for _, id := range ids {
		args = append(args, id)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XTrimMaxLen trims stream to maxLen (exact when approx=false, approximate ~ when approx=true).
func (c Commands) XTrimMaxLen(ctx context.Context, stream string, maxLen int64, approx bool) (int64, error) {
	var v Value
	var err error
	if approx {
		v, err = c.exec.Do(ctx, "XTRIM", stream, "MAXLEN", "~", maxLen)
	} else {
		v, err = c.exec.Do(ctx, "XTRIM", stream, "MAXLEN", maxLen)
	}
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XTrimMinID evicts stream entries older than minID.
func (c Commands) XTrimMinID(ctx context.Context, stream, minID string, approx bool) (int64, error) {
	var v Value
	var err error
	if approx {
		v, err = c.exec.Do(ctx, "XTRIM", stream, "MINID", "~", minID)
	} else {
		v, err = c.exec.Do(ctx, "XTRIM", stream, "MINID", minID)
	}
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XRange returns entries between start ("-" for earliest) and stop ("+" for latest), optionally capped by count (>0).
func (c Commands) XRange(ctx context.Context, stream, start, stop string, count int64) ([]StreamMessage, error) {
	return c.xRangeCmd(ctx, "XRANGE", stream, start, stop, count)
}

// XRevRange returns entries in reverse chronological order from stop down to start.
func (c Commands) XRevRange(ctx context.Context, stream, stop, start string, count int64) ([]StreamMessage, error) {
	return c.xRangeCmd(ctx, "XREVRANGE", stream, stop, start, count)
}

func (c Commands) xRangeCmd(ctx context.Context, cmd, stream, a, b string, count int64) ([]StreamMessage, error) {
	var v Value
	var err error
	if count > 0 {
		v, err = c.exec.Do(ctx, cmd, stream, a, b, "COUNT", count)
	} else {
		v, err = c.exec.Do(ctx, cmd, stream, a, b)
	}
	if err != nil {
		return nil, err
	}
	return decodeStreamMessages(stream, v)
}

// XRead reads entries from one or more streams, optionally blocking until new entries arrive or ctx cancels.
// Returns (nil, ErrNil) if a blocking XREAD times out with no messages.
func (c Commands) XRead(ctx context.Context, a XReadArgs) ([]StreamBatch, error) {
	if len(a.Streams) == 0 || len(a.Streams)%2 != 0 {
		return nil, fmt.Errorf("%w: XRead.Streams must contain stream names followed by an equal number of IDs", ErrProtocol)
	}
	args := make([]any, 0, 6+len(a.Streams))
	args = append(args, "XREAD")
	if a.Count > 0 {
		args = append(args, "COUNT", a.Count)
	}
	var sockTimeout time.Duration
	if a.Block > 0 {
		ms := a.Block.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		args = append(args, "BLOCK", ms)
		sockTimeout = a.Block + 2*time.Second
	} else if a.Block < 0 {
		args = append(args, "BLOCK", 0)
		sockTimeout = -1
	}
	args = append(args, "STREAMS")
	for _, s := range a.Streams {
		args = append(args, s)
	}

	v, err := c.exec.DoTimeout(ctx, sockTimeout, args...)
	if err != nil {
		return nil, err
	}
	if v.IsNull() {
		return nil, ErrNil
	}
	batches, err := decodeStreamBatches(v)
	if err == nil {
		c.recordStreamsRead(batches)
	}
	return batches, err
}

// XGroupCreate creates a consumer group on an existing stream.
func (c Commands) XGroupCreate(ctx context.Context, stream, group, start string) error {
	_, err := c.exec.Do(ctx, "XGROUP", "CREATE", stream, group, start)
	return err
}

// XGroupCreateMkStream creates a consumer group and automatically initializes the stream if absent.
func (c Commands) XGroupCreateMkStream(ctx context.Context, stream, group, start string) error {
	_, err := c.exec.Do(ctx, "XGROUP", "CREATE", stream, group, start, "MKSTREAM")
	return err
}

// XGroupDestroy destroys a consumer group.
func (c Commands) XGroupDestroy(ctx context.Context, stream, group string) (int64, error) {
	v, err := c.exec.Do(ctx, "XGROUP", "DESTROY", stream, group)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XGroupCreateConsumer explicitly registers consumer within group (Redis 6.2+).
func (c Commands) XGroupCreateConsumer(ctx context.Context, stream, group, consumer string) (int64, error) {
	v, err := c.exec.Do(ctx, "XGROUP", "CREATECONSUMER", stream, group, consumer)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XGroupDelConsumer deletes consumer from group and returns the count of pending messages it held.
func (c Commands) XGroupDelConsumer(ctx context.Context, stream, group, consumer string) (int64, error) {
	v, err := c.exec.Do(ctx, "XGROUP", "DELCONSUMER", stream, group, consumer)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// XGroupSetID resets a consumer group's last-delivered ID cursor.
func (c Commands) XGroupSetID(ctx context.Context, stream, group, start string) error {
	_, err := c.exec.Do(ctx, "XGROUP", "SETID", stream, group, start)
	return err
}

// XReadGroup reads new (">") or historical pending ("0") entries for consumer in group.
// Returns (nil, ErrNil) if a blocking read times out with zero entries.
func (c Commands) XReadGroup(ctx context.Context, a XReadGroupArgs) ([]StreamBatch, error) {
	if len(a.Streams) == 0 || len(a.Streams)%2 != 0 {
		return nil, fmt.Errorf("%w: XReadGroup.Streams must contain stream names followed by an equal number of IDs", ErrProtocol)
	}
	args := make([]any, 0, 10+len(a.Streams))
	args = append(args, "XREADGROUP", "GROUP", a.Group, a.Consumer)
	if a.Count > 0 {
		args = append(args, "COUNT", a.Count)
	}
	var sockTimeout time.Duration
	if a.Block > 0 {
		ms := a.Block.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		args = append(args, "BLOCK", ms)
		sockTimeout = a.Block + 2*time.Second
	} else if a.Block < 0 {
		args = append(args, "BLOCK", 0)
		sockTimeout = -1
	}
	if a.NoAck {
		args = append(args, "NOACK")
	}
	args = append(args, "STREAMS")
	for _, s := range a.Streams {
		args = append(args, s)
	}

	v, err := c.exec.DoTimeout(ctx, sockTimeout, args...)
	if err != nil {
		return nil, err
	}
	if v.IsNull() {
		return nil, ErrNil
	}
	batches, err := decodeStreamBatches(v)
	if err == nil {
		c.recordStreamsRead(batches)
	}
	return batches, err
}

// XAck acknowledges processed message IDs in a consumer group, removing them from the PEL.
func (c Commands) XAck(ctx context.Context, stream, group string, ids ...string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 3+len(ids))
	args = append(args, "XACK", stream, group)
	for _, id := range ids {
		args = append(args, id)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	n, err := v.AsInt64()
	if err == nil && n > 0 {
		if cl, ok := c.exec.(*Client); ok {
			cl.metrics.streamsAcked.Add(uint64(n))
		}
	}
	return n, err
}

// XPending inspects the Pending Entries List summary for a consumer group.
func (c Commands) XPending(ctx context.Context, stream, group string) (XPendingSummary, error) {
	v, err := c.exec.Do(ctx, "XPENDING", stream, group)
	if err != nil {
		return XPendingSummary{}, err
	}
	vals, err := v.AsValues()
	if err != nil || len(vals) < 4 {
		return XPendingSummary{}, fmt.Errorf("%w: malformed XPENDING reply", ErrProtocol)
	}
	cnt, _ := vals[0].AsInt64()
	sum := XPendingSummary{
		Count:     cnt,
		LowerID:   vals[1].String(),
		HigherID:  vals[2].String(),
		Consumers: make(map[string]int64),
	}
	if !vals[3].IsNull() {
		if cList, err := vals[3].AsValues(); err == nil {
			for _, item := range cList {
				if pair, err := item.AsValues(); err == nil && len(pair) >= 2 {
					n, _ := pair[1].AsInt64()
					sum.Consumers[pair[0].String()] = n
				}
			}
		}
	}
	return sum, nil
}

// XPendingExt inspects detailed pending entries with optional minIdle filter (Redis 6.2+) and consumer filter.
func (c Commands) XPendingExt(ctx context.Context, stream, group, start, end string, count int64, minIdle time.Duration, consumer string) ([]XPendingItem, error) {
	args := make([]any, 0, 9)
	args = append(args, "XPENDING", stream, group)
	if minIdle > 0 {
		args = append(args, "IDLE", minIdle.Milliseconds())
	}
	args = append(args, start, end, count)
	if consumer != "" {
		args = append(args, consumer)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]XPendingItem, 0, len(vals))
	for _, elem := range vals {
		row, err := elem.AsValues()
		if err != nil || len(row) < 4 {
			continue
		}
		idleMS, _ := row[2].AsInt64()
		deliv, _ := row[3].AsInt64()
		out = append(out, XPendingItem{
			ID:            row[0].String(),
			Consumer:      row[1].String(),
			Idle:          time.Duration(idleMS) * time.Millisecond,
			DeliveryCount: deliv,
		})
	}
	return out, nil
}

// XClaim transfers ownership of specific pending message IDs to consumer if idle >= minIdle.
func (c Commands) XClaim(ctx context.Context, stream, group, consumer string, minIdle time.Duration, ids ...string) ([]StreamMessage, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, 5+len(ids))
	args = append(args, "XCLAIM", stream, group, consumer, minIdle.Milliseconds())
	for _, id := range ids {
		args = append(args, id)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	msgs, err := decodeStreamMessages(stream, v)
	if err == nil && len(msgs) > 0 {
		if cl, ok := c.exec.(*Client); ok {
			cl.metrics.streamsClaimed.Add(uint64(len(msgs)))
		}
	}
	return msgs, err
}

// XAutoClaim scans and claims idle pending entries in one atomic command (Redis 6.2+).
// Returns (claimedMessages, nextStartCursor, err).
func (c Commands) XAutoClaim(ctx context.Context, a XAutoClaimArgs) ([]StreamMessage, string, error) {
	start := a.Start
	if start == "" {
		start = "0-0"
	}
	args := []any{"XAUTOCLAIM", a.Stream, a.Group, a.Consumer, a.MinIdle.Milliseconds(), start}
	if a.Count > 0 {
		args = append(args, "COUNT", a.Count)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, "", err
	}
	vals, err := v.AsValues()
	if err != nil || len(vals) < 2 {
		return nil, "", fmt.Errorf("%w: malformed XAUTOCLAIM reply", ErrProtocol)
	}
	nextStart := vals[0].String()
	msgs, err := decodeStreamMessages(a.Stream, vals[1])
	if err != nil {
		return nil, "", err
	}
	if len(msgs) > 0 {
		if cl, ok := c.exec.(*Client); ok {
			cl.metrics.streamsClaimed.Add(uint64(len(msgs)))
		}
	}
	return msgs, nextStart, nil
}

// XInfoGroups inspects consumer group lag, pending counts, and consumers via XINFO GROUPS.
func (c Commands) XInfoGroups(ctx context.Context, stream string) ([]XInfoGroupInfo, error) {
	v, err := c.exec.Do(ctx, "XINFO", "GROUPS", stream)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]XInfoGroupInfo, 0, len(vals))
	for _, elem := range vals {
		m, err := elem.AsStringMap()
		if err != nil {
			continue
		}
		var info XInfoGroupInfo
		info.Name = m["name"]
		info.LastDeliveredID = m["last-delivered-id"]
		if elem.Type == TypeMap {
			for _, kv := range elem.Map {
				switch kv.Key.String() {
				case "consumers":
					info.Consumers, _ = kv.Value.AsInt64()
				case "pending":
					info.Pending, _ = kv.Value.AsInt64()
				case "entries-read":
					info.EntriesRead, _ = kv.Value.AsInt64()
				case "lag":
					info.Lag, _ = kv.Value.AsInt64()
				}
			}
		} else {
			items, _ := elem.AsValues()
			for i := 0; i+1 < len(items); i += 2 {
				switch items[i].String() {
				case "consumers":
					info.Consumers, _ = items[i+1].AsInt64()
				case "pending":
					info.Pending, _ = items[i+1].AsInt64()
				case "entries-read":
					info.EntriesRead, _ = items[i+1].AsInt64()
				case "lag":
					info.Lag, _ = items[i+1].AsInt64()
				}
			}
		}
		out = append(out, info)
	}
	return out, nil
}

func (c Commands) recordStreamsRead(batches []StreamBatch) {
	cl, ok := c.exec.(*Client)
	if !ok {
		return
	}
	var total uint64
	for _, b := range batches {
		total += uint64(len(b.Messages))
	}
	if total > 0 {
		cl.metrics.streamsRead.Add(total)
	}
}

// decodeStreamBatches decodes BOTH RESP2 (* array of [stream, entries]) AND RESP3 (% map of stream -> entries)!
func decodeStreamBatches(v Value) ([]StreamBatch, error) {
	if v.IsNull() {
		return nil, nil
	}
	if v.Type == TypeMap {
		out := make([]StreamBatch, 0, len(v.Map))
		for _, kv := range v.Map {
			streamName := kv.Key.String()
			msgs, err := decodeStreamMessages(streamName, kv.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, StreamBatch{Stream: streamName, Messages: msgs})
		}
		return out, nil
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]StreamBatch, 0, len(vals))
	for _, elem := range vals {
		pair, err := elem.AsValues()
		if err != nil || len(pair) < 2 {
			return nil, fmt.Errorf("%w: invalid stream batch tuple", ErrProtocol)
		}
		streamName := pair[0].String()
		msgs, err := decodeStreamMessages(streamName, pair[1])
		if err != nil {
			return nil, err
		}
		out = append(out, StreamBatch{Stream: streamName, Messages: msgs})
	}
	return out, nil
}

func decodeStreamMessages(streamName string, v Value) ([]StreamMessage, error) {
	if v.IsNull() {
		return nil, nil
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]StreamMessage, 0, len(vals))
	for _, elem := range vals {
		if elem.IsNull() {
			continue // XCLAIM can emit nil entries if message was deleted concurrently
		}
		pair, err := elem.AsValues()
		if err != nil || len(pair) < 2 {
			return nil, fmt.Errorf("%w: invalid stream entry tuple", ErrProtocol)
		}
		id := pair[0].String()
		var fields map[string]string
		if !pair[1].IsNull() {
			fields, err = pair[1].AsStringMap()
			if err != nil {
				return nil, err
			}
		} else {
			fields = make(map[string]string)
		}
		out = append(out, StreamMessage{
			ID:     id,
			Stream: streamName,
			Values: fields,
		})
	}
	return out, nil
}

// ----------------------------------------------------------------------------
// Managed At-Least-Once Stream Consumer Worker
// ----------------------------------------------------------------------------

// StreamWorkerOptions configures reliable consumer-group stream processing.
//
// Delivery Guarantee: Redis Streams Consumer Groups provide AT-LEAST-ONCE delivery.
// A message is acknowledged (XACK) only after Handler returns nil. If a worker crashes
// or Handler returns an error, the message remains in the Pending Entries List (PEL) and
// is reclaimed after ClaimMinIdle via XAUTOCLAIM. Handlers MUST be idempotent or deduplicate
// by StreamMessage.ID.
type StreamWorkerOptions struct {
	Stream        string
	Group         string
	Consumer      string
	StartID       string        // Used when EnsureGroup creates group ("0" or "$"; default "0")
	EnsureGroup   bool          // Automatically creates group with MKSTREAM on startup
	BatchSize     int64         // Default 32
	BlockDuration time.Duration // Default 500ms
	ClaimInterval time.Duration // Default 5s (<= 0 disables background XAUTOCLAIM)
	ClaimMinIdle  time.Duration // Default 15s
	OnError       func(err error)
}

// StreamWorkerStats reports live throughput and recovery counters for a StreamWorker.
type StreamWorkerStats struct {
	Processed uint64 `json:"processed"`
	Acked     uint64 `json:"acked"`
	Failed    uint64 `json:"failed"`
	Claimed   uint64 `json:"claimed"`
}

// StreamWorker consumes messages from a Redis Stream Consumer Group with batching,
// acknowledgment on success, orphaned-message XAUTOCLAIM recovery, and clean shutdown.
type StreamWorker struct {
	cmds    Commands
	opts    StreamWorkerOptions
	handler func(ctx context.Context, msg StreamMessage) error

	processed atomic.Uint64
	acked     atomic.Uint64
	failed    atomic.Uint64
	claimed   atomic.Uint64

	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewStreamWorker constructs a StreamWorker backed by any Executor (*Client, *SentinelClient, *ClusterClient).
func NewStreamWorker(exec Executor, opts StreamWorkerOptions, handler func(ctx context.Context, msg StreamMessage) error) *StreamWorker {
	if opts.StartID == "" {
		opts.StartID = "0"
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 32
	}
	if opts.BlockDuration == 0 {
		opts.BlockDuration = 500 * time.Millisecond
	}
	if opts.ClaimInterval == 0 {
		opts.ClaimInterval = 5 * time.Second
	}
	if opts.ClaimMinIdle <= 0 {
		opts.ClaimMinIdle = 15 * time.Second
	}
	return &StreamWorker{
		cmds:    Commands{exec: exec},
		opts:    opts,
		handler: handler,
		stopCh:  make(chan struct{}),
	}
}

// Stats returns the worker's processed, acknowledged, failed, and reclaimed counts.
func (w *StreamWorker) Stats() StreamWorkerStats {
	return StreamWorkerStats{
		Processed: w.processed.Load(),
		Acked:     w.acked.Load(),
		Failed:    w.failed.Load(),
		Claimed:   w.claimed.Load(),
	}
}

// Stop signals the running Run(ctx) loop to finish its current batch and exit cleanly.
func (w *StreamWorker) Stop() {
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
}

// Run executes the stream consumption and pending-recovery loop until ctx is cancelled or Stop() is called.
func (w *StreamWorker) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-w.stopCh:
			cancel()
		case <-runCtx.Done():
		}
	}()

	if w.opts.EnsureGroup {
		if err := w.cmds.XGroupCreateMkStream(runCtx, w.opts.Stream, w.opts.Group, w.opts.StartID); err != nil {
			if re, ok := AsRedisError(err); !ok || !strings.Contains(re.Message, "BUSYGROUP") {
				return err
			}
		}
	}

	lastClaim := time.Now()
	claimCursor := "0-0"

	for {
		if err := runCtx.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}

		// Periodically reclaim stalled pending entries via XAUTOCLAIM
		if w.opts.ClaimInterval > 0 && time.Since(lastClaim) >= w.opts.ClaimInterval {
			lastClaim = time.Now()
			claimedMsgs, nextCur, cErr := w.cmds.XAutoClaim(runCtx, XAutoClaimArgs{
				Stream:   w.opts.Stream,
				Group:    w.opts.Group,
				Consumer: w.opts.Consumer,
				MinIdle:  w.opts.ClaimMinIdle,
				Start:    claimCursor,
				Count:    w.opts.BatchSize,
			})
			if cErr == nil {
				claimCursor = nextCur
				if len(claimedMsgs) > 0 {
					w.claimed.Add(uint64(len(claimedMsgs)))
					w.processMessages(runCtx, claimedMsgs)
				}
			} else if w.opts.OnError != nil && runCtx.Err() == nil {
				w.opts.OnError(cErr)
			}
		}

		batches, err := w.cmds.XReadGroup(runCtx, XReadGroupArgs{
			Group:    w.opts.Group,
			Consumer: w.opts.Consumer,
			Streams:  []string{w.opts.Stream, ">"},
			Count:    w.opts.BatchSize,
			Block:    w.opts.BlockDuration,
		})
		if err != nil {
			if IsNil(err) {
				continue
			}
			if runCtx.Err() != nil {
				return nil
			}
			if w.opts.OnError != nil {
				w.opts.OnError(err)
			}
			_ = sleepWithJitter(runCtx, 1, 25*time.Millisecond, 500*time.Millisecond)
			continue
		}

		for _, batch := range batches {
			w.processMessages(runCtx, batch.Messages)
		}
	}
}

func (w *StreamWorker) processMessages(ctx context.Context, msgs []StreamMessage) {
	var ackIDs []string
	for _, msg := range msgs {
		if ctx.Err() != nil {
			break
		}
		w.processed.Add(1)
		if err := w.handler(ctx, msg); err != nil {
			w.failed.Add(1)
			if w.opts.OnError != nil {
				w.opts.OnError(err)
			}
			continue
		}
		ackIDs = append(ackIDs, msg.ID)
	}
	if len(ackIDs) > 0 {
		// Use a short grace context if parent ctx just cancelled so completed work still XACKs
		ackCtx := ctx
		var cancel context.CancelFunc
		if ackCtx.Err() != nil {
			ackCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
		}
		if n, err := w.cmds.XAck(ackCtx, w.opts.Stream, w.opts.Group, ackIDs...); err == nil {
			w.acked.Add(uint64(n))
		} else if w.opts.OnError != nil {
			w.opts.OnError(err)
		}
	}
}
