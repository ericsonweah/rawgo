package cache

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrRedisNil indicates a requested key or member does not exist (RESP Null Bulk String $-1).
	ErrRedisNil = errors.New("redis: nil")
	// ErrWrongType indicates an operation was attempted against a key holding a different data structure.
	ErrWrongType = errors.New("WRONGTYPE Operation against a key holding the wrong kind of value")
	// ErrWatchConflict indicates a WATCHed key was modified before EXEC.
	ErrWatchConflict = errors.New("redis: WATCH transaction aborted due to concurrent key modification")
	// ErrLockNotHeld indicates ReleaseLock or RefreshLock was called with a non-matching token.
	ErrLockNotHeld = errors.New("redis: lock not held by token")
)

// RedisValueType represents the wire/logical type of a RESP reply.
type RedisValueType int

const (
	RedisTypeStatus RedisValueType = iota
	RedisTypeError
	RedisTypeInteger
	RedisTypeBulk
	RedisTypeNull
	RedisTypeArray
)

// RedisValue represents any reply value produced by RedisEngine or decoded over the RESP wire protocol.
type RedisValue struct {
	Type    RedisValueType
	Str     string
	Int     int64
	Array   []RedisValue
	IsNil   bool
}

// String returns the string representation of a RedisValue.
func (v RedisValue) String() string {
	switch v.Type {
	case RedisTypeStatus, RedisTypeBulk, RedisTypeError:
		return v.Str
	case RedisTypeInteger:
		return strconv.FormatInt(v.Int, 10)
	case RedisTypeNull:
		return ""
	case RedisTypeArray:
		parts := make([]string, len(v.Array))
		for i, elem := range v.Array {
			parts[i] = elem.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return v.Str
	}
}

// Strings converts an Array RedisValue into a []string slice.
func (v RedisValue) Strings() []string {
	if v.Type != RedisTypeArray {
		if v.IsNil || v.Type == RedisTypeNull {
			return nil
		}
		return []string{v.String()}
	}
	out := make([]string, len(v.Array))
	for i, elem := range v.Array {
		out[i] = elem.String()
	}
	return out
}

// Map converts a flat key/value Array RedisValue (such as HGETALL) into a map[string]string.
func (v RedisValue) Map() map[string]string {
	out := make(map[string]string)
	if v.Type != RedisTypeArray {
		return out
	}
	for i := 0; i+1 < len(v.Array); i += 2 {
		out[v.Array[i].String()] = v.Array[i+1].String()
	}
	return out
}

// IsNull reports whether the RedisValue represents a RESP Null reply ($-1 or *-1).
func (v RedisValue) IsNull() bool {
	return v.IsNil || v.Type == RedisTypeNull
}

// AsString is an alias for String().
func (v RedisValue) AsString() string {
	return v.String()
}

// AsStringSlice is an alias for Strings().
func (v RedisValue) AsStringSlice() []string {
	return v.Strings()
}

// AsStringMap is an alias for Map().
func (v RedisValue) AsStringMap() map[string]string {
	return v.Map()
}

func statusVal(s string) RedisValue  { return RedisValue{Type: RedisTypeStatus, Str: s} }
func errVal(msg string) RedisValue   { return RedisValue{Type: RedisTypeError, Str: msg} }
func intVal(n int64) RedisValue      { return RedisValue{Type: RedisTypeInteger, Int: n} }
func bulkVal(s string) RedisValue    { return RedisValue{Type: RedisTypeBulk, Str: s} }
func nullVal() RedisValue            { return RedisValue{Type: RedisTypeNull, IsNil: true} }
func arrayVal(items []RedisValue) RedisValue {
	return RedisValue{Type: RedisTypeArray, Array: items}
}

// StreamEntry represents a single entry in a Redis Stream (XADD / XRANGE / XREAD).
type StreamEntry struct {
	ID     string            `json:"id"`
	Fields map[string]string `json:"fields"`
	Order   []string          `json:"order"`
}

// ZMember represents a member and floating-point score in a Sorted Set (ZSET).
type ZMember struct {
	Member string  `json:"member"`
	Score  float64 `json:"score"`
}

// RateLimitResult reports the outcome of an atomic sliding-window rate limit check.
type RateLimitResult struct {
	Allowed       bool          `json:"allowed"`
	Remaining     int           `json:"remaining"`
	TotalInWindow int           `json:"total_in_window"`
	ResetAfter    time.Duration `json:"reset_after"`
}

type redisKeyKind string

const (
	kindString redisKeyKind = "string"
	kindHash   redisKeyKind = "hash"
	kindList   redisKeyKind = "list"
	kindSet    redisKeyKind = "set"
	kindZSet   redisKeyKind = "zset"
	kindStream redisKeyKind = "stream"
)

type redisObject struct {
	kind      redisKeyKind
	version   uint64
	hasExpiry bool
	expiresAt time.Time

	strVal    string
	hashVal   map[string]string
	listVal   []string
	setVal    map[string]struct{}
	zsetVal   map[string]float64
	streamVal []StreamEntry
	lastSeqMS int64
	lastSeqNo int64
}

func (o *redisObject) expired(now time.Time) bool {
	return o.hasExpiry && !now.Before(o.expiresAt)
}

type redisDB struct {
	items map[string]*redisObject
}

func newRedisDB() *redisDB {
	return &redisDB{
		items: make(map[string]*redisObject),
	}
}

// PubSubMessage represents a message delivered over a Redis Pub/Sub channel or pattern subscription.
type PubSubMessage struct {
	Pattern string `json:"pattern,omitempty"`
	Channel string `json:"channel"`
	Payload string `json:"payload"`
}

// RedisSubscription represents an active in-process or wire Pub/Sub subscription.
type RedisSubscription struct {
	id       uint64
	engine   *RedisEngine
	channels map[string]bool
	patterns map[string]bool
	ch       chan PubSubMessage
	once     sync.Once
}

// C returns the receive-only channel of published messages.
func (s *RedisSubscription) C() <-chan PubSubMessage {
	return s.ch
}

// Close unsubscribes and closes the subscription channel.
func (s *RedisSubscription) Close() error {
	s.once.Do(func() {
		if s.engine != nil {
			s.engine.removeSubscription(s.id)
		}
		close(s.ch)
	})
	return nil
}

// RedisOptions configures a RedisEngine instance.
type RedisOptions struct {
	// AOFPath enables Append-Only File durability at the given file path when non-empty.
	AOFPath string
	// AOFSync controls whether each AOF write calls fsync immediately.
	AOFSync bool
	// Password configures optional AUTH password verification for TCP connections.
	Password string
	// Databases sets the number of logical databases (default 16).
	Databases int
}

// RedisEngine is a high-performance, concurrency-safe Redis data structures engine supporting
// Strings, Hashes, Lists, Sets, Sorted Sets (ZSET), Streams, TTLs, MULTI/EXEC/WATCH transactions,
// Distributed Locks, Sliding-Window Rate Limiting, Pub/Sub, and optional AOF persistence.
type RedisEngine struct {
	mu          sync.RWMutex
	dbs         []*redisDB
	aofPath     string
	aofSync     bool
	aofFile     *os.File
	replaying   bool
	password    string
	versionSeq  atomic.Uint64
	commandsRun atomic.Uint64

	pubsubMu sync.RWMutex
	nextSub  atomic.Uint64
	subs     map[uint64]*RedisSubscription

	observerMu sync.RWMutex
	observer   ObserverFunc
}

// NewRedisEngine creates and initializes a RedisEngine. If opts.AOFPath is configured,
// any existing AOF log on disk is replayed before returning.
func NewRedisEngine(opts ...RedisOptions) (*RedisEngine, error) {
	var o RedisOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Databases <= 0 {
		o.Databases = 16
	}
	dbs := make([]*redisDB, o.Databases)
	for i := range dbs {
		dbs[i] = newRedisDB()
	}
	eng := &RedisEngine{
		dbs:      dbs,
		aofPath:  strings.TrimSpace(o.AOFPath),
		aofSync:  o.AOFSync,
		password: o.Password,
		subs:     make(map[uint64]*RedisSubscription),
	}

	if eng.aofPath != "" {
		if err := os.MkdirAll(filepath.Dir(eng.aofPath), 0o700); err != nil {
			return nil, fmt.Errorf("redis: create AOF dir: %w", err)
		}
		if err := eng.replayAOF(); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(eng.aofPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, fmt.Errorf("redis: open AOF: %w", err)
		}
		eng.aofFile = f
	}
	return eng, nil
}

// SetObserver installs an optional telemetry callback invoked on Redis command execution, locks, and pub/sub.
func (e *RedisEngine) SetObserver(fn ObserverFunc) {
	e.observerMu.Lock()
	defer e.observerMu.Unlock()
	e.observer = fn
}

func (e *RedisEngine) emitEvent(ctx context.Context, eventName string, meta map[string]any) {
	e.observerMu.RLock()
	obs := e.observer
	e.observerMu.RUnlock()
	if obs != nil {
		obs(ctx, eventName, meta)
	}
}

// Close flushes and closes the AOF file handle if open.
func (e *RedisEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.aofFile != nil {
		_ = e.aofFile.Sync()
		err := e.aofFile.Close()
		e.aofFile = nil
		return err
	}
	return nil
}

func (e *RedisEngine) replayAOF() error {
	f, err := os.Open(e.aofPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("redis: read AOF: %w", err)
	}
	defer f.Close()

	e.replaying = true
	defer func() { e.replaying = false }()

	br := bufio.NewReader(f)
	dbIdx := 0
	for {
		args, err := readRESPCommandArgs(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			// Ignore truncated trailing frame on crash recovery
			break
		}
		if len(args) == 0 {
			continue
		}
		if strings.EqualFold(args[0], "SELECT") && len(args) >= 2 {
			if idx, err := strconv.Atoi(args[1]); err == nil && idx >= 0 && idx < len(e.dbs) {
				dbIdx = idx
			}
			continue
		}
		_ = e.execLocked(dbIdx, time.Now(), args)
	}
	return nil
}

func (e *RedisEngine) appendAOFLocked(dbIdx int, args []string) {
	if e.replaying || e.aofFile == nil || len(args) == 0 {
		return
	}
	var buf bytes.Buffer
	if dbIdx != 0 {
		writeRESPArrayBuf(&buf, []string{"SELECT", strconv.Itoa(dbIdx)})
	}
	writeRESPArrayBuf(&buf, args)
	_, _ = e.aofFile.Write(buf.Bytes())
	if e.aofSync {
		_ = e.aofFile.Sync()
	}
}

// RewriteAOF compacts the Append-Only File on disk by writing the minimal set of commands
// needed to reconstruct the current live dataset across all databases.
func (e *RedisEngine) RewriteAOF() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.aofPath == "" {
		return nil
	}
	tmpPath := e.aofPath + ".rewrite.tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	now := time.Now()
	var buf bytes.Buffer
	for dbIdx, db := range e.dbs {
		if len(db.items) == 0 {
			continue
		}
		writeRESPArrayBuf(&buf, []string{"SELECT", strconv.Itoa(dbIdx)})
		for k, obj := range db.items {
			if obj.expired(now) {
				continue
			}
			switch obj.kind {
			case kindString:
				if obj.hasExpiry {
					ms := time.Until(obj.expiresAt).Milliseconds()
					if ms > 0 {
						writeRESPArrayBuf(&buf, []string{"SET", k, obj.strVal, "PX", strconv.FormatInt(ms, 10)})
					}
				} else {
					writeRESPArrayBuf(&buf, []string{"SET", k, obj.strVal})
				}
			case kindHash:
				if len(obj.hashVal) > 0 {
					cmd := []string{"HSET", k}
					for hk, hv := range obj.hashVal {
						cmd = append(cmd, hk, hv)
					}
					writeRESPArrayBuf(&buf, cmd)
				}
			case kindList:
				if len(obj.listVal) > 0 {
					cmd := append([]string{"RPUSH", k}, obj.listVal...)
					writeRESPArrayBuf(&buf, cmd)
				}
			case kindSet:
				if len(obj.setVal) > 0 {
					cmd := []string{"SADD", k}
					for m := range obj.setVal {
						cmd = append(cmd, m)
					}
					writeRESPArrayBuf(&buf, cmd)
				}
			case kindZSet:
				if len(obj.zsetVal) > 0 {
					cmd := []string{"ZADD", k}
					for m, sc := range obj.zsetVal {
						cmd = append(cmd, strconv.FormatFloat(sc, 'f', -1, 64), m)
					}
					writeRESPArrayBuf(&buf, cmd)
				}
			case kindStream:
				for _, entry := range obj.streamVal {
					cmd := []string{"XADD", k, entry.ID}
					for _, fk := range entry.Order {
						cmd = append(cmd, fk, entry.Fields[fk])
					}
					writeRESPArrayBuf(&buf, cmd)
				}
			}
			if obj.hasExpiry && obj.kind != kindString {
				ms := time.Until(obj.expiresAt).Milliseconds()
				if ms > 0 {
					writeRESPArrayBuf(&buf, []string{"PEXPIRE", k, strconv.FormatInt(ms, 10)})
				}
			}
		}
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	_ = f.Sync()
	_ = f.Close()
	if e.aofFile != nil {
		_ = e.aofFile.Close()
	}
	if err := os.Rename(tmpPath, e.aofPath); err != nil {
		return err
	}
	reopened, err := os.OpenFile(e.aofPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	e.aofFile = reopened
	return nil
}

// Execute runs a Redis command on DB 0 and returns its structured RedisValue reply.
func (e *RedisEngine) Execute(ctx context.Context, args ...string) RedisValue {
	return e.ExecuteDB(ctx, 0, args...)
}

// ExecuteDB runs a Redis command on logical database dbIdx.
func (e *RedisEngine) ExecuteDB(ctx context.Context, dbIdx int, args ...string) RedisValue {
	if len(args) == 0 {
		return errVal("ERR empty command")
	}
	start := time.Now()
	cmd := strings.ToUpper(strings.TrimSpace(args[0]))

	if cmd == "PUBLISH" {
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'publish' command")
		}
		delivered := e.Publish(ctx, args[1], args[2])
		return intVal(int64(delivered))
	}
	if cmd == "BGREWRITEAOF" {
		if err := e.RewriteAOF(); err != nil {
			return errVal("ERR " + err.Error())
		}
		return statusVal("Background append only file rewriting started")
	}

	e.mu.Lock()
	res := e.execLocked(dbIdx, start, args)
	e.mu.Unlock()

	e.commandsRun.Add(1)
	e.emitEvent(ctx, "redis.command.executed", map[string]any{
		"command":     cmd,
		"db":          dbIdx,
		"duration_ms": float64(time.Since(start).Microseconds()) / 1000.0,
	})
	return res
}

func (e *RedisEngine) getLiveObjectLocked(db *redisDB, key string, now time.Time) *redisObject {
	obj, ok := db.items[key]
	if !ok {
		return nil
	}
	if obj.expired(now) {
		delete(db.items, key)
		return nil
	}
	return obj
}

func (e *RedisEngine) touchVersionLocked(obj *redisObject) {
	obj.version = e.versionSeq.Add(1)
}

func (e *RedisEngine) keyVersionLocked(db *redisDB, key string, now time.Time) uint64 {
	obj := e.getLiveObjectLocked(db, key, now)
	if obj == nil {
		return 0
	}
	return obj.version
}

func (e *RedisEngine) execLocked(dbIdx int, now time.Time, args []string) RedisValue {
	if dbIdx < 0 || dbIdx >= len(e.dbs) {
		return errVal("ERR DB index is out of range")
	}
	db := e.dbs[dbIdx]
	cmd := strings.ToUpper(strings.TrimSpace(args[0]))

	switch cmd {
	case "PING":
		if len(args) >= 2 {
			return bulkVal(args[1])
		}
		return statusVal("PONG")

	case "ECHO":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'echo' command")
		}
		return bulkVal(args[1])

	case "INFO":
		totalKeys := 0
		for _, d := range e.dbs {
			totalKeys += len(d.items)
		}
		info := fmt.Sprintf("# Server\r\nredis_version:7.2.0-rawgo\r\n# Stats\r\ntotal_commands_processed:%d\r\n# Keyspace\r\nkeys:%d\r\n",
			e.commandsRun.Load(), totalKeys)
		return bulkVal(info)

	case "DBSIZE":
		count := int64(0)
		for k, obj := range db.items {
			if obj.expired(now) {
				delete(db.items, k)
				continue
			}
			count++
		}
		return intVal(count)

	case "FLUSHDB":
		db.items = make(map[string]*redisObject)
		e.appendAOFLocked(dbIdx, args)
		return statusVal("OK")

	case "FLUSHALL":
		for i := range e.dbs {
			e.dbs[i] = newRedisDB()
		}
		e.appendAOFLocked(dbIdx, args)
		return statusVal("OK")

	case "TYPE":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'type' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return statusVal("none")
		}
		return statusVal(string(obj.kind))

	case "EXISTS":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'exists' command")
		}
		var n int64
		for _, k := range args[1:] {
			if e.getLiveObjectLocked(db, k, now) != nil {
				n++
			}
		}
		return intVal(n)

	case "DEL", "UNLINK":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'del' command")
		}
		var removed int64
		for _, k := range args[1:] {
			if e.getLiveObjectLocked(db, k, now) != nil {
				delete(db.items, k)
				removed++
			}
		}
		if removed > 0 {
			e.appendAOFLocked(dbIdx, args)
		}
		return intVal(removed)

	case "EXPIRE", "PEXPIRE":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for expire command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		val, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil {
			return errVal("ERR value is not an integer or out of range")
		}
		if val <= 0 {
			delete(db.items, args[1])
			e.appendAOFLocked(dbIdx, []string{"DEL", args[1]})
			return intVal(1)
		}
		dur := time.Duration(val) * time.Second
		if cmd == "PEXPIRE" {
			dur = time.Duration(val) * time.Millisecond
		}
		obj.hasExpiry = true
		obj.expiresAt = now.Add(dur)
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(1)

	case "TTL", "PTTL":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for ttl command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(-2)
		}
		if !obj.hasExpiry {
			return intVal(-1)
		}
		rem := obj.expiresAt.Sub(now)
		if cmd == "PTTL" {
			ms := rem.Milliseconds()
			if ms < 0 {
				ms = 0
			}
			return intVal(ms)
		}
		sec := int64(math.Ceil(rem.Seconds()))
		if sec < 0 {
			sec = 0
		}
		return intVal(sec)

	case "PERSIST":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'persist' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil || !obj.hasExpiry {
			return intVal(0)
		}
		obj.hasExpiry = false
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(1)

	case "RENAME":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'rename' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return errVal("ERR no such key")
		}
		delete(db.items, args[1])
		e.touchVersionLocked(obj)
		db.items[args[2]] = obj
		e.appendAOFLocked(dbIdx, args)
		return statusVal("OK")

	case "KEYS":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'keys' command")
		}
		pattern := args[1]
		var keys []string
		for k, obj := range db.items {
			if obj.expired(now) {
				delete(db.items, k)
				continue
			}
			if matchRedisGlob(pattern, k) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		out := make([]RedisValue, len(keys))
		for i, k := range keys {
			out[i] = bulkVal(k)
		}
		return arrayVal(out)

	case "SCAN":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'scan' command")
		}
		cursor, _ := strconv.Atoi(args[1])
		pattern := "*"
		count := 10
		for i := 2; i+1 < len(args); i += 2 {
			opt := strings.ToUpper(args[i])
			if opt == "MATCH" {
				pattern = args[i+1]
			} else if opt == "COUNT" {
				if c, err := strconv.Atoi(args[i+1]); err == nil && c > 0 {
					count = c
				}
			}
		}
		var allKeys []string
		for k, obj := range db.items {
			if obj.expired(now) {
				delete(db.items, k)
				continue
			}
			if matchRedisGlob(pattern, k) {
				allKeys = append(allKeys, k)
			}
		}
		sort.Strings(allKeys)
		if cursor < 0 || cursor >= len(allKeys) {
			cursor = 0
		}
		end := cursor + count
		nextCursor := 0
		if end < len(allKeys) {
			nextCursor = end
		} else {
			end = len(allKeys)
		}
		batch := make([]RedisValue, 0, end-cursor)
		for _, k := range allKeys[cursor:end] {
			batch = append(batch, bulkVal(k))
		}
		return arrayVal([]RedisValue{
			bulkVal(strconv.Itoa(nextCursor)),
			arrayVal(batch),
		})

	// -------------------------------------------------------------------------
	// 1. Strings & Atomic Counters
	// -------------------------------------------------------------------------
	case "GET":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'get' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return nullVal()
		}
		if obj.kind != kindString {
			return errVal(ErrWrongType.Error())
		}
		return bulkVal(obj.strVal)

	case "GETDEL":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'getdel' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return nullVal()
		}
		if obj.kind != kindString {
			return errVal(ErrWrongType.Error())
		}
		val := obj.strVal
		delete(db.items, args[1])
		e.appendAOFLocked(dbIdx, []string{"DEL", args[1]})
		return bulkVal(val)

	case "SET":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'set' command")
		}
		key, val := args[1], args[2]
		var nx, xx, keepTTL, returnOld bool
		var ttl time.Duration
		hasTTL := false

		for i := 3; i < len(args); i++ {
			opt := strings.ToUpper(args[i])
			switch opt {
			case "NX":
				nx = true
			case "XX":
				xx = true
			case "KEEPTTL":
				keepTTL = true
			case "GET":
				returnOld = true
			case "EX":
				if i+1 >= len(args) {
					return errVal("ERR syntax error")
				}
				i++
				sec, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || sec <= 0 {
					return errVal("ERR invalid expire time in 'set' command")
				}
				ttl = time.Duration(sec) * time.Second
				hasTTL = true
			case "PX":
				if i+1 >= len(args) {
					return errVal("ERR syntax error")
				}
				i++
				ms, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || ms <= 0 {
					return errVal("ERR invalid expire time in 'set' command")
				}
				ttl = time.Duration(ms) * time.Millisecond
				hasTTL = true
			}
		}

		existing := e.getLiveObjectLocked(db, key, now)
		var oldReply RedisValue = nullVal()
		if existing != nil {
			if existing.kind != kindString && returnOld {
				return errVal(ErrWrongType.Error())
			}
			if existing.kind == kindString {
				oldReply = bulkVal(existing.strVal)
			}
		}

		if nx && existing != nil {
			return nullVal()
		}
		if xx && existing == nil {
			return nullVal()
		}

		newObj := &redisObject{
			kind:   kindString,
			strVal: val,
		}
		if hasTTL {
			newObj.hasExpiry = true
			newObj.expiresAt = now.Add(ttl)
		} else if keepTTL && existing != nil && existing.hasExpiry {
			newObj.hasExpiry = true
			newObj.expiresAt = existing.expiresAt
		}
		e.touchVersionLocked(newObj)
		db.items[key] = newObj
		e.appendAOFLocked(dbIdx, args)
		if returnOld {
			return oldReply
		}
		return statusVal("OK")

	case "MGET":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'mget' command")
		}
		out := make([]RedisValue, len(args)-1)
		for i, k := range args[1:] {
			obj := e.getLiveObjectLocked(db, k, now)
			if obj == nil || obj.kind != kindString {
				out[i] = nullVal()
			} else {
				out[i] = bulkVal(obj.strVal)
			}
		}
		return arrayVal(out)

	case "MSET":
		if len(args) < 3 || (len(args)-1)%2 != 0 {
			return errVal("ERR wrong number of arguments for 'mset' command")
		}
		for i := 1; i+1 < len(args); i += 2 {
			obj := &redisObject{kind: kindString, strVal: args[i+1]}
			e.touchVersionLocked(obj)
			db.items[args[i]] = obj
		}
		e.appendAOFLocked(dbIdx, args)
		return statusVal("OK")

	case "APPEND":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'append' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			obj = &redisObject{kind: kindString}
			db.items[args[1]] = obj
		} else if obj.kind != kindString {
			return errVal(ErrWrongType.Error())
		}
		obj.strVal += args[2]
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(int64(len(obj.strVal)))

	case "INCR", "DECR", "INCRBY", "DECRBY":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for counter command")
		}
		delta := int64(1)
		if cmd == "DECR" {
			delta = -1
		} else if cmd == "INCRBY" || cmd == "DECRBY" {
			if len(args) < 3 {
				return errVal("ERR wrong number of arguments for counter command")
			}
			d, err := strconv.ParseInt(args[2], 10, 64)
			if err != nil {
				return errVal("ERR value is not an integer or out of range")
			}
			if cmd == "DECRBY" {
				delta = -d
			} else {
				delta = d
			}
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		var cur int64
		if obj != nil {
			if obj.kind != kindString {
				return errVal(ErrWrongType.Error())
			}
			parsed, err := strconv.ParseInt(obj.strVal, 10, 64)
			if err != nil {
				return errVal("ERR value is not an integer or out of range")
			}
			cur = parsed
		} else {
			obj = &redisObject{kind: kindString}
			db.items[args[1]] = obj
		}
		cur += delta
		obj.strVal = strconv.FormatInt(cur, 10)
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(cur)

	// -------------------------------------------------------------------------
	// 2. Hashes
	// -------------------------------------------------------------------------
	case "HSET", "HMSET":
		if len(args) < 4 || (len(args)-2)%2 != 0 {
			return errVal("ERR wrong number of arguments for 'hset' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			obj = &redisObject{kind: kindHash, hashVal: make(map[string]string)}
			db.items[args[1]] = obj
		} else if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		var added int64
		for i := 2; i+1 < len(args); i += 2 {
			field, val := args[i], args[i+1]
			if _, existed := obj.hashVal[field]; !existed {
				added++
			}
			obj.hashVal[field] = val
		}
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		if cmd == "HMSET" {
			return statusVal("OK")
		}
		return intVal(added)

	case "HGET":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'hget' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return nullVal()
		}
		if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		val, ok := obj.hashVal[args[2]]
		if !ok {
			return nullVal()
		}
		return bulkVal(val)

	case "HMGET":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'hmget' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj != nil && obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		out := make([]RedisValue, len(args)-2)
		for i, f := range args[2:] {
			if obj == nil {
				out[i] = nullVal()
			} else if v, ok := obj.hashVal[f]; ok {
				out[i] = bulkVal(v)
			} else {
				out[i] = nullVal()
			}
		}
		return arrayVal(out)

	case "HGETALL":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'hgetall' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return arrayVal(nil)
		}
		if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		keys := make([]string, 0, len(obj.hashVal))
		for k := range obj.hashVal {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]RedisValue, 0, len(keys)*2)
		for _, k := range keys {
			out = append(out, bulkVal(k), bulkVal(obj.hashVal[k]))
		}
		return arrayVal(out)

	case "HDEL":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'hdel' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		var removed int64
		for _, f := range args[2:] {
			if _, ok := obj.hashVal[f]; ok {
				delete(obj.hashVal, f)
				removed++
			}
		}
		if len(obj.hashVal) == 0 {
			delete(db.items, args[1])
		} else if removed > 0 {
			e.touchVersionLocked(obj)
		}
		if removed > 0 {
			e.appendAOFLocked(dbIdx, args)
		}
		return intVal(removed)

	case "HEXISTS":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'hexists' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		if _, ok := obj.hashVal[args[2]]; ok {
			return intVal(1)
		}
		return intVal(0)

	case "HINCRBY":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for 'hincrby' command")
		}
		delta, err := strconv.ParseInt(args[3], 10, 64)
		if err != nil {
			return errVal("ERR value is not an integer or out of range")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			obj = &redisObject{kind: kindHash, hashVal: make(map[string]string)}
			db.items[args[1]] = obj
		} else if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		var cur int64
		if raw, ok := obj.hashVal[args[2]]; ok {
			parsed, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return errVal("ERR hash value is not an integer")
			}
			cur = parsed
		}
		cur += delta
		obj.hashVal[args[2]] = strconv.FormatInt(cur, 10)
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(cur)

	case "HLEN":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'hlen' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		return intVal(int64(len(obj.hashVal)))

	case "HKEYS", "HVALS":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for hash command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return arrayVal(nil)
		}
		if obj.kind != kindHash {
			return errVal(ErrWrongType.Error())
		}
		keys := make([]string, 0, len(obj.hashVal))
		for k := range obj.hashVal {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]RedisValue, len(keys))
		for i, k := range keys {
			if cmd == "HKEYS" {
				out[i] = bulkVal(k)
			} else {
				out[i] = bulkVal(obj.hashVal[k])
			}
		}
		return arrayVal(out)

	// -------------------------------------------------------------------------
	// 3. Lists (Doubly-Ended Deques)
	// -------------------------------------------------------------------------
	case "LPUSH", "RPUSH":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for push command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			obj = &redisObject{kind: kindList}
			db.items[args[1]] = obj
		} else if obj.kind != kindList {
			return errVal(ErrWrongType.Error())
		}
		for _, v := range args[2:] {
			if cmd == "LPUSH" {
				obj.listVal = append([]string{v}, obj.listVal...)
			} else {
				obj.listVal = append(obj.listVal, v)
			}
		}
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(int64(len(obj.listVal)))

	case "LPOP", "RPOP":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for pop command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil || len(obj.listVal) == 0 {
			return nullVal()
		}
		if obj.kind != kindList {
			return errVal(ErrWrongType.Error())
		}
		var val string
		if cmd == "LPOP" {
			val = obj.listVal[0]
			obj.listVal = obj.listVal[1:]
		} else {
			last := len(obj.listVal) - 1
			val = obj.listVal[last]
			obj.listVal = obj.listVal[:last]
		}
		if len(obj.listVal) == 0 {
			delete(db.items, args[1])
		} else {
			e.touchVersionLocked(obj)
		}
		e.appendAOFLocked(dbIdx, args)
		return bulkVal(val)

	case "LLEN":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'llen' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindList {
			return errVal(ErrWrongType.Error())
		}
		return intVal(int64(len(obj.listVal)))

	case "LINDEX":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'lindex' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return nullVal()
		}
		if obj.kind != kindList {
			return errVal(ErrWrongType.Error())
		}
		idx, err := strconv.Atoi(args[2])
		if err != nil {
			return errVal("ERR value is not an integer or out of range")
		}
		n := len(obj.listVal)
		if idx < 0 {
			idx = n + idx
		}
		if idx < 0 || idx >= n {
			return nullVal()
		}
		return bulkVal(obj.listVal[idx])

	case "LRANGE":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for 'lrange' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return arrayVal(nil)
		}
		if obj.kind != kindList {
			return errVal(ErrWrongType.Error())
		}
		startIdx, err1 := strconv.Atoi(args[2])
		stopIdx, err2 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil {
			return errVal("ERR value is not an integer or out of range")
		}
		n := len(obj.listVal)
		if n == 0 {
			return arrayVal(nil)
		}
		if startIdx < 0 {
			startIdx = n + startIdx
		}
		if stopIdx < 0 {
			stopIdx = n + stopIdx
		}
		if startIdx < 0 {
			startIdx = 0
		}
		if stopIdx >= n {
			stopIdx = n - 1
		}
		if startIdx > stopIdx || startIdx >= n {
			return arrayVal(nil)
		}
		slice := obj.listVal[startIdx : stopIdx+1]
		out := make([]RedisValue, len(slice))
		for i, v := range slice {
			out[i] = bulkVal(v)
		}
		return arrayVal(out)

	// -------------------------------------------------------------------------
	// 4. Sets
	// -------------------------------------------------------------------------
	case "SADD":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'sadd' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			obj = &redisObject{kind: kindSet, setVal: make(map[string]struct{})}
			db.items[args[1]] = obj
		} else if obj.kind != kindSet {
			return errVal(ErrWrongType.Error())
		}
		var added int64
		for _, m := range args[2:] {
			if _, exists := obj.setVal[m]; !exists {
				obj.setVal[m] = struct{}{}
				added++
			}
		}
		if added > 0 {
			e.touchVersionLocked(obj)
			e.appendAOFLocked(dbIdx, args)
		}
		return intVal(added)

	case "SREM":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'srem' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindSet {
			return errVal(ErrWrongType.Error())
		}
		var removed int64
		for _, m := range args[2:] {
			if _, exists := obj.setVal[m]; exists {
				delete(obj.setVal, m)
				removed++
			}
		}
		if len(obj.setVal) == 0 {
			delete(db.items, args[1])
		} else if removed > 0 {
			e.touchVersionLocked(obj)
		}
		if removed > 0 {
			e.appendAOFLocked(dbIdx, args)
		}
		return intVal(removed)

	case "SISMEMBER":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'sismember' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindSet {
			return errVal(ErrWrongType.Error())
		}
		if _, ok := obj.setVal[args[2]]; ok {
			return intVal(1)
		}
		return intVal(0)

	case "SCARD":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'scard' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindSet {
			return errVal(ErrWrongType.Error())
		}
		return intVal(int64(len(obj.setVal)))

	case "SMEMBERS":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'smembers' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return arrayVal(nil)
		}
		if obj.kind != kindSet {
			return errVal(ErrWrongType.Error())
		}
		members := make([]string, 0, len(obj.setVal))
		for m := range obj.setVal {
			members = append(members, m)
		}
		sort.Strings(members)
		out := make([]RedisValue, len(members))
		for i, m := range members {
			out[i] = bulkVal(m)
		}
		return arrayVal(out)

	case "SINTER", "SUNION", "SDIFF":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for set operation")
		}
		sets := make([]map[string]struct{}, 0, len(args)-1)
		for _, k := range args[1:] {
			obj := e.getLiveObjectLocked(db, k, now)
			if obj == nil {
				sets = append(sets, nil)
				continue
			}
			if obj.kind != kindSet {
				return errVal(ErrWrongType.Error())
			}
			sets = append(sets, obj.setVal)
		}
		result := make(map[string]struct{})
		switch cmd {
		case "SUNION":
			for _, s := range sets {
				for m := range s {
					result[m] = struct{}{}
				}
			}
		case "SINTER":
			if len(sets) > 0 && sets[0] != nil {
				for m := range sets[0] {
					inAll := true
					for _, other := range sets[1:] {
						if other == nil {
							inAll = false
							break
						}
						if _, ok := other[m]; !ok {
							inAll = false
							break
						}
					}
					if inAll {
						result[m] = struct{}{}
					}
				}
			}
		case "SDIFF":
			if len(sets) > 0 && sets[0] != nil {
				for m := range sets[0] {
					inOther := false
					for _, other := range sets[1:] {
						if other != nil {
							if _, ok := other[m]; ok {
								inOther = true
								break
							}
						}
					}
					if !inOther {
						result[m] = struct{}{}
					}
				}
			}
		}
		members := make([]string, 0, len(result))
		for m := range result {
			members = append(members, m)
		}
		sort.Strings(members)
		out := make([]RedisValue, len(members))
		for i, m := range members {
			out[i] = bulkVal(m)
		}
		return arrayVal(out)

	// -------------------------------------------------------------------------
	// 5. Sorted Sets (ZSET)
	// -------------------------------------------------------------------------
	case "ZADD":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for 'zadd' command")
		}
		key := args[1]
		idx := 2
		var nx, xx bool
		for idx < len(args) {
			u := strings.ToUpper(args[idx])
			if u == "NX" {
				nx = true
				idx++
			} else if u == "XX" {
				xx = true
				idx++
			} else {
				break
			}
		}
		if (len(args)-idx)%2 != 0 || idx >= len(args) {
			return errVal("ERR syntax error")
		}
		obj := e.getLiveObjectLocked(db, key, now)
		if obj == nil {
			obj = &redisObject{kind: kindZSet, zsetVal: make(map[string]float64)}
			db.items[key] = obj
		} else if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		var added int64
		for i := idx; i+1 < len(args); i += 2 {
			score, err := strconv.ParseFloat(args[i], 64)
			if err != nil {
				return errVal("ERR value is not a valid float")
			}
			member := args[i+1]
			_, exists := obj.zsetVal[member]
			if nx && exists {
				continue
			}
			if xx && !exists {
				continue
			}
			if !exists {
				added++
			}
			obj.zsetVal[member] = score
		}
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return intVal(added)

	case "ZINCRBY":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for 'zincrby' command")
		}
		delta, err := strconv.ParseFloat(args[2], 64)
		if err != nil {
			return errVal("ERR value is not a valid float")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			obj = &redisObject{kind: kindZSet, zsetVal: make(map[string]float64)}
			db.items[args[1]] = obj
		} else if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		newScore := obj.zsetVal[args[3]] + delta
		obj.zsetVal[args[3]] = newScore
		e.touchVersionLocked(obj)
		e.appendAOFLocked(dbIdx, args)
		return bulkVal(strconv.FormatFloat(newScore, 'f', -1, 64))

	case "ZREM":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'zrem' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		var removed int64
		for _, m := range args[2:] {
			if _, ok := obj.zsetVal[m]; ok {
				delete(obj.zsetVal, m)
				removed++
			}
		}
		if len(obj.zsetVal) == 0 {
			delete(db.items, args[1])
		} else if removed > 0 {
			e.touchVersionLocked(obj)
		}
		if removed > 0 {
			e.appendAOFLocked(dbIdx, args)
		}
		return intVal(removed)

	case "ZSCORE":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for 'zscore' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return nullVal()
		}
		if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		sc, ok := obj.zsetVal[args[2]]
		if !ok {
			return nullVal()
		}
		return bulkVal(strconv.FormatFloat(sc, 'f', -1, 64))

	case "ZCARD":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'zcard' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		return intVal(int64(len(obj.zsetVal)))

	case "ZRANK", "ZREVRANK":
		if len(args) < 3 {
			return errVal("ERR wrong number of arguments for rank command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return nullVal()
		}
		if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		sorted := sortedZMembers(obj.zsetVal, cmd == "ZREVRANK")
		for i, zm := range sorted {
			if zm.Member == args[2] {
				return intVal(int64(i))
			}
		}
		return nullVal()

	case "ZRANGE", "ZREVRANGE":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for range command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return arrayVal(nil)
		}
		if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		startIdx, err1 := strconv.Atoi(args[2])
		stopIdx, err2 := strconv.Atoi(args[3])
		if err1 != nil || err2 != nil {
			return errVal("ERR value is not an integer or out of range")
		}
		withScores := len(args) >= 5 && strings.EqualFold(args[4], "WITHSCORES")
		sorted := sortedZMembers(obj.zsetVal, cmd == "ZREVRANGE")
		n := len(sorted)
		if n == 0 {
			return arrayVal(nil)
		}
		if startIdx < 0 {
			startIdx = n + startIdx
		}
		if stopIdx < 0 {
			stopIdx = n + stopIdx
		}
		if startIdx < 0 {
			startIdx = 0
		}
		if stopIdx >= n {
			stopIdx = n - 1
		}
		if startIdx > stopIdx || startIdx >= n {
			return arrayVal(nil)
		}
		slice := sorted[startIdx : stopIdx+1]
		var out []RedisValue
		for _, zm := range slice {
			out = append(out, bulkVal(zm.Member))
			if withScores {
				out = append(out, bulkVal(strconv.FormatFloat(zm.Score, 'f', -1, 64)))
			}
		}
		return arrayVal(out)

	case "ZRANGEBYSCORE", "ZCOUNT":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for zrangebyscore/zcount")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			if cmd == "ZCOUNT" {
				return intVal(0)
			}
			return arrayVal(nil)
		}
		if obj.kind != kindZSet {
			return errVal(ErrWrongType.Error())
		}
		minScore, err1 := parseRedisScoreBound(args[2], false)
		maxScore, err2 := parseRedisScoreBound(args[3], true)
		if err1 != nil || err2 != nil {
			return errVal("ERR min or max is not a float")
		}
		withScores := len(args) >= 5 && strings.EqualFold(args[4], "WITHSCORES")
		sorted := sortedZMembers(obj.zsetVal, false)
		var out []RedisValue
		var count int64
		for _, zm := range sorted {
			if zm.Score >= minScore && zm.Score <= maxScore {
				count++
				if cmd == "ZRANGEBYSCORE" {
					out = append(out, bulkVal(zm.Member))
					if withScores {
						out = append(out, bulkVal(strconv.FormatFloat(zm.Score, 'f', -1, 64)))
					}
				}
			}
		}
		if cmd == "ZCOUNT" {
			return intVal(count)
		}
		return arrayVal(out)

	// -------------------------------------------------------------------------
	// 6. Redis Streams (XADD / XLEN / XRANGE / XREAD)
	// -------------------------------------------------------------------------
	case "XADD":
		if len(args) < 5 || (len(args)-3)%2 != 0 {
			return errVal("ERR wrong number of arguments for 'xadd' command")
		}
		key := args[1]
		idSpec := args[2]
		obj := e.getLiveObjectLocked(db, key, now)
		if obj == nil {
			obj = &redisObject{kind: kindStream}
			db.items[key] = obj
		} else if obj.kind != kindStream {
			return errVal(ErrWrongType.Error())
		}
		entryID := idSpec
		if idSpec == "*" {
			ms := now.UnixMilli()
			if ms == obj.lastSeqMS {
				obj.lastSeqNo++
			} else {
				obj.lastSeqMS = ms
				obj.lastSeqNo = 0
			}
			entryID = fmt.Sprintf("%d-%d", obj.lastSeqMS, obj.lastSeqNo)
		}
		fields := make(map[string]string, (len(args)-3)/2)
		order := make([]string, 0, (len(args)-3)/2)
		for i := 3; i+1 < len(args); i += 2 {
			fields[args[i]] = args[i+1]
			order = append(order, args[i])
		}
		obj.streamVal = append(obj.streamVal, StreamEntry{
			ID:     entryID,
			Fields: fields,
			Order:  order,
		})
		e.touchVersionLocked(obj)
		reconstructed := append([]string{"XADD", key, entryID}, args[3:]...)
		e.appendAOFLocked(dbIdx, reconstructed)
		return bulkVal(entryID)

	case "XLEN":
		if len(args) < 2 {
			return errVal("ERR wrong number of arguments for 'xlen' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return intVal(0)
		}
		if obj.kind != kindStream {
			return errVal(ErrWrongType.Error())
		}
		return intVal(int64(len(obj.streamVal)))

	case "XRANGE":
		if len(args) < 4 {
			return errVal("ERR wrong number of arguments for 'xrange' command")
		}
		obj := e.getLiveObjectLocked(db, args[1], now)
		if obj == nil {
			return arrayVal(nil)
		}
		if obj.kind != kindStream {
			return errVal(ErrWrongType.Error())
		}
		startID, endID := args[2], args[3]
		var out []RedisValue
		for _, ent := range obj.streamVal {
			if (startID == "-" || ent.ID >= startID) && (endID == "+" || ent.ID <= endID) {
				kv := make([]RedisValue, 0, len(ent.Order)*2)
				for _, k := range ent.Order {
					kv = append(kv, bulkVal(k), bulkVal(ent.Fields[k]))
				}
				out = append(out, arrayVal([]RedisValue{bulkVal(ent.ID), arrayVal(kv)}))
			}
		}
		return arrayVal(out)

	default:
		return errVal("ERR unknown command '" + cmd + "'")
	}
}

