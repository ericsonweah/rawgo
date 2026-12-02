package redis

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// Executor is the core command execution contract implemented by *Client,
// *SentinelClient, *ClusterClient, and *PinnedConn.
type Executor interface {
	Do(ctx context.Context, args ...any) (Value, error)
	DoTimeout(ctx context.Context, readTimeout time.Duration, args ...any) (Value, error)
}

// Client is a concurrency-safe, connection-pooled standalone Redis client.
// Create with NewClient or NewClientFromURL; call Connect(ctx) to warm/verify
// initial connections explicitly, and Close() during graceful shutdown.
type Client struct {
	Commands
	opts    Options
	metrics *Metrics
	pool    *connPool
}

// NewClient constructs a standalone Redis Client without opening network sockets
// at construction time. Call Connect(ctx) to establish and validate connectivity
// eagerly, or execute commands directly.
func NewClient(opts Options) *Client {
	norm := opts.normalize()
	m := &Metrics{}
	c := &Client{
		opts:    norm,
		metrics: m,
		pool:    newConnPool(norm, m),
	}
	c.Commands = Commands{exec: c}
	return c
}

// NewClientFromURL parses a redis://, rediss://, or unix:// URL and returns a *Client.
func NewClientFromURL(rawURL string) (*Client, error) {
	opts, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	return NewClient(opts), nil
}

// Connect explicitly establishes connectivity, runs authentication/protocol negotiation,
// warms MinIdleConns (if > 0), and validates server responsiveness via PING.
func (c *Client) Connect(ctx context.Context) error {
	return c.pool.warmMinIdle(ctx)
}

// Options returns a copy of the client's normalized configuration.
func (c *Client) Options() Options {
	return c.opts
}

// Addr returns the configured server address.
func (c *Client) Addr() string {
	return c.opts.Addr
}

// MetricsSnapshot returns a point-in-time read-only snapshot of command, pool,
// latency (p50/p95/p99), error, Pub/Sub, and Stream telemetry.
func (c *Client) MetricsSnapshot() MetricsSnapshot {
	open, idle, inUse, max := c.pool.stats()
	return c.metrics.snapshot(open, idle, inUse, max)
}

// HealthCheck verifies end-to-end connectivity and command execution within ctx.
func (c *Client) HealthCheck(ctx context.Context) error {
	return c.Ping(ctx)
}

// Close gracefully closes all pooled idle connections, stops background reapers,
// and prevents new acquisitions.
func (c *Client) Close() error {
	return c.pool.close()
}

// Do executes any Redis command (built-in or module/future command) and returns its Value.
func (c *Client) Do(ctx context.Context, args ...any) (Value, error) {
	return c.execInternal(ctx, 0, false, args...)
}

// DoTimeout executes a command with a per-call socket read timeout override.
// Pass readTimeout < 0 for unbounded server-side blocking commands bounded by ctx.
func (c *Client) DoTimeout(ctx context.Context, readTimeout time.Duration, args ...any) (Value, error) {
	return c.execInternal(ctx, readTimeout, false, args...)
}

// DoIdempotent executes a command that the caller explicitly authorizes as safe to retry
// on transient network interruptions even if bytes had already been written.
func (c *Client) DoIdempotent(ctx context.Context, args ...any) (Value, error) {
	return c.execInternal(ctx, 0, true, args...)
}

