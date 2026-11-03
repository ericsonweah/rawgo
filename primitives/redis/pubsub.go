package redis

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// BackpressurePolicy governs how PubSub handles slow consumers when the delivery channel fills up.
type BackpressurePolicy uint8

const (
	// BackpressureDropNewest drops incoming messages when ChannelBufferSize is full (default).
	BackpressureDropNewest BackpressurePolicy = iota
	// BackpressureDropOldest evicts the oldest buffered message so the newest message can be enqueued.
	BackpressureDropOldest
	// BackpressureBlock waits up to SendTimeout before dropping the message.
	BackpressureBlock
	// BackpressureDisconnect terminates the PubSub subscription with ErrSlowConsumer.
	BackpressureDisconnect
)

// PubSubOptions configures subscription buffering, slow-consumer handling, and reconnection.
type PubSubOptions struct {
	// ChannelBufferSize sets the capacity of PubSub.Channel() (default 256).
	ChannelBufferSize int
	// Backpressure selects slow-consumer behavior (default BackpressureDropNewest).
	Backpressure BackpressurePolicy
	// SendTimeout bounds blocking duration when Backpressure == BackpressureBlock (default 2s).
	SendTimeout time.Duration
	// AutoReconnect controls automatic reconnection and resubscription after network drops (default Enabled via NewPubSub).
	DisableAutoReconnect bool
	// MinReconnectBackoff and MaxReconnectBackoff configure reconnect jitter (defaults 25ms..2s).
	MinReconnectBackoff time.Duration
	MaxReconnectBackoff time.Duration
	// OnMessage optionally receives messages synchronously on the reader loop in addition to Channel().
	OnMessage func(PubSubMessage)
	// OnReconnect is invoked whenever automatic reconnection succeeds or fails an attempt.
	OnReconnect func(attempt int, err error)
}

func (o PubSubOptions) normalize() PubSubOptions {
	if o.ChannelBufferSize <= 0 {
		o.ChannelBufferSize = 256
	}
	if o.SendTimeout <= 0 {
		o.SendTimeout = 2 * time.Second
	}
	if o.MinReconnectBackoff <= 0 {
		o.MinReconnectBackoff = 25 * time.Millisecond
	}
	if o.MaxReconnectBackoff <= 0 {
		o.MaxReconnectBackoff = 2 * time.Second
	}
	return o
}

// PubSubMessage represents an at-most-once real-time message delivered over Redis Pub/Sub.
// Note on delivery guarantees: Redis Pub/Sub is fire-and-forget; messages published while a
// subscriber is disconnected are NOT persisted by Redis. Use Redis Streams (XADD/XREADGROUP)
// when durable at-least-once delivery and replay are required.
type PubSubMessage struct {
	Kind    string // "message", "pmessage", or "smessage" (sharded)
	Pattern string // Populated when Kind == "pmessage"
	Channel string
	Payload string
	Bytes   []byte
}

// PubSubStats reports point-in-time diagnostics for a PubSub instance.
type PubSubStats struct {
	Delivered      uint64 `json:"delivered"`
	Dropped        uint64 `json:"dropped"`
	Reconnects     uint64 `json:"reconnects"`
	ActiveChannels int    `json:"active_channels"`
	ActivePatterns int    `json:"active_patterns"`
	ActiveShards   int    `json:"active_shards"`
}

// PubSub manages a dedicated Redis connection for SUBSCRIBE, PSUBSCRIBE, and SSUBSCRIBE
// with automatic controlled reconnection, resubscription, and configurable backpressure.
type PubSub struct {
	dialer  func(ctx context.Context) (*pooledConn, error)
	metrics *Metrics
	opts    PubSubOptions

	mu       sync.Mutex
	pc       *pooledConn
	channels map[string]struct{}
	patterns map[string]struct{}
	shards   map[string]struct{}
	waiters  map[string][]chan struct{}
	pongWait []chan string
	closed   bool
	closeErr error

	writeMu sync.Mutex

	msgCh      chan PubSubMessage
	stopCh     chan struct{}
	doneCh     chan struct{}
	delivered  atomic.Uint64
	dropped    atomic.Uint64
	reconnects atomic.Uint64
}