func sortedZMembers(m map[string]float64, desc bool) []ZMember {
	out := make([]ZMember, 0, len(m))
	for k, sc := range m {
		out = append(out, ZMember{Member: k, Score: sc})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			if desc {
				return out[i].Member > out[j].Member
			}
			return out[i].Member < out[j].Member
		}
		if desc {
			return out[i].Score > out[j].Score
		}
		return out[i].Score < out[j].Score
	})
	return out
}

func parseRedisScoreBound(s string, isMax bool) (float64, error) {
	s = strings.TrimSpace(strings.TrimPrefix(s, "("))
	if strings.EqualFold(s, "-inf") {
		return math.Inf(-1), nil
	}
	if strings.EqualFold(s, "+inf") || strings.EqualFold(s, "inf") {
		return math.Inf(1), nil
	}
	if s == "-" && !isMax {
		return math.Inf(-1), nil
	}
	if s == "+" && isMax {
		return math.Inf(1), nil
	}
	return strconv.ParseFloat(s, 64)
}

func matchRedisGlob(pattern, target string) bool {
	if pattern == "*" {
		return true
	}
	matched, err := path.Match(pattern, target)
	if err == nil {
		return matched
	}
	return pattern == target
}

// ============================================================================
// Pillar 2: Atomic MULTI/EXEC/WATCH Transactions, Distributed Locks & Rate Limiter
// ============================================================================