// SetReader streams exactly size bytes from src directly into a Redis SET wire frame
// without allocating a contiguous []byte buffer in heap memory.
func (c *Client) SetReader(ctx context.Context, key string, src io.Reader, size int64, ttl time.Duration) error {
	if size < 0 {
		return fmt.Errorf("%w: negative stream size %d", ErrProtocol, size)
	}
	start := time.Now()
	pc, _, err := c.pool.acquire(ctx)
	if err != nil {
		c.metrics.classifyError(err)
		return err
	}
	pc.cc.resetWriteCounter()

	var stopCancel func() bool
	if ctx.Done() != nil {
		stopCancel = context.AfterFunc(ctx, func() {
			pc.markTainted()
			_ = pc.cc.SetDeadline(time.Unix(1, 0))
		})
		defer stopCancel()
	}

	if err := c.pool.applyWriteDeadline(ctx, pc); err != nil {
		c.pool.release(pc, true)
		return err
	}

	argCount := int64(3)
	var ms int64
	if ttl > 0 {
		argCount = 5
		ms = ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
	}

	writeErr := func() error {
		if err := pc.wr.writeHeader('*', argCount); err != nil {
			return err
		}
		if err := pc.wr.writeBulkString("SET"); err != nil {
			return err
		}
		if err := pc.wr.writeBulkString(key); err != nil {
			return err
		}
		if err := pc.wr.WriteBulkReader(src, size); err != nil {
			return err
		}
		if ttl > 0 {
			if err := pc.wr.writeBulkString("PX"); err != nil {
				return err
			}
			if err := pc.wr.writeArg(ms); err != nil {
				return err
			}
		}
		return pc.wr.Flush()
	}()
	if writeErr != nil {
		pc.markTainted()
		c.pool.release(pc, true)
		if ctxErr := ctx.Err(); ctxErr != nil {
			writeErr = ctxErr
		}
		c.metrics.recordCommandLatency(time.Since(start))
		c.metrics.classifyError(writeErr)
		return writeErr
	}

	if err := c.pool.applyReadDeadline(ctx, pc, 0); err != nil {
		pc.markTainted()
		c.pool.release(pc, true)
		return err
	}
	_, readErr := pc.rd.ReadReply()
	c.metrics.recordCommandLatency(time.Since(start))
	if readErr != nil {
		if _, isRE := AsRedisError(readErr); isRE {
			c.pool.release(pc, false)
		} else {
			pc.markTainted()
			c.pool.release(pc, true)
			if ctxErr := ctx.Err(); ctxErr != nil {
				readErr = ctxErr
			}
		}
		c.metrics.classifyError(readErr)
		return readErr
	}
	c.pool.release(pc, false)
	return nil
}

// GetWriter streams the bulk payload of key directly into dst using bounded buffered I/O
// without allocating a contiguous []byte buffer in heap memory. Returns (0, ErrNil) if missing.
func (c *Client) GetWriter(ctx context.Context, key string, dst io.Writer) (int64, error) {
	start := time.Now()
	pc, _, err := c.pool.acquire(ctx)
	if err != nil {
		c.metrics.classifyError(err)
		return 0, err
	}
	pc.cc.resetWriteCounter()

	var stopCancel func() bool
	if ctx.Done() != nil {
		stopCancel = context.AfterFunc(ctx, func() {
			pc.markTainted()
			_ = pc.cc.SetDeadline(time.Unix(1, 0))
		})
		defer stopCancel()
	}

	if err := c.pool.applyWriteDeadline(ctx, pc); err != nil {
		c.pool.release(pc, true)
		return 0, err
	}
	if err := pc.wr.WriteCommand("GET", key); err != nil {
		pc.markTainted()
		c.pool.release(pc, true)
		return 0, err
	}
	if err := pc.wr.Flush(); err != nil {
		pc.markTainted()
		c.pool.release(pc, true)
		return 0, err
	}
	if err := c.pool.applyReadDeadline(ctx, pc, 0); err != nil {
		pc.markTainted()
		c.pool.release(pc, true)
		return 0, err
	}

	written, readErr := pc.rd.ReadBulkTo(dst)
	c.metrics.recordCommandLatency(time.Since(start))
	if readErr != nil {
		if errors.Is(readErr, ErrNil) {
			c.pool.release(pc, false)
			return 0, ErrNil
		}
		if _, isRE := AsRedisError(readErr); isRE {
			c.pool.release(pc, false)
		} else {
			pc.markTainted()
			c.pool.release(pc, true)
			if ctxErr := ctx.Err(); ctxErr != nil {
				readErr = ctxErr
			}
		}
		c.metrics.classifyError(readErr)
		return written, readErr
	}
	c.pool.release(pc, false)
	return written, nil
}