// NewPubSub opens a dedicated Pub/Sub session on c with custom PubSubOptions.
func (c *Client) NewPubSub(ctx context.Context, opts PubSubOptions) (*PubSub, error) {
	return newPubSubWithDialer(ctx, c.pool.dialAndHandshake, c.metrics, opts)
}

// Subscribe creates a dedicated PubSub session and subscribes to channels, returning only
// once the server confirms subscription (or ctx expires).
func (c *Client) Subscribe(ctx context.Context, channels ...string) (*PubSub, error) {
	ps, err := c.NewPubSub(ctx, PubSubOptions{})
	if err != nil {
		return nil, err
	}
	if len(channels) > 0 {
		if err := ps.Subscribe(ctx, channels...); err != nil {
			_ = ps.Close()
			return nil, err
		}
	}
	return ps, nil
}

// PSubscribe creates a dedicated PubSub session and subscribes to glob patterns.
func (c *Client) PSubscribe(ctx context.Context, patterns ...string) (*PubSub, error) {
	ps, err := c.NewPubSub(ctx, PubSubOptions{})
	if err != nil {
		return nil, err
	}
	if len(patterns) > 0 {
		if err := ps.PSubscribe(ctx, patterns...); err != nil {
			_ = ps.Close()
			return nil, err
		}
	}
	return ps, nil
}

// SSubscribe creates a dedicated PubSub session for Redis 7+ sharded Pub/Sub channels.
func (c *Client) SSubscribe(ctx context.Context, shardChannels ...string) (*PubSub, error) {
	ps, err := c.NewPubSub(ctx, PubSubOptions{})
	if err != nil {
		return nil, err
	}
	if len(shardChannels) > 0 {
		if err := ps.SSubscribe(ctx, shardChannels...); err != nil {
			_ = ps.Close()
			return nil, err
		}
	}
	return ps, nil
}

func newPubSubWithDialer(
	ctx context.Context,
	dialFn func(ctx context.Context) (*pooledConn, error),
	metrics *Metrics,
	opts PubSubOptions,
) (*PubSub, error) {
	opts = opts.normalize()
	pc, err := dialFn(ctx)
	if err != nil {
		return nil, err
	}
	// Disable OnPush skip because readLoop reads raw frames directly
	pc.rd.OnPush = nil
	_ = pc.cc.SetDeadline(time.Time{})

	ps := &PubSub{
		dialer:   dialFn,
		metrics:  metrics,
		opts:     opts,
		pc:       pc,
		channels: make(map[string]struct{}),
		patterns: make(map[string]struct{}),
		shards:   make(map[string]struct{}),
		waiters:  make(map[string][]chan struct{}),
		msgCh:    make(chan PubSubMessage, opts.ChannelBufferSize),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go ps.readLoop()
	return ps, nil
}

// Channel returns the receive-only channel of delivered PubSubMessages.
// Closed automatically when PubSub.Close() is called or BackpressureDisconnect triggers.
func (ps *PubSub) Channel() <-chan PubSubMessage {
	return ps.msgCh
}

// C is an alias for Channel() preserving familiarity across RawGo primitives.
func (ps *PubSub) C() <-chan PubSubMessage {
	return ps.msgCh
}

// Err returns the terminal error if the subscription closed abnormally (e.g., ErrSlowConsumer).
func (ps *PubSub) Err() error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.closeErr
}

// Stats returns point-in-time delivery, drop, reconnect, and active topic counts.
func (ps *PubSub) Stats() PubSubStats {
	ps.mu.Lock()
	chLen := len(ps.channels)
	patLen := len(ps.patterns)
	shLen := len(ps.shards)
	ps.mu.Unlock()

	return PubSubStats{
		Delivered:      ps.delivered.Load(),
		Dropped:        ps.dropped.Load(),
		Reconnects:     ps.reconnects.Load(),
		ActiveChannels: chLen,
		ActivePatterns: patLen,
		ActiveShards:   shLen,
	}
}

// Subscribe adds channels to the active subscription and waits for server confirmation.
func (ps *PubSub) Subscribe(ctx context.Context, channels ...string) error {
	return ps.modifySubs(ctx, "SUBSCRIBE", "subscribe", true, ps.channels, channels)
}