// RedisTx represents an in-process MULTI/EXEC/WATCH transaction on RedisEngine.
type RedisTx struct {
	engine  *RedisEngine
	dbIdx   int
	watched map[string]uint64
	queued  [][]string
}

// Watch begins an optimistic-concurrency transaction watching keys on DB 0.
func (e *RedisEngine) Watch(keys ...string) *RedisTx {
	now := time.Now()
	e.mu.RLock()
	watched := make(map[string]uint64, len(keys))
	for _, k := range keys {
		watched[k] = e.keyVersionLocked(e.dbs[0], k, now)
	}
	e.mu.RUnlock()
	return &RedisTx{
		engine:  e,
		dbIdx:   0,
		watched: watched,
	}
}

// Queue appends a command to be executed atomically when Exec is called.
func (tx *RedisTx) Queue(args ...string) *RedisTx {
	tx.queued = append(tx.queued, args)
	return tx
}

// Exec executes all queued commands atomically if no watched keys were modified since Watch.
// If any watched key changed, Exec aborts and returns ErrWatchConflict.
func (tx *RedisTx) Exec(ctx context.Context) ([]RedisValue, error) {
	now := time.Now()
	tx.engine.mu.Lock()
	db := tx.engine.dbs[tx.dbIdx]
	for k, expectedVer := range tx.watched {
		if tx.engine.keyVersionLocked(db, k, now) != expectedVer {
			tx.engine.mu.Unlock()
			return nil, ErrWatchConflict
		}
	}
	results := make([]RedisValue, len(tx.queued))
	for i, cmdArgs := range tx.queued {
		results[i] = tx.engine.execLocked(tx.dbIdx, now, cmdArgs)
	}
	tx.engine.mu.Unlock()
	return results, nil
}