func extractCommandNameUpper(arg any) string {
	if s, ok := arg.(string); ok {
		return strings.ToUpper(s)
	}
	return strings.ToUpper(fmt.Sprint(arg))
}

func (c *Client) execInternal(ctx context.Context, readTimeout time.Duration, forceIdempotent bool, args ...any) (Value, error) {
	if len(args) == 0 {
		return Value{}, fmt.Errorf("%w: empty command", ErrProtocol)
	}
	cmdName := extractCommandNameUpper(args[0])

	var redacted []string
	if len(c.opts.Hooks) > 0 {
		redacted = RedactCommandArgs(args)
		for _, h := range c.opts.Hooks {
			ctx = h.BeforeCommand(ctx, cmdName, redacted)
		}
	}

	maxRetries := c.opts.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	canRetryAfterWrite := forceIdempotent || (c.opts.RetryReadOnlyCommands && isReadOnlyIdempotentCommand(cmdName))

	start := time.Now()
	var lastErr error
	var val Value
	attempt := 0

	for attempt = 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			c.metrics.retries.Add(1)
			if err := sleepWithJitter(ctx, attempt, c.opts.MinRetryBackoff, c.opts.MaxRetryBackoff); err != nil {
				lastErr = err
				break
			}
		}

		pc, wasIdle, acqErr := c.pool.acquire(ctx)
		if acqErr != nil {
			lastErr = acqErr
			if errors.Is(acqErr, ErrClosed) || errors.Is(acqErr, ErrPoolExhausted) || IsAuthError(acqErr) || ctx.Err() != nil {
				break
			}
			// Dial error occurred BEFORE any command bytes were sent: safe to retry!
			continue
		}

		val, lastErr = c.pool.execRoundTrip(ctx, pc, readTimeout, args...)
		wrote := pc.cc.wroteBytes()

		if lastErr == nil {
			c.pool.release(pc, false)
			break
		}

		// Server returned a valid RESP error (-ERR, -WRONGTYPE, -NOSCRIPT, etc.); connection framing is intact!
		if _, isRE := AsRedisError(lastErr); isRE {
			c.pool.release(pc, false)
			break
		}

		// Socket/protocol/timeout failure: discard tainted connection.
		c.pool.release(pc, true)

		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}

		if wrote && !canRetryAfterWrite {
			// Command bytes entered the socket; non-idempotent mutation outcome is ambiguous!
			// Never silently re-execute potentially non-idempotent commands.
			_ = wasIdle
			lastErr = &AmbiguousOutcomeError{Command: cmdName, Cause: lastErr}
			break
		}

		if !isRetryableNetError(lastErr) {
			break
		}
	}

	dur := time.Since(start)
	c.metrics.recordCommandLatency(dur)
	if lastErr != nil {
		c.metrics.classifyError(lastErr)
	}

	if len(c.opts.Hooks) > 0 {
		ev := CommandEvent{
			Addr:         c.opts.Addr,
			Command:      cmdName,
			RedactedArgs: redacted,
			Duration:     dur,
			Attempt:      attempt + 1,
			Err:          lastErr,
		}
		for _, h := range c.opts.Hooks {
			h.AfterCommand(ctx, ev)
		}
	}
	if c.opts.Observer != nil {
		meta := map[string]any{
			"addr":        c.opts.Addr,
			"command":     cmdName,
			"duration_ms": float64(dur.Microseconds()) / 1000.0,
			"attempts":    attempt + 1,
		}
		if lastErr != nil && !errors.Is(lastErr, ErrNil) {
			meta["error"] = true
		}
		c.opts.Observer(ctx, "redis.command.executed", meta)
	}

	return val, lastErr
}