// PSubscribe adds glob patterns to the active subscription and waits for server confirmation.
func (ps *PubSub) PSubscribe(ctx context.Context, patterns ...string) error {
	return ps.modifySubs(ctx, "PSUBSCRIBE", "psubscribe", true, ps.patterns, patterns)
}

// SSubscribe adds Redis 7+ sharded channels and waits for server confirmation.
func (ps *PubSub) SSubscribe(ctx context.Context, shardChannels ...string) error {
	return ps.modifySubs(ctx, "SSUBSCRIBE", "ssubscribe", true, ps.shards, shardChannels)
}

// Unsubscribe removes channels from the active subscription.
func (ps *PubSub) Unsubscribe(ctx context.Context, channels ...string) error {
	return ps.modifySubs(ctx, "UNSUBSCRIBE", "unsubscribe", false, ps.channels, channels)
}

// PUnsubscribe removes glob patterns from the active subscription.
func (ps *PubSub) PUnsubscribe(ctx context.Context, patterns ...string) error {
	return ps.modifySubs(ctx, "PUNSUBSCRIBE", "punsubscribe", false, ps.patterns, patterns)
}

// SUnsubscribe removes Redis 7+ sharded channels from the active subscription.
func (ps *PubSub) SUnsubscribe(ctx context.Context, shardChannels ...string) error {
	return ps.modifySubs(ctx, "SUNSUBSCRIBE", "sunsubscribe", false, ps.shards, shardChannels)
}

func (ps *PubSub) modifySubs(
	ctx context.Context,
	wireCmd string,
	ackKind string,
	add bool,
	set map[string]struct{},
	targets []string,
) error {
	if len(targets) == 0 {
		return nil
	}

	ps.mu.Lock()
	if ps.closed {
		ps.mu.Unlock()
		return ErrClosed
	}
	ackChs := make([]chan struct{}, 0, len(targets))
	for _, t := range targets {
		if add {
			set[t] = struct{}{}
		} else {
			delete(set, t)
		}
		ch := make(chan struct{}, 1)
		key := ackKind + ":" + t
		ps.waiters[key] = append(ps.waiters[key], ch)
		ackChs = append(ackChs, ch)
	}
	pc := ps.pc
	ps.mu.Unlock()

	if pc == nil {
		return errors.New("redis: pubsub reconnecting")
	}

	args := make([]any, 0, 1+len(targets))
	args = append(args, wireCmd)
	for _, t := range targets {
		args = append(args, t)
	}

	if err := ps.sendCommand(ctx, pc, args...); err != nil {
		return err
	}

	for _, ch := range ackChs {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-ps.stopCh:
			return ErrClosed
		}
	}
	return nil
}

// Ping sends a Pub/Sub-safe PING frame and waits for the PONG reply.
func (ps *PubSub) Ping(ctx context.Context, payload string) (string, error) {
	ps.mu.Lock()
	if ps.closed {
		ps.mu.Unlock()
		return "", ErrClosed
	}
	waitCh := make(chan string, 1)
	ps.pongWait = append(ps.pongWait, waitCh)
	pc := ps.pc
	ps.mu.Unlock()

	if pc == nil {
		return "", errors.New("redis: pubsub reconnecting")
	}

	var err error
	if payload != "" {
		err = ps.sendCommand(ctx, pc, "PING", payload)
	} else {
		err = ps.sendCommand(ctx, pc, "PING")
	}
	if err != nil {
		return "", err
	}

	select {
	case msg := <-waitCh:
		return msg, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-ps.stopCh:
		return "", ErrClosed
	}
}

func (ps *PubSub) sendCommand(ctx context.Context, pc *pooledConn, args ...any) error {
	ps.writeMu.Lock()
	defer ps.writeMu.Unlock()

	dl := time.Now().Add(3 * time.Second)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = pc.cc.SetWriteDeadline(dl)
	if err := pc.wr.WriteCommand(args...); err != nil {
		return err
	}
	if err := pc.wr.Flush(); err != nil {
		return err
	}
	_ = pc.cc.SetWriteDeadline(time.Time{})
	return nil
}

// Close unsubscribes, closes the dedicated socket, waits for the reader goroutine to exit,
// and closes Channel().
func (ps *PubSub) Close() error {
	return ps.closeWithReason(nil)
}