// AcquireLock attempts to acquire a distributed lock on key with token and ttl (`SET key token NX PX ttl`).
func (e *RedisEngine) AcquireLock(ctx context.Context, key, token string, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ms := ttl.Milliseconds()
	if ms <= 0 {
		ms = 5000
	}
	res := e.Execute(ctx, "SET", key, token, "NX", "PX", strconv.FormatInt(ms, 10))
	if res.Type == RedisTypeStatus && res.Str == "OK" {
		e.emitEvent(ctx, "redis.lock.acquired", map[string]any{"key": key, "ttl_ms": ms})
		return true, nil
	}
	return false, nil
}

// ReleaseLock atomically releases key ONLY if its current value equals token (Compare-And-Delete).
func (e *RedisEngine) ReleaseLock(ctx context.Context, key, token string) error {
	now := time.Now()
	e.mu.Lock()
	db := e.dbs[0]
	obj := e.getLiveObjectLocked(db, key, now)
	if obj == nil || obj.kind != kindString || obj.strVal != token {
		e.mu.Unlock()
		return ErrLockNotHeld
	}
	delete(db.items, key)
	e.appendAOFLocked(0, []string{"DEL", key})
	e.mu.Unlock()
	e.emitEvent(ctx, "redis.lock.released", map[string]any{"key": key})
	return nil
}