func isReadOnlyIdempotentCommand(cmd string) bool {
	switch cmd {
	case "PING", "ECHO", "GET", "MGET", "STRLEN", "GETRANGE", "LCS",
		"EXISTS", "TTL", "PTTL", "EXPIRETIME", "PEXPIRETIME", "TYPE", "DUMP", "SCAN",
		"HGET", "HMGET", "HGETALL", "HEXISTS", "HLEN", "HKEYS", "HVALS", "HRANDFIELD", "HSCAN",
		"LLEN", "LINDEX", "LRANGE", "LPOS",
		"SISMEMBER", "SMISMEMBER", "SMEMBERS", "SCARD", "SRANDMEMBER", "SINTER", "SINTERCARD", "SUNION", "SDIFF", "SSCAN",
		"ZSCORE", "ZMSCORE", "ZCARD", "ZCOUNT", "ZLEXCOUNT", "ZRANK", "ZREVRANK", "ZRANGE", "ZREVRANGE", "ZRANGEBYSCORE", "ZSCAN",
		"GETBIT", "BITCOUNT", "BITPOS",
		"PFCOUNT",
		"GEOPOS", "GEODIST", "GEOHASH", "GEOSEARCH",
		"XLEN", "XRANGE", "XREVRANGE", "XPENDING", "XINFO",
		"EVAL_RO", "EVALSHA_RO", "FCALL_RO",
		"DBSIZE", "INFO", "TIME", "ROLE":
		return true
	default:
		return false
	}
}

func isRetryableNetError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset") || strings.Contains(msg, "connection refused")
}