func (ps *PubSub) closeWithReason(reason error) error {
	ps.mu.Lock()
	if ps.closed {
		ps.mu.Unlock()
		<-ps.doneCh
		return nil
	}
	ps.closed = true
	ps.closeErr = reason
	pc := ps.pc
	ps.pc = nil
	close(ps.stopCh)
	ps.mu.Unlock()

	var err error
	if pc != nil {
		err = pc.close()
	}
	<-ps.doneCh
	return err
}

func (ps *PubSub) readLoop() {
	defer func() {
		close(ps.msgCh)
		close(ps.doneCh)
	}()

	for {
		ps.mu.Lock()
		if ps.closed {
			ps.mu.Unlock()
			return
		}
		pc := ps.pc
		ps.mu.Unlock()

		if pc == nil {
			if !ps.reconnectLoop() {
				return
			}
			continue
		}

		frame, err := pc.rd.ReadFrame()
		if err != nil {
			_ = pc.close()
			ps.mu.Lock()
			if ps.closed {
				ps.mu.Unlock()
				return
			}
			if ps.pc == pc {
				ps.pc = nil
			}
			disableReconn := ps.opts.DisableAutoReconnect
			ps.mu.Unlock()

			if disableReconn {
				ps.mu.Lock()
				if !ps.closed {
					ps.closed = true
					ps.closeErr = err
					close(ps.stopCh)
				}
				ps.mu.Unlock()
				return
			}
			continue
		}

		if !ps.handleFrame(frame) {
			return
		}
	}
}

func (ps *PubSub) reconnectLoop() bool {
	attempt := 0
	for {
		select {
		case <-ps.stopCh:
			return false
		default:
		}
		attempt++
		if err := sleepWithJitter(ps.stopContext(), attempt, ps.opts.MinReconnectBackoff, ps.opts.MaxReconnectBackoff); err != nil {
			return false
		}

		dialCtx, cancel := context.WithTimeout(ps.stopContext(), 5*time.Second)
		pc, err := ps.dialer(dialCtx)
		cancel()
		if err != nil {
			if ps.opts.OnReconnect != nil {
				ps.opts.OnReconnect(attempt, err)
			}
			continue
		}
		pc.rd.OnPush = nil
		_ = pc.cc.SetDeadline(time.Time{})

		if err := ps.resubscribeConn(pc); err != nil {
			_ = pc.close()
			if ps.opts.OnReconnect != nil {
				ps.opts.OnReconnect(attempt, err)
			}
			continue
		}

		ps.mu.Lock()
		if ps.closed {
			ps.mu.Unlock()
			_ = pc.close()
			return false
		}
		ps.pc = pc
		ps.mu.Unlock()

		ps.reconnects.Add(1)
		if ps.metrics != nil {
			ps.metrics.pubSubReconnects.Add(1)
		}
		if ps.opts.OnReconnect != nil {
			ps.opts.OnReconnect(attempt, nil)
		}
		return true
	}
}

func (ps *PubSub) resubscribeConn(pc *pooledConn) error {
	ps.mu.Lock()
	chs := mapKeys(ps.channels)
	pats := mapKeys(ps.patterns)
	shs := mapKeys(ps.shards)
	ps.mu.Unlock()

	ctx, cancel := context.WithTimeout(ps.stopContext(), 5*time.Second)
	defer cancel()

	if len(chs) > 0 {
		args := make([]any, 0, 1+len(chs))
		args = append(args, "SUBSCRIBE")
		for _, c := range chs {
			args = append(args, c)
		}
		if err := ps.sendCommand(ctx, pc, args...); err != nil {
			return err
		}
	}
	if len(pats) > 0 {
		args := make([]any, 0, 1+len(pats))
		args = append(args, "PSUBSCRIBE")
		for _, p := range pats {
			args = append(args, p)
		}
		if err := ps.sendCommand(ctx, pc, args...); err != nil {
			return err
		}
	}
	if len(shs) > 0 {
		args := make([]any, 0, 1+len(shs))
		args = append(args, "SSUBSCRIBE")
		for _, s := range shs {
			args = append(args, s)
		}
		if err := ps.sendCommand(ctx, pc, args...); err != nil {
			return err
		}
	}
	return nil
}