// RefreshLock atomically extends the TTL of key ONLY if its current value equals token.
func (e *RedisEngine) RefreshLock(ctx context.Context, key, token string, ttl time.Duration) error {
	now := time.Now()
	ms := ttl.Milliseconds()
	if ms <= 0 {
		ms = 5000
	}
	e.mu.Lock()
	db := e.dbs[0]
	obj := e.getLiveObjectLocked(db, key, now)
	if obj == nil || obj.kind != kindString || obj.strVal != token {
		e.mu.Unlock()
		return ErrLockNotHeld
	}
	obj.hasExpiry = true
	obj.expiresAt = now.Add(time.Duration(ms) * time.Millisecond)
	e.touchVersionLocked(obj)
	e.appendAOFLocked(0, []string{"PEXPIRE", key, strconv.FormatInt(ms, 10)})
	e.mu.Unlock()
	return nil
}

// AllowRateLimit performs an atomic sliding-window rate-limit check backed by a Sorted Set (ZSET).
func (e *RedisEngine) AllowRateLimit(ctx context.Context, key string, limit int, window time.Duration) RateLimitResult {
	if limit <= 0 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	now := time.Now()
	nowNano := float64(now.UnixNano())
	cutoffNano := float64(now.Add(-window).UnixNano())

	e.mu.Lock()
	defer e.mu.Unlock()

	db := e.dbs[0]
	obj := e.getLiveObjectLocked(db, key, now)
	if obj == nil || obj.kind != kindZSet {
		obj = &redisObject{kind: kindZSet, zsetVal: make(map[string]float64)}
		db.items[key] = obj
	}

	// Evict timestamps older than the sliding window
	for member, score := range obj.zsetVal {
		if score < cutoffNano {
			delete(obj.zsetVal, member)
		}
	}

	currentCount := len(obj.zsetVal)
	if currentCount >= limit {
		return RateLimitResult{
			Allowed:       false,
			Remaining:     0,
			TotalInWindow: currentCount,
			ResetAfter:    window,
		}
	}

	memberID := fmt.Sprintf("%d-%d", now.UnixNano(), e.versionSeq.Add(1))
	obj.zsetVal[memberID] = nowNano
	obj.hasExpiry = true
	obj.expiresAt = now.Add(window)
	total := len(obj.zsetVal)
	return RateLimitResult{
		Allowed:       true,
		Remaining:     limit - total,
		TotalInWindow: total,
		ResetAfter:    window,
	}
}