func sleepWithJitter(ctx context.Context, attempt int, minB, maxB time.Duration) error {
	shift := attempt - 1
	if shift > 10 {
		shift = 10
	}
	base := minB << shift
	if base <= 0 || base > maxB {
		base = maxB
	}
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	jitterFrac := float64(binary.LittleEndian.Uint64(rb[:])%1000) / 1000.0
	wait := base/2 + time.Duration(float64(base/2)*jitterFrac)

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ----------------------------------------------------------------------------
// Pipelining & Batched Command Futures
// ----------------------------------------------------------------------------

// CmdResult holds a single pipelined command's reply Value and error.
type CmdResult struct {
	Args     []any
	Val      Value
	Err      error
	strArgs  [3]string
	strCount uint8
}

func (r *CmdResult) hasCommand() bool {
	return r.strCount > 0 || len(r.Args) > 0
}

func (r *CmdResult) ensureArgs() []any {
	if len(r.Args) == 0 && r.strCount > 0 {
		out := make([]any, r.strCount)
		for i := uint8(0); i < r.strCount; i++ {
			out[i] = r.strArgs[i]
		}
		r.Args = out
	}
	return r.Args
}

// String extracts the string value from CmdResult.
func (r *CmdResult) String() (string, error) {
	if r.Err != nil {
		return "", r.Err
	}
	return r.Val.AsString()
}

// Int64 extracts the int64 value from CmdResult.
func (r *CmdResult) Int64() (int64, error) {
	if r.Err != nil {
		return 0, r.Err
	}
	return r.Val.AsInt64()
}

// Bool extracts the bool value from CmdResult.
func (r *CmdResult) Bool() (bool, error) {
	if r.Err != nil {
		return false, r.Err
	}
	return r.Val.AsBool()
}

// Float64 extracts the float64 value from CmdResult.
func (r *CmdResult) Float64() (float64, error) {
	if r.Err != nil {
		return 0, r.Err
	}
	return r.Val.AsFloat64()
}

// StringSlice extracts a []string from CmdResult.
func (r *CmdResult) StringSlice() ([]string, error) {
	if r.Err != nil {
		return nil, r.Err
	}
	return r.Val.AsStringSlice()
}

// StringMap extracts a map[string]string from CmdResult.
func (r *CmdResult) StringMap() (map[string]string, error) {
	if r.Err != nil {
		return nil, r.Err
	}
	return r.Val.AsStringMap()
}

// Pipeline batches multiple Redis commands into a single network write + flush
// and reads all replies sequentially, dramatically multiplying throughput on high-RTT links.
type Pipeline struct {
	client  *Client
	cmds    []*CmdResult
	ptrsBuf [64]*CmdResult
	slabBuf [16]CmdResult
	slab    []CmdResult
	slabPos int
}

// Pipeline creates a new command batcher bound to c.
// Note: Pipeline itself is meant to be built by a single goroutine and flushed via Exec(ctx).
func (c *Client) Pipeline() *Pipeline {
	p := &Pipeline{client: c}
	p.cmds = p.ptrsBuf[:0]
	p.slab = p.slabBuf[:]
	return p
}

func (p *Pipeline) allocResult() *CmdResult {
	if p.slabPos >= len(p.slab) {
		p.slab = make([]CmdResult, 16)
		p.slabPos = 0
	}
	res := &p.slab[p.slabPos]
	p.slabPos++
	p.cmds = append(p.cmds, res)
	return res
}

func (p *Pipeline) doStr1(a0 string) *CmdResult {
	res := p.allocResult()
	res.strArgs[0] = a0
	res.strCount = 1
	return res
}

func (p *Pipeline) doStr2(a0, a1 string) *CmdResult {
	res := p.allocResult()
	res.strArgs[0] = a0
	res.strArgs[1] = a1
	res.strCount = 2
	return res
}

func (p *Pipeline) doStr3(a0, a1, a2 string) *CmdResult {
	res := p.allocResult()
	res.strArgs[0] = a0
	res.strArgs[1] = a1
	res.strArgs[2] = a2
	res.strCount = 3
	return res
}

// Do queues any command into the pipeline and returns a *CmdResult future populated after Exec.
func (p *Pipeline) Do(args ...any) *CmdResult {
	res := p.allocResult()
	res.Args = args
	return res
}

// Queue appends a command to the pipeline and returns p for fluent chaining.
func (p *Pipeline) Queue(args ...any) *Pipeline {
	p.Do(args...)
	return p
}

// Ergonomic typed pipeline queue helpers.
func (p *Pipeline) Ping() *CmdResult          { return p.doStr1("PING") }
func (p *Pipeline) Get(key string) *CmdResult { return p.doStr2("GET", key) }
func (p *Pipeline) Set(key string, val any, ttl time.Duration) *CmdResult {
	if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		return p.Do("SET", key, val, "PX", ms)
	}
	if s, ok := val.(string); ok {
		return p.doStr3("SET", key, s)
	}
	return p.Do("SET", key, val)
}
func (p *Pipeline) Del(keys ...string) *CmdResult {
	if len(keys) == 1 {
		return p.doStr2("DEL", keys[0])
	}
	args := make([]any, 0, 1+len(keys))
	args = append(args, "DEL")
	for _, k := range keys {
		args = append(args, k)
	}
	return p.Do(args...)
}
func (p *Pipeline) Incr(key string) *CmdResult            { return p.doStr2("INCR", key) }
func (p *Pipeline) IncrBy(key string, n int64) *CmdResult { return p.Do("INCRBY", key, n) }
func (p *Pipeline) HSet(key string, pairs ...any) *CmdResult {
	args := make([]any, 0, 2+len(pairs))
	args = append(args, "HSET", key)
	args = append(args, pairs...)
	return p.Do(args...)
}
func (p *Pipeline) HGet(key, field string) *CmdResult { return p.doStr3("HGET", key, field) }
func (p *Pipeline) HGetAll(key string) *CmdResult     { return p.doStr2("HGETALL", key) }
func (p *Pipeline) Expire(key string, ttl time.Duration) *CmdResult {
	ms := ttl.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return p.Do("PEXPIRE", key, ms)
}