func (ps *PubSub) stopContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-ps.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx
}

func (ps *PubSub) handleFrame(frame Value) bool {
	// Handle RESP3 +PONG / $bulk PONG replies to PING
	if frame.Type == TypeSimpleString || frame.Type == TypeBulkString {
		s := frame.String()
		if len(s) >= 4 && (s == "PONG" || s[:4] == "PONG") {
			ps.notifyPong(s)
		} else {
			ps.notifyPong(s)
		}
		return true
	}

	if frame.Type != TypeArray && frame.Type != TypePush {
		return true
	}
	items := frame.Array
	if len(items) == 0 {
		return true
	}

	kind := items[0].String()
	switch kind {
	case "subscribe", "psubscribe", "ssubscribe", "unsubscribe", "punsubscribe", "sunsubscribe":
		if len(items) >= 2 {
			target := items[1].String()
			ps.notifyAck(kind + ":" + target)
		}
		return true

	case "pong":
		payload := ""
		if len(items) >= 2 {
			payload = items[1].String()
		}
		ps.notifyPong(payload)
		return true

	case "message", "smessage":
		if len(items) < 3 {
			return true
		}
		b, _ := items[2].AsBytes()
		return ps.deliver(PubSubMessage{
			Kind:    kind,
			Channel: items[1].String(),
			Payload: items[2].String(),
			Bytes:   b,
		})

	case "pmessage":
		if len(items) < 4 {
			return true
		}
		b, _ := items[3].AsBytes()
		return ps.deliver(PubSubMessage{
			Kind:    "pmessage",
			Pattern: items[1].String(),
			Channel: items[2].String(),
			Payload: items[3].String(),
			Bytes:   b,
		})
	}
	return true
}

func (ps *PubSub) notifyAck(key string) {
	ps.mu.Lock()
	list := ps.waiters[key]
	delete(ps.waiters, key)
	ps.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (ps *PubSub) notifyPong(payload string) {
	ps.mu.Lock()
	var ch chan string
	if len(ps.pongWait) > 0 {
		ch = ps.pongWait[0]
		ps.pongWait = ps.pongWait[1:]
	}
	ps.mu.Unlock()
	if ch != nil {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (ps *PubSub) deliver(msg PubSubMessage) bool {
	if ps.opts.OnMessage != nil {
		ps.opts.OnMessage(msg)
	}

	switch ps.opts.Backpressure {
	case BackpressureDropNewest:
		select {
		case ps.msgCh <- msg:
			ps.recordDelivered()
		default:
			ps.recordDropped()
		}
		return true

	case BackpressureDropOldest:
		select {
		case ps.msgCh <- msg:
			ps.recordDelivered()
			return true
		default:
		}
		// Evict oldest buffered message to make space
		select {
		case <-ps.msgCh:
			ps.recordDropped()
		default:
		}
		select {
		case ps.msgCh <- msg:
			ps.recordDelivered()
		default:
			ps.recordDropped()
		}
		return true

	case BackpressureBlock:
		select {
		case ps.msgCh <- msg:
			ps.recordDelivered()
			return true
		default:
		}
		timer := time.NewTimer(ps.opts.SendTimeout)
		defer timer.Stop()
		select {
		case ps.msgCh <- msg:
			ps.recordDelivered()
		case <-timer.C:
			ps.recordDropped()
		case <-ps.stopCh:
			return false
		}
		return true

	case BackpressureDisconnect:
		select {
		case ps.msgCh <- msg:
			ps.recordDelivered()
			return true
		default:
			ps.recordDropped()
			ps.mu.Lock()
			if !ps.closed {
				ps.closed = true
				ps.closeErr = ErrSlowConsumer
				if ps.pc != nil {
					_ = ps.pc.close()
					ps.pc = nil
				}
				close(ps.stopCh)
			}
			ps.mu.Unlock()
			return false
		}
	}
	return true
}

func (ps *PubSub) recordDelivered() {
	ps.delivered.Add(1)
	if ps.metrics != nil {
		ps.metrics.pubSubDelivered.Add(1)
	}
}

func (ps *PubSub) recordDropped() {
	ps.dropped.Add(1)
	if ps.metrics != nil {
		ps.metrics.pubSubDropped.Add(1)
	}
}

func mapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