// ============================================================================
// Pillar 3: Real-Time Redis Pub/Sub (PUBLISH / SUBSCRIBE / PSUBSCRIBE)
// ============================================================================

// Subscribe creates an active subscription receiving messages published to channels.
func (e *RedisEngine) Subscribe(channels ...string) *RedisSubscription {
	sub := &RedisSubscription{
		id:       e.nextSub.Add(1),
		engine:   e,
		channels: make(map[string]bool, len(channels)),
		patterns: make(map[string]bool),
		ch:       make(chan PubSubMessage, 64),
	}
	for _, ch := range channels {
		if trimmed := strings.TrimSpace(ch); trimmed != "" {
			sub.channels[trimmed] = true
		}
	}
	e.pubsubMu.Lock()
	e.subs[sub.id] = sub
	e.pubsubMu.Unlock()
	return sub
}

// PSubscribe creates an active glob-pattern subscription (e.g. "incident:*", "user:*:alerts").
func (e *RedisEngine) PSubscribe(patterns ...string) *RedisSubscription {
	sub := &RedisSubscription{
		id:       e.nextSub.Add(1),
		engine:   e,
		channels: make(map[string]bool),
		patterns: make(map[string]bool, len(patterns)),
		ch:       make(chan PubSubMessage, 64),
	}
	for _, p := range patterns {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			sub.patterns[trimmed] = true
		}
	}
	e.pubsubMu.Lock()
	e.subs[sub.id] = sub
	e.pubsubMu.Unlock()
	return sub
}

func (e *RedisEngine) removeSubscription(id uint64) {
	e.pubsubMu.Lock()
	delete(e.subs, id)
	e.pubsubMu.Unlock()
}

// Publish dispatches payload to all matching channel and pattern subscribers, returning the number of subscribers reached.
func (e *RedisEngine) Publish(ctx context.Context, channel, payload string) int {
	channel = strings.TrimSpace(channel)
	if channel == "" {
		return 0
	}
	e.pubsubMu.RLock()
	subs := make([]*RedisSubscription, 0, len(e.subs))
	for _, s := range e.subs {
		subs = append(subs, s)
	}
	e.pubsubMu.RUnlock()

	delivered := 0
	for _, s := range subs {
		if s.channels[channel] {
			select {
			case s.ch <- PubSubMessage{Channel: channel, Payload: payload}:
				delivered++
			default:
			}
			continue
		}
		for pat := range s.patterns {
			if matchRedisGlob(pat, channel) {
				select {
				case s.ch <- PubSubMessage{Pattern: pat, Channel: channel, Payload: payload}:
					delivered++
				default:
				}
				break
			}
		}
	}
	e.emitEvent(ctx, "redis.pubsub.published", map[string]any{
		"channel":   channel,
		"delivered": delivered,
	})
	return delivered
}

// ============================================================================
// Pillar 4: TCP RESP Wire-Protocol Server (RedisServer) & Pooled/Pipelined Client (RedisClient)
// ============================================================================

// RedisServer exposes a RedisEngine over TCP speaking the standard Redis RESP wire protocol.
type RedisServer struct {
	engine *RedisEngine
	ln     net.Listener
	wg     sync.WaitGroup
	closed chan struct{}
}

// NewRedisServer starts a TCP RESP server on addr (use "127.0.0.1:0" for an ephemeral port)
// backed by engine (or a fresh in-memory RedisEngine if engine is nil).
func NewRedisServer(addr string, engine *RedisEngine) (*RedisServer, error) {
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1:0"
	}
	if engine == nil {
		var err error
		engine, err = NewRedisEngine()
		if err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &RedisServer{
		engine: engine,
		ln:     ln,
		closed: make(chan struct{}),
	}
	srv.wg.Add(1)
	go srv.acceptLoop()
	return srv, nil
}

// Addr returns the listening TCP host:port address.
func (s *RedisServer) Addr() string {
	return s.ln.Addr().String()
}

// Engine returns the underlying RedisEngine.
func (s *RedisServer) Engine() *RedisEngine {
	return s.engine
}

// Close stops accepting TCP connections and waits for active client sessions to finish.
func (s *RedisServer) Close() error {
	select {
	case <-s.closed:
		return nil
	default:
		close(s.closed)
	}
	err := s.ln.Close()
	s.wg.Wait()
	return err
}

func (s *RedisServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
				continue
			}
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer c.Close()
			s.handleConn(c)
		}(conn)
	}
}