// Len returns the number of commands currently queued in the pipeline.
func (p *Pipeline) Len() int {
	return len(p.cmds)
}

// Discard clears any unexecuted commands from the pipeline buffer.
func (p *Pipeline) Discard() {
	p.cmds = p.cmds[:0]
	clear(p.slabBuf[:])
	p.slab = p.slabBuf[:]
	p.slabPos = 0
}

// Exec flushes all queued commands in a single network write, decodes every reply in order,
// populates each *CmdResult, and returns all replies alongside the first command/network error (if any).
func (p *Pipeline) Exec(ctx context.Context) ([]Value, error) {
	if len(p.cmds) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	start := time.Now()
	pc, _, err := p.client.pool.acquire(ctx)
	if err != nil {
		p.client.metrics.classifyError(err)
		return nil, err
	}

	vals, firstErr := p.execOnConn(ctx, pc)
	p.client.pool.release(pc, pc.isTainted())

	dur := time.Since(start)
	p.client.metrics.recordCommandLatency(dur)
	if len(p.cmds) > 1 {
		p.client.metrics.commandsTotal.Add(uint64(len(p.cmds) - 1))
	}
	if firstErr != nil {
		p.client.metrics.classifyError(firstErr)
	}
	return vals, firstErr
}

func (p *Pipeline) execOnConn(ctx context.Context, pc *pooledConn) ([]Value, error) {
	pc.cc.resetWriteCounter()

	var stopCancel func() bool
	if ctx.Done() != nil {
		stopCancel = context.AfterFunc(ctx, func() {
			pc.markTainted()
			_ = pc.cc.SetDeadline(time.Unix(1, 0))
		})
		defer stopCancel()
	}

	if err := p.client.pool.applyWriteDeadline(ctx, pc); err != nil {
		return nil, err
	}

	for _, cmd := range p.cmds {
		if !cmd.hasCommand() {
			pc.markTainted()
			return nil, fmt.Errorf("%w: empty command in pipeline", ErrProtocol)
		}
		var writeErr error
		if len(cmd.Args) == 0 && cmd.strCount > 0 {
			writeErr = pc.wr.WriteStringsCommand(cmd.strArgs[:cmd.strCount])
		} else {
			writeErr = pc.wr.WriteCommand(cmd.Args...)
		}
		if writeErr != nil {
			pc.markTainted()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, writeErr
		}
	}
	if err := pc.wr.Flush(); err != nil {
		pc.markTainted()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}

	if err := p.client.pool.applyReadDeadline(ctx, pc, 0); err != nil {
		pc.markTainted()
		return nil, err
	}

	out := make([]Value, len(p.cmds))
	var firstErr error
	for i, cmd := range p.cmds {
		val, err := pc.rd.ReadReply()
		if err != nil {
			if _, isRE := AsRedisError(err); !isRE {
				// Fatal socket/framing error: taint connection and fail remaining queued commands
				pc.markTainted()
				if ctxErr := ctx.Err(); ctxErr != nil {
					err = ctxErr
				} else if pc.cc.wroteBytes() {
					err = &AmbiguousOutcomeError{Command: "PIPELINE", Cause: err}
				}
				for j := i; j < len(p.cmds); j++ {
					p.cmds[j].Err = err
				}
				return out[:i], err
			}
			// Application-level Redis error (-WRONGTYPE, -ERR, etc.): stream remains synchronized!
			cmd.Val = val
			cmd.Err = err
			out[i] = val
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		cmd.Val = val
		out[i] = val
	}
	return out, firstErr
}

// ----------------------------------------------------------------------------
// Pinned Connections & Atomic WATCH / MULTI / EXEC Transactions
// ----------------------------------------------------------------------------

// PinnedConn represents a dedicated connection checked out from the pool for stateful
// operations such as WATCH + read inspection prior to MULTI/EXEC.
type PinnedConn struct {
	Commands
	client *Client
	pc     *pooledConn
}

func (c *PinnedConn) Do(ctx context.Context, args ...any) (Value, error) {
	return c.client.pool.execRoundTrip(ctx, c.pc, 0, args...)
}

func (c *PinnedConn) DoTimeout(ctx context.Context, readTimeout time.Duration, args ...any) (Value, error) {
	return c.client.pool.execRoundTrip(ctx, c.pc, readTimeout, args...)
}

// Tx executes an atomic MULTI/EXEC transaction on a single pinned connection, optionally
// watching watchKeys for optimistic concurrency control.
//
// Inside build(conn, pipe):
//   - Use conn (e.g. conn.Get(ctx, "balance")) to read WATCHed state on the SAME connection.
//   - Queue atomic mutations onto pipe (e.g. pipe.Set("balance", newBal, 0)).
//   - If build returns a non-nil error, UNWATCH is issued and the transaction is cleanly aborted without EXEC.
//   - If any WATCHed key is modified concurrently before EXEC, Tx returns ErrWatchConflict.
func (c *Client) Tx(ctx context.Context, watchKeys []string, build func(conn *PinnedConn, pipe *Pipeline) error) ([]Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pc, _, err := c.pool.acquire(ctx)
	if err != nil {
		c.metrics.classifyError(err)
		return nil, err
	}
	defer func() {
		c.pool.release(pc, pc.isTainted())
	}()

	pinned := &PinnedConn{client: c, pc: pc}
	pinned.Commands = Commands{exec: pinned}

	if len(watchKeys) > 0 {
		wArgs := make([]any, 0, 1+len(watchKeys))
		wArgs = append(wArgs, "WATCH")
		for _, k := range watchKeys {
			wArgs = append(wArgs, k)
		}
		if _, err := pinned.Do(ctx, wArgs...); err != nil {
			return nil, err
		}
	}

	pipe := c.Pipeline()
	if err := build(pinned, pipe); err != nil {
		if len(watchKeys) > 0 && !pc.isTainted() {
			_, _ = pinned.Do(ctx, "UNWATCH")
		}
		return nil, err
	}

	if len(pipe.cmds) == 0 {
		if len(watchKeys) > 0 && !pc.isTainted() {
			_, _ = pinned.Do(ctx, "UNWATCH")
		}
		return nil, nil
	}

	// Send MULTI + all queued commands + EXEC in a single pipelined round-trip!
	txPipe := c.Pipeline()
	txPipe.doStr1("MULTI")
	for _, cmd := range pipe.cmds {
		if len(cmd.Args) == 0 && cmd.strCount > 0 {
			res := txPipe.allocResult()
			res.strArgs = cmd.strArgs
			res.strCount = cmd.strCount
		} else {
			txPipe.Do(cmd.Args...)
		}
	}
	execFuture := txPipe.doStr1("EXEC")

	_, pipeErr := txPipe.execOnConn(ctx, pc)
	if pc.isTainted() {
		if pipeErr != nil {
			c.metrics.classifyError(pipeErr)
			return nil, pipeErr
		}
		return nil, io.ErrUnexpectedEOF
	}

	// Check if EXEC aborted due to syntax error during command queueing (-EXECABORT)
	if execFuture.Err != nil {
		// Ensure transaction state is clean if server didn't already abort
		c.metrics.classifyError(execFuture.Err)
		return nil, execFuture.Err
	}

	// In RESP2 (*-1\r\n) and RESP3 (_\r\n), a Null reply to EXEC indicates WATCH conflict!
	if execFuture.Val.IsNull() {
		return nil, ErrWatchConflict
	}

	elems, err := execFuture.Val.AsValues()
	if err != nil {
		return nil, err
	}

	var firstCmdErr error
	for i := 0; i < len(elems) && i < len(pipe.cmds); i++ {
		pipe.cmds[i].Val = elems[i]
		if elems[i].IsError() {
			re := ParseRedisError(elems[i].String())
			pipe.cmds[i].Err = re
			if firstCmdErr == nil {
				firstCmdErr = re
			}
		}
	}
	return elems, firstCmdErr
}

// RunTxWithRetry executes c.Tx up to maxAttempts when caller explicitly opts into
// retrying optimistic WATCH conflicts (ErrWatchConflict).
func (c *Client) RunTxWithRetry(ctx context.Context, maxAttempts int, watchKeys []string, build func(conn *PinnedConn, pipe *Pipeline) error) ([]Value, error) {
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		res, err := c.Tx(ctx, watchKeys, build)
		if !errors.Is(err, ErrWatchConflict) {
			return res, err
		}
		lastErr = err
		if attempt < maxAttempts {
			if sErr := sleepWithJitter(ctx, attempt, c.opts.MinRetryBackoff, c.opts.MaxRetryBackoff); sErr != nil {
				return nil, sErr
			}
		}
	}
	return nil, lastErr
}