func (s *RedisServer) handleConn(conn net.Conn) {
	br := bufio.NewReader(conn)
	bw := bufio.NewWriter(conn)
	authenticated := s.engine.password == ""
	dbIdx := 0

	var inMulti bool
	var multiQueue [][]string
	watchedVersions := make(map[string]uint64)

	for {
		args, err := readRESPCommandArgs(br)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])

		if cmd == "QUIT" {
			_ = writeRESPValue(bw, statusVal("OK"))
			_ = bw.Flush()
			return
		}

		if cmd == "AUTH" {
			if len(args) < 2 {
				_ = writeRESPValue(bw, errVal("ERR wrong number of arguments for 'auth' command"))
			} else if s.engine.password == "" || args[len(args)-1] == s.engine.password {
				authenticated = true
				_ = writeRESPValue(bw, statusVal("OK"))
			} else {
				authenticated = false
				_ = writeRESPValue(bw, errVal("WRONGPASS invalid username-password pair"))
			}
			_ = bw.Flush()
			continue
		}

		if !authenticated {
			_ = writeRESPValue(bw, errVal("NOAUTH Authentication required."))
			_ = bw.Flush()
			continue
		}

		switch cmd {
		case "SELECT":
			if len(args) < 2 {
				_ = writeRESPValue(bw, errVal("ERR wrong number of arguments for 'select' command"))
			} else if idx, err := strconv.Atoi(args[1]); err != nil || idx < 0 || idx >= len(s.engine.dbs) {
				_ = writeRESPValue(bw, errVal("ERR DB index is out of range"))
			} else {
				dbIdx = idx
				_ = writeRESPValue(bw, statusVal("OK"))
			}
			_ = bw.Flush()
			continue

		case "WATCH":
			if inMulti {
				_ = writeRESPValue(bw, errVal("ERR WATCH inside MULTI is not allowed"))
				_ = bw.Flush()
				continue
			}
			now := time.Now()
			s.engine.mu.RLock()
			for _, k := range args[1:] {
				watchedVersions[k] = s.engine.keyVersionLocked(s.engine.dbs[dbIdx], k, now)
			}
			s.engine.mu.RUnlock()
			_ = writeRESPValue(bw, statusVal("OK"))
			_ = bw.Flush()
			continue

		case "UNWATCH":
			watchedVersions = make(map[string]uint64)
			_ = writeRESPValue(bw, statusVal("OK"))
			_ = bw.Flush()
			continue

		case "MULTI":
			if inMulti {
				_ = writeRESPValue(bw, errVal("ERR MULTI calls can not be nested"))
			} else {
				inMulti = true
				multiQueue = nil
				_ = writeRESPValue(bw, statusVal("OK"))
			}
			_ = bw.Flush()
			continue

		case "DISCARD":
			if !inMulti {
				_ = writeRESPValue(bw, errVal("ERR DISCARD without MULTI"))
			} else {
				inMulti = false
				multiQueue = nil
				watchedVersions = make(map[string]uint64)
				_ = writeRESPValue(bw, statusVal("OK"))
			}
			_ = bw.Flush()
			continue

		case "EXEC":
			if !inMulti {
				_ = writeRESPValue(bw, errVal("ERR EXEC without MULTI"))
				_ = bw.Flush()
				continue
			}
			inMulti = false
			queued := multiQueue
			multiQueue = nil

			now := time.Now()
			s.engine.mu.Lock()
			conflict := false
			for k, ver := range watchedVersions {
				if s.engine.keyVersionLocked(s.engine.dbs[dbIdx], k, now) != ver {
					conflict = true
					break
				}
			}
			watchedVersions = make(map[string]uint64)
			if conflict {
				s.engine.mu.Unlock()
				// Null array (*-1\r\n) signals WATCH abort in Redis RESP
				_, _ = bw.WriteString("*-1\r\n")
				_ = bw.Flush()
				continue
			}
			replies := make([]RedisValue, len(queued))
			for i, qArgs := range queued {
				replies[i] = s.engine.execLocked(dbIdx, now, qArgs)
			}
			s.engine.mu.Unlock()
			_ = writeRESPValue(bw, arrayVal(replies))
			_ = bw.Flush()
			continue
		}

		if inMulti {
			multiQueue = append(multiQueue, args)
			_ = writeRESPValue(bw, statusVal("QUEUED"))
			_ = bw.Flush()
			continue
		}

		reply := s.engine.ExecuteDB(context.Background(), dbIdx, args...)
		_ = writeRESPValue(bw, reply)
		_ = bw.Flush()
	}
}

func readRESPCommandArgs(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return nil, nil
	}
	if line[0] != '*' {
		// Inline command support (e.g. "PING\r\n")
		return strings.Fields(line), nil
	}
	count, err := strconv.Atoi(line[1:])
	if err != nil || count < 0 || count > 16384 {
		return nil, errors.New("redis: invalid RESP array count")
	}
	args := make([]string, 0, count)
	for i := 0; i < count; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimSuffix(strings.TrimSuffix(hdr, "\n"), "\r")
		if len(hdr) == 0 || hdr[0] != '$' {
			return nil, errors.New("redis: expected '$' bulk string in command array")
		}
		n, err := strconv.Atoi(hdr[1:])
		if err != nil || n < 0 {
			return nil, errors.New("redis: invalid bulk string length")
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:n]))
	}
	return args, nil
}

func writeRESPArrayBuf(buf *bytes.Buffer, args []string) {
	buf.WriteByte('*')
	buf.WriteString(strconv.Itoa(len(args)))
	buf.WriteString("\r\n")
	for _, a := range args {
		buf.WriteByte('$')
		buf.WriteString(strconv.Itoa(len(a)))
		buf.WriteString("\r\n")
		buf.WriteString(a)
		buf.WriteString("\r\n")
	}
}

func writeRESPValue(w *bufio.Writer, v RedisValue) error {
	switch v.Type {
	case RedisTypeStatus:
		_, err := fmt.Fprintf(w, "+%s\r\n", v.Str)
		return err
	case RedisTypeError:
		_, err := fmt.Fprintf(w, "-%s\r\n", v.Str)
		return err
	case RedisTypeInteger:
		_, err := fmt.Fprintf(w, ":%d\r\n", v.Int)
		return err
	case RedisTypeNull:
		_, err := w.WriteString("$-1\r\n")
		return err
	case RedisTypeBulk:
		_, err := fmt.Fprintf(w, "$%d\r\n%s\r\n", len(v.Str), v.Str)
		return err
	case RedisTypeArray:
		if _, err := fmt.Fprintf(w, "*%d\r\n", len(v.Array)); err != nil {
			return err
		}
		for _, elem := range v.Array {
			if err := writeRESPValue(w, elem); err != nil {
				return err
			}
		}
		return nil
	default:
		_, err := fmt.Fprintf(w, "+%s\r\n", v.Str)
		return err
	}
}

func readRESPWireReply(r *bufio.Reader) (RedisValue, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return RedisValue{}, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if len(line) == 0 {
		return RedisValue{}, errors.New("redis: empty RESP reply line")
	}
	prefix := line[0]
	body := line[1:]
	switch prefix {
	case '+':
		return statusVal(body), nil
	case '-':
		return errVal(body), fmt.Errorf("redis: %s", body)
	case ':':
		n, err := strconv.ParseInt(body, 10, 64)
		if err != nil {
			return RedisValue{}, err
		}
		return intVal(n), nil
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return RedisValue{}, err
		}
		if n < 0 {
			return nullVal(), nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return RedisValue{}, err
		}
		return bulkVal(string(buf[:n])), nil
	case '*':
		n, err := strconv.Atoi(body)
		if err != nil {
			return RedisValue{}, err
		}
		if n < 0 {
			return nullVal(), ErrWatchConflict
		}
		items := make([]RedisValue, n)
		for i := 0; i < n; i++ {
			elem, err := readRESPWireReply(r)
			if err != nil && elem.Type != RedisTypeError {
				return RedisValue{}, err
			}
			items[i] = elem
		}
		return arrayVal(items), nil
	default:
		return RedisValue{}, fmt.Errorf("redis: unexpected RESP prefix %q", prefix)
	}
}

// ---------------------------------------------------------------------------
// RedisClient: Connection-Pooled & Pipelined Redis Client
// ---------------------------------------------------------------------------

type pooledRedisConn struct {
	conn net.Conn
	br   *bufio.Reader
	bw   *bufio.Writer
}

// RedisClientOptions configures a pooled RedisClient.
type RedisClientOptions struct {
	Addr     string
	Password string
	DB       int
	PoolSize int
	Timeout  time.Duration
}

// RedisClient is a connection-pooled, pipelined Redis client that can operate either
// over TCP against any Redis/Valkey server or directly against an in-process *RedisEngine.
type RedisClient struct {
	opts   RedisClientOptions
	engine *RedisEngine

	poolMu sync.Mutex
	idle   []*pooledRedisConn
	closed bool
}

// NewRedisClient creates a pooled TCP RedisClient.
func NewRedisClient(opts RedisClientOptions) *RedisClient {
	if opts.PoolSize <= 0 {
		opts.PoolSize = 16
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 3 * time.Second
	}
	return &RedisClient{
		opts: opts,
	}
}

// NewEmbeddedRedisClient wraps an in-process *RedisEngine with the full RedisClient & Pipeline API
// with zero network serialization overhead.
func NewEmbeddedRedisClient(engine *RedisEngine) *RedisClient {
	return &RedisClient{
		engine: engine,
		opts:   RedisClientOptions{Timeout: 3 * time.Second},
	}
}

// Engine returns the underlying in-process *RedisEngine if running in embedded mode.
func (c *RedisClient) Engine() *RedisEngine {
	return c.engine
}

// Close closes all pooled TCP connections.
func (c *RedisClient) Close() error {
	c.poolMu.Lock()
	defer c.poolMu.Unlock()
	c.closed = true
	for _, pc := range c.idle {
		_ = pc.conn.Close()
	}
	c.idle = nil
	return nil
}