// ----------------------------------------------------------------------------
// Lua Scripting (SHA-1 Cached EVALSHA -> EVAL Fallback) & Redis 7+ Functions
// ----------------------------------------------------------------------------

// Script encapsulates a Lua script and its precomputed SHA-1 hex digest for
// single-RTT optimistic EVALSHA execution with automatic NOSCRIPT fallback to EVAL.
type Script struct {
	src  string
	hash string
}

// NewScript compiles a Script handle and computes its Redis-compatible SHA-1 hex digest.
func NewScript(src string) *Script {
	sum := sha1.Sum([]byte(src))
	return &Script{
		src:  src,
		hash: hex.EncodeToString(sum[:]),
	}
}

// Hash returns the 40-character lowercase SHA-1 hex digest of the Lua script.
func (s *Script) Hash() string {
	return s.hash
}

// Source returns the Lua script source text.
func (s *Script) Source() string {
	return s.src
}

// Load explicitly loads the script into the server's script cache via SCRIPT LOAD.
func (s *Script) Load(ctx context.Context, exec Executor) (string, error) {
	v, err := exec.Do(ctx, "SCRIPT", "LOAD", s.src)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// Run optimistically executes EVALSHA and transparently falls back to EVAL if the target
// server returns NOSCRIPT (caching the script on the server for all subsequent calls).
func (s *Script) Run(ctx context.Context, exec Executor, keys []string, args ...any) (Value, error) {
	shaArgs := buildEvalArgs("EVALSHA", s.hash, keys, args)
	v, err := exec.Do(ctx, shaArgs...)
	if err != nil && IsNoScript(err) {
		evalArgs := buildEvalArgs("EVAL", s.src, keys, args)
		return exec.Do(ctx, evalArgs...)
	}
	return v, err
}

// RunRO optimistically executes EVALSHA_RO (Redis 7+ read-only script safe on replicas)
// and falls back to EVAL_RO on NOSCRIPT.
func (s *Script) RunRO(ctx context.Context, exec Executor, keys []string, args ...any) (Value, error) {
	shaArgs := buildEvalArgs("EVALSHA_RO", s.hash, keys, args)
	v, err := exec.Do(ctx, shaArgs...)
	if err != nil && IsNoScript(err) {
		evalArgs := buildEvalArgs("EVAL_RO", s.src, keys, args)
		return exec.Do(ctx, evalArgs...)
	}
	return v, err
}

func buildEvalArgs(cmd, scriptOrHash string, keys []string, args []any) []any {
	out := make([]any, 0, 3+len(keys)+len(args))
	out = append(out, cmd, scriptOrHash, len(keys))
	for _, k := range keys {
		out = append(out, k)
	}
	out = append(out, args...)
	return out
}