func (c *RedisClient) getConn(ctx context.Context) (*pooledRedisConn, error) {
	c.poolMu.Lock()
	if c.closed {
		c.poolMu.Unlock()
		return nil, errors.New("redis: client is closed")
	}
	n := len(c.idle)
	if n > 0 {
		pc := c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.poolMu.Unlock()
		return pc, nil
	}
	c.poolMu.Unlock()

	d := net.Dialer{Timeout: c.opts.Timeout}
	rawConn, err := d.DialContext(ctx, "tcp", c.opts.Addr)
	if err != nil {
		return nil, err
	}
	pc := &pooledRedisConn{
		conn: rawConn,
		br:   bufio.NewReader(rawConn),
		bw:   bufio.NewWriter(rawConn),
	}
	if c.opts.Password != "" {
		if _, err := c.roundTripConn(ctx, pc, []string{"AUTH", c.opts.Password}); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
	}
	if c.opts.DB > 0 {
		if _, err := c.roundTripConn(ctx, pc, []string{"SELECT", strconv.Itoa(c.opts.DB)}); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
	}
	return pc, nil
}

func (c *RedisClient) putConn(pc *pooledRedisConn, unhealthy bool) {
	if pc == nil {
		return
	}
	if unhealthy {
		_ = pc.conn.Close()
		return
	}
	c.poolMu.Lock()
	if c.closed || len(c.idle) >= c.opts.PoolSize {
		c.poolMu.Unlock()
		_ = pc.conn.Close()
		return
	}
	c.idle = append(c.idle, pc)
	c.poolMu.Unlock()
}

func (c *RedisClient) roundTripConn(ctx context.Context, pc *pooledRedisConn, args []string) (RedisValue, error) {
	deadline := time.Now().Add(c.opts.Timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = pc.conn.SetDeadline(deadline)

	var buf bytes.Buffer
	writeRESPArrayBuf(&buf, args)
	if _, err := pc.bw.Write(buf.Bytes()); err != nil {
		return RedisValue{}, err
	}
	if err := pc.bw.Flush(); err != nil {
		return RedisValue{}, err
	}
	return readRESPWireReply(pc.br)
}

// Do executes any Redis command and returns the parsed RedisValue reply.
func (c *RedisClient) Do(ctx context.Context, args ...string) (RedisValue, error) {
	if err := ctx.Err(); err != nil {
		return RedisValue{}, err
	}
	if c.engine != nil {
		res := c.engine.ExecuteDB(ctx, c.opts.DB, args...)
		if res.Type == RedisTypeError {
			return res, fmt.Errorf("redis: %s", res.Str)
		}
		return res, nil
	}
	pc, err := c.getConn(ctx)
	if err != nil {
		return RedisValue{}, err
	}
	val, err := c.roundTripConn(ctx, pc, args)
	if err != nil && val.Type != RedisTypeError {
		c.putConn(pc, true)
		return RedisValue{}, err
	}
	c.putConn(pc, false)
	return val, err
}

// Pipeline batches multiple Redis commands into a single network round-trip.
type RedisPipeline struct {
	client *RedisClient
	cmds   [][]string
}

// Pipeline creates a new command pipeline bound to c.
func (c *RedisClient) Pipeline() *RedisPipeline {
	return &RedisPipeline{client: c}
}

// Queue appends a command to the pipeline.
func (p *RedisPipeline) Queue(args ...string) *RedisPipeline {
	p.cmds = append(p.cmds, args)
	return p
}

// Exec flushes all queued commands in a single network write and reads all replies in order.
func (p *RedisPipeline) Exec(ctx context.Context) ([]RedisValue, error) {
	if len(p.cmds) == 0 {
		return nil, nil
	}
	if p.client.engine != nil {
		out := make([]RedisValue, len(p.cmds))
		var firstErr error
		for i, cmdArgs := range p.cmds {
			res := p.client.engine.ExecuteDB(ctx, p.client.opts.DB, cmdArgs...)
			out[i] = res
			if res.Type == RedisTypeError && firstErr == nil {
				firstErr = fmt.Errorf("redis: %s", res.Str)
			}
		}
		return out, firstErr
	}

	pc, err := p.client.getConn(ctx)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(p.client.opts.Timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = pc.conn.SetDeadline(deadline)

	var buf bytes.Buffer
	for _, cmdArgs := range p.cmds {
		writeRESPArrayBuf(&buf, cmdArgs)
	}
	if _, err := pc.bw.Write(buf.Bytes()); err != nil {
		p.client.putConn(pc, true)
		return nil, err
	}
	if err := pc.bw.Flush(); err != nil {
		p.client.putConn(pc, true)
		return nil, err
	}

	replies := make([]RedisValue, len(p.cmds))
	var firstErr error
	for i := range p.cmds {
		rep, rerr := readRESPWireReply(pc.br)
		if rerr != nil && rep.Type != RedisTypeError {
			p.client.putConn(pc, true)
			return nil, rerr
		}
		if rerr != nil && firstErr == nil {
			firstErr = rerr
		}
		replies[i] = rep
	}
	p.client.putConn(pc, false)
	return replies, firstErr
}

// ---------------------------------------------------------------------------
// Ergonomic Typed Helpers on RedisClient
// ---------------------------------------------------------------------------

// Ping sends PING to the Redis server or embedded engine.
func (c *RedisClient) Ping(ctx context.Context) error {
	v, err := c.Do(ctx, "PING")
	if err != nil {
		return err
	}
	if v.AsString() != "PONG" {
		return fmt.Errorf("redis: unexpected PING response %q", v.AsString())
	}
	return nil
}

// Get retrieves a string value by key, returning (val, true, nil) on hit or ("", false, nil) on miss.
func (c *RedisClient) Get(ctx context.Context, key string) (string, bool, error) {
	v, err := c.Do(ctx, "GET", key)
	if err != nil {
		return "", false, err
	}
	if v.IsNull() {
		return "", false, nil
	}
	return v.Str, true, nil
}

// Set stores key=value with an optional TTL (0 means no expiration).
func (c *RedisClient) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms <= 0 {
			ms = 1
		}
		_, err := c.Do(ctx, "SET", key, value, "PX", strconv.FormatInt(ms, 10))
		return err
	}
	_, err := c.Do(ctx, "SET", key, value)
	return err
}

// Del deletes one or more keys and returns the count of removed keys.
func (c *RedisClient) Del(ctx context.Context, keys ...string) (int64, error) {
	args := append([]string{"DEL"}, keys...)
	v, err := c.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.Int, nil
}

// Incr atomically increments key by 1.
func (c *RedisClient) Incr(ctx context.Context, key string) (int64, error) {
	v, err := c.Do(ctx, "INCR", key)
	if err != nil {
		return 0, err
	}
	return v.Int, nil
}

// HSet sets field=value pairs in a hash at key.
func (c *RedisClient) HSet(ctx context.Context, key string, pairs ...string) (int64, error) {
	args := append([]string{"HSET", key}, pairs...)
	v, err := c.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.Int, nil
}

// HGetAll returns all field-value pairs of the hash stored at key.
func (c *RedisClient) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	v, err := c.Do(ctx, "HGETALL", key)
	if err != nil {
		return nil, err
	}
	return v.AsStringMap(), nil
}

// Tx executes an optimistic-concurrency WATCH + MULTI/EXEC transaction on a single pinned connection
// (or directly on the embedded RedisEngine). If any watched key is modified before EXEC, Tx returns ErrWatchConflict.
func (c *RedisClient) Tx(ctx context.Context, watchKeys []string, build func(pipe *RedisPipeline) error) ([]RedisValue, error) {
	if c.engine != nil {
		rtx := c.engine.Watch(watchKeys...)
		pipe := c.Pipeline()
		if err := build(pipe); err != nil {
			return nil, err
		}
		for _, cmd := range pipe.cmds {
			rtx.Queue(cmd...)
		}
		return rtx.Exec(ctx)
	}

	pc, err := c.getConn(ctx)
	if err != nil {
		return nil, err
	}
	if len(watchKeys) > 0 {
		watchArgs := append([]string{"WATCH"}, watchKeys...)
		if _, err := c.roundTripConn(ctx, pc, watchArgs); err != nil {
			c.putConn(pc, true)
			return nil, err
		}
	}
	pipe := c.Pipeline()
	if err := build(pipe); err != nil {
		_, _ = c.roundTripConn(ctx, pc, []string{"UNWATCH"})
		c.putConn(pc, false)
		return nil, err
	}
	if _, err := c.roundTripConn(ctx, pc, []string{"MULTI"}); err != nil {
		c.putConn(pc, true)
		return nil, err
	}
	for _, cmd := range pipe.cmds {
		if _, err := c.roundTripConn(ctx, pc, cmd); err != nil {
			_, _ = c.roundTripConn(ctx, pc, []string{"DISCARD"})
			c.putConn(pc, true)
			return nil, err
		}
	}
	execVal, err := c.roundTripConn(ctx, pc, []string{"EXEC"})
	if errors.Is(err, ErrWatchConflict) {
		c.putConn(pc, false)
		return nil, ErrWatchConflict
	}
	if err != nil {
		c.putConn(pc, true)
		return nil, err
	}
	c.putConn(pc, false)
	return execVal.Array, nil
}


