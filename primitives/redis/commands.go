package redis

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Commands provides ergonomic, typed Redis methods backed by any Executor
// (*Client, *SentinelClient, *ClusterClient, or *PinnedConn).
type Commands struct {
	exec Executor
}

// NewCommands wraps any Executor with the full typed Commands API.
func NewCommands(exec Executor) Commands {
	return Commands{exec: exec}
}

// SetOptions configures conditional and TTL flags on SET.
type SetOptions struct {
	TTL      time.Duration
	ExpireAt time.Time
	NX       bool
	XX       bool
	KeepTTL  bool
	Get      bool
}

// ZMember represents a member and score in a Redis Sorted Set (ZSET).
type ZMember struct {
	Member string  `json:"member"`
	Score  float64 `json:"score"`
}

// ZAddOptions configures conditional flags on ZADD.
type ZAddOptions struct {
	NX bool
	XX bool
	GT bool
	LT bool
	CH bool
}

// ZRangeBy configures score/lex bounds and pagination for ZRANGEBYSCORE.
type ZRangeBy struct {
	Min    string
	Max    string
	Offset int64
	Count  int64
}

// GeoLocation represents a geospatial member and coordinates/metadata.
type GeoLocation struct {
	Name      string  `json:"name"`
	Longitude float64 `json:"longitude"`
	Latitude  float64 `json:"latitude"`
	Dist      float64 `json:"dist,omitempty"`
	GeoHash   int64   `json:"geohash,omitempty"`
}

// GeoSearchQuery configures GEOSEARCH queries (Redis 6.2+).
type GeoSearchQuery struct {
	Member    string // Mutually exclusive with Longitude/Latitude
	Longitude float64
	Latitude  float64
	Radius    float64 // > 0 uses BYRADIUS
	BoxWidth  float64 // > 0 with BoxHeight uses BYBOX
	BoxHeight float64
	Unit      string // "m", "km", "ft", "mi" (default "km")
	Sort      string // "ASC" or "DESC"
	Count     int
	WithCoord bool
	WithDist  bool
	WithHash  bool
}

// RoleInfo describes the replication role reported by the ROLE command.
type RoleInfo struct {
	Role     string   // "master", "slave"/"replica", or "sentinel"
	Replicas []string // host:port of connected replicas when master
	Master   string   // host:port of upstream master when replica
}

// ----------------------------------------------------------------------------
// Connection & Server Administration Commands
// ----------------------------------------------------------------------------

// Ping sends PING and verifies a PONG response.
func (c Commands) Ping(ctx context.Context) error {
	v, err := c.exec.Do(ctx, "PING")
	if err != nil {
		return err
	}
	s := v.String()
	if s != "PONG" && s != "" {
		return fmt.Errorf("%w: unexpected PING response %q", ErrProtocol, s)
	}
	return nil
}

// PingMessage sends PING <msg> and returns the echoed string.
func (c Commands) PingMessage(ctx context.Context, msg string) (string, error) {
	v, err := c.exec.Do(ctx, "PING", msg)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// Echo sends ECHO <msg> and returns the echoed string.
func (c Commands) Echo(ctx context.Context, msg string) (string, error) {
	v, err := c.exec.Do(ctx, "ECHO", msg)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// Info executes INFO [sections...] and returns the server diagnostics text.
func (c Commands) Info(ctx context.Context, sections ...string) (string, error) {
	args := make([]any, 0, 1+len(sections))
	args = append(args, "INFO")
	for _, s := range sections {
		args = append(args, s)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// DBSize returns the number of keys in the currently selected database.
func (c Commands) DBSize(ctx context.Context) (int64, error) {
	v, err := c.exec.Do(ctx, "DBSIZE")
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// FlushDB removes all keys from the current database. Pass async=true for FLUSHDB ASYNC.
func (c Commands) FlushDB(ctx context.Context, async bool) error {
	if async {
		_, err := c.exec.Do(ctx, "FLUSHDB", "ASYNC")
		return err
	}
	_, err := c.exec.Do(ctx, "FLUSHDB")
	return err
}

// FlushAll removes all keys across all databases on the target server.
func (c Commands) FlushAll(ctx context.Context, async bool) error {
	if async {
		_, err := c.exec.Do(ctx, "FLUSHALL", "ASYNC")
		return err
	}
	_, err := c.exec.Do(ctx, "FLUSHALL")
	return err
}

// Time returns the server's current UTC time via TIME.
func (c Commands) Time(ctx context.Context) (time.Time, error) {
	v, err := c.exec.Do(ctx, "TIME")
	if err != nil {
		return time.Time{}, err
	}
	vals, err := v.AsValues()
	if err != nil || len(vals) < 2 {
		return time.Time{}, fmt.Errorf("%w: invalid TIME reply", ErrProtocol)
	}
	sec, err := vals[0].AsInt64()
	if err != nil {
		return time.Time{}, err
	}
	usec, err := vals[1].AsInt64()
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, usec*1000).UTC(), nil
}

// Role executes ROLE and parses primary/replica topology details.
func (c Commands) Role(ctx context.Context) (RoleInfo, error) {
	v, err := c.exec.Do(ctx, "ROLE")
	if err != nil {
		return RoleInfo{}, err
	}
	vals, err := v.AsValues()
	if err != nil || len(vals) == 0 {
		return RoleInfo{}, fmt.Errorf("%w: invalid ROLE reply", ErrProtocol)
	}
	info := RoleInfo{Role: vals[0].String()}
	switch info.Role {
	case "master":
		if len(vals) >= 3 {
			if reps, err := vals[2].AsValues(); err == nil {
				for _, r := range reps {
					if fields, err := r.AsValues(); err == nil && len(fields) >= 2 {
						info.Replicas = append(info.Replicas, fields[0].String()+":"+fields[1].String())
					}
				}
			}
		}
	case "slave", "replica":
		if len(vals) >= 3 {
			info.Master = vals[1].String() + ":" + vals[2].String()
		}
	}
	return info, nil
}

// ClientID returns the server-assigned connection ID via CLIENT ID.
func (c Commands) ClientID(ctx context.Context) (int64, error) {
	v, err := c.exec.Do(ctx, "CLIENT", "ID")
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// ConfigGet queries server configuration parameters matching pattern.
func (c Commands) ConfigGet(ctx context.Context, pattern string) (map[string]string, error) {
	v, err := c.exec.Do(ctx, "CONFIG", "GET", pattern)
	if err != nil {
		return nil, err
	}
	return v.AsStringMap()
}

// ConfigSet updates a runtime server configuration parameter.
func (c Commands) ConfigSet(ctx context.Context, parameter, value string) error {
	_, err := c.exec.Do(ctx, "CONFIG", "SET", parameter, value)
	return err
}

// ----------------------------------------------------------------------------
// Strings, Binary Values & Atomic Counters
// ----------------------------------------------------------------------------

// Get retrieves the string value of key. Returns ("", ErrNil) if key does not exist.
func (c Commands) Get(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "GET", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// GetFound retrieves key and reports (value, true, nil) on hit or ("", false, nil) on miss.
func (c Commands) GetFound(ctx context.Context, key string) (string, bool, error) {
	s, err := c.Get(ctx, key)
	if IsNil(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return s, true, nil
}

// GetBytes retrieves binary-safe raw bytes stored at key. Returns (nil, ErrNil) if missing.
func (c Commands) GetBytes(ctx context.Context, key string) ([]byte, error) {
	v, err := c.exec.Do(ctx, "GET", key)
	if err != nil {
		return nil, err
	}
	return v.AsBytes()
}

// GetInt64 retrieves key and parses its decimal integer value. Returns (0, ErrNil) if missing.
func (c Commands) GetInt64(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "GET", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// Set stores key=value with optional TTL (0 means no expiration).
func (c Commands) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		_, err := c.exec.Do(ctx, "SET", key, value, "PX", ms)
		return err
	}
	_, err := c.exec.Do(ctx, "SET", key, value)
	return err
}

// SetBytes stores binary-safe []byte at key with optional TTL.
func (c Commands) SetBytes(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return c.Set(ctx, key, value, ttl)
}

// SetArgs executes SET with rich conditional/TTL flags (NX, XX, GET, KEEPTTL, EXAT/PXAT).
// Returns (previousOrOK, applied, err). When NX or XX prevents writing, applied is false and err is nil.
func (c Commands) SetArgs(ctx context.Context, key string, value any, opts SetOptions) (string, bool, error) {
	args := make([]any, 0, 8)
	args = append(args, "SET", key, value)
	if opts.NX {
		args = append(args, "NX")
	} else if opts.XX {
		args = append(args, "XX")
	}
	if opts.Get {
		args = append(args, "GET")
	}
	if opts.KeepTTL {
		args = append(args, "KEEPTTL")
	} else if !opts.ExpireAt.IsZero() {
		args = append(args, "PXAT", opts.ExpireAt.UnixMilli())
	} else if opts.TTL > 0 {
		ms := opts.TTL.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		args = append(args, "PX", ms)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return "", false, err
	}
	if v.IsNull() {
		// Note: When GET is set on a missing key with NX, Redis returns Null even though key WAS written!
		if opts.Get && !opts.XX {
			return "", true, nil
		}
		return "", false, nil
	}
	return v.String(), true, nil
}

// SetNX sets key=value only if key does not exist (SET ... NX).
func (c Commands) SetNX(ctx context.Context, key string, value any, ttl time.Duration) (bool, error) {
	_, ok, err := c.SetArgs(ctx, key, value, SetOptions{NX: true, TTL: ttl})
	return ok, err
}

// SetXX sets key=value only if key already exists (SET ... XX).
func (c Commands) SetXX(ctx context.Context, key string, value any, ttl time.Duration) (bool, error) {
	_, ok, err := c.SetArgs(ctx, key, value, SetOptions{XX: true, TTL: ttl})
	return ok, err
}

// GetDel atomically retrieves the string value of key and deletes key (Redis 6.2+).
func (c Commands) GetDel(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "GETDEL", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// GetEx retrieves key and updates its TTL atomically (Redis 6.2+). Pass ttl <= 0 with persist=true to remove TTL.
func (c Commands) GetEx(ctx context.Context, key string, ttl time.Duration, persist bool) (string, error) {
	var v Value
	var err error
	if persist {
		v, err = c.exec.Do(ctx, "GETEX", key, "PERSIST")
	} else if ttl > 0 {
		ms := ttl.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		v, err = c.exec.Do(ctx, "GETEX", key, "PX", ms)
	} else {
		v, err = c.exec.Do(ctx, "GETEX", key)
	}
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// MGet retrieves multiple keys in one command, preserving Null entries for missing keys.
func (c Commands) MGet(ctx context.Context, keys ...string) ([]Value, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	args := make([]any, 0, 1+len(keys))
	args = append(args, "MGET")
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	return v.AsValues()
}

// MSet atomically sets alternating key, value pairs.
func (c Commands) MSet(ctx context.Context, pairs ...any) error {
	args := make([]any, 0, 1+len(pairs))
	args = append(args, "MSET")
	args = append(args, pairs...)
	_, err := c.exec.Do(ctx, args...)
	return err
}

// MSetNX atomically sets all key, value pairs only if none of the keys exist.
func (c Commands) MSetNX(ctx context.Context, pairs ...any) (bool, error) {
	args := make([]any, 0, 1+len(pairs))
	args = append(args, "MSETNX")
	args = append(args, pairs...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// Incr increments integer key by 1.
func (c Commands) Incr(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "INCR", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// IncrBy increments integer key by delta.
func (c Commands) IncrBy(ctx context.Context, key string, delta int64) (int64, error) {
	v, err := c.exec.Do(ctx, "INCRBY", key, delta)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// Decr decrements integer key by 1.
func (c Commands) Decr(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "DECR", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// DecrBy decrements integer key by delta.
func (c Commands) DecrBy(ctx context.Context, key string, delta int64) (int64, error) {
	v, err := c.exec.Do(ctx, "DECRBY", key, delta)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// IncrByFloat increments floating-point key by delta.
func (c Commands) IncrByFloat(ctx context.Context, key string, delta float64) (float64, error) {
	v, err := c.exec.Do(ctx, "INCRBYFLOAT", key, delta)
	if err != nil {
		return 0, err
	}
	return v.AsFloat64()
}

// Append appends value to key and returns the new byte length.
func (c Commands) Append(ctx context.Context, key, value string) (int64, error) {
	v, err := c.exec.Do(ctx, "APPEND", key, value)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// StrLen returns the byte length of the string value stored at key.
func (c Commands) StrLen(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "STRLEN", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// GetRange returns the substring of key from start to end (inclusive).
func (c Commands) GetRange(ctx context.Context, key string, start, end int64) (string, error) {
	v, err := c.exec.Do(ctx, "GETRANGE", key, start, end)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// SetRange overwrites bytes starting at offset and returns the resulting string length.
func (c Commands) SetRange(ctx context.Context, key string, offset int64, value string) (int64, error) {
	v, err := c.exec.Do(ctx, "SETRANGE", key, offset, value)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// ----------------------------------------------------------------------------
// Key Management, TTLs & Safe Iteration (SCAN)
// ----------------------------------------------------------------------------

// Del synchronously deletes keys and returns the count of removed keys.
func (c Commands) Del(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 1+len(keys))
	args = append(args, "DEL")
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// Unlink asynchronously reclaims keys in the server background thread.
func (c Commands) Unlink(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 1+len(keys))
	args = append(args, "UNLINK")
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// Exists returns how many of the specified keys exist.
func (c Commands) Exists(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 1+len(keys))
	args = append(args, "EXISTS")
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// Touch updates the last-access time of keys and returns the count of existing keys touched.
func (c Commands) Touch(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 1+len(keys))
	args = append(args, "TOUCH")
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// Expire sets a millisecond-precision expiration on key via PEXPIRE.
func (c Commands) Expire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	ms := ttl.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	v, err := c.exec.Do(ctx, "PEXPIRE", key, ms)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// ExpireNX sets expiration only when key has no existing expiry (Redis 7.0+).
func (c Commands) ExpireNX(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	sec := int64(ttl / time.Second)
	if sec < 1 {
		sec = 1
	}
	v, err := c.exec.Do(ctx, "EXPIRE", key, sec, "NX")
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// ExpireAt sets an exact expiration timestamp via PEXPIREAT.
func (c Commands) ExpireAt(ctx context.Context, key string, tm time.Time) (bool, error) {
	v, err := c.exec.Do(ctx, "PEXPIREAT", key, tm.UnixMilli())
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// TTL returns the remaining time-to-live of key using millisecond-accurate PTTL:
//   - -2ns (or negative): key does not exist (-2) or has no associated expire (-1).
// Specifically: returns -2*time.Second if key doesn't exist, -1*time.Second if persistent.
func (c Commands) TTL(ctx context.Context, key string) (time.Duration, error) {
	v, err := c.exec.Do(ctx, "PTTL", key)
	if err != nil {
		return 0, err
	}
	ms, err := v.AsInt64()
	if err != nil {
		return 0, err
	}
	if ms == -2 {
		return -2 * time.Second, nil
	}
	if ms == -1 {
		return -1 * time.Second, nil
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// PTTL returns the remaining millisecond-precision time-to-live of key.
// Returns -2*time.Second if key does not exist, or -1*time.Second if persistent.
func (c Commands) PTTL(ctx context.Context, key string) (time.Duration, error) {
	return c.TTL(ctx, key)
}

// Persist removes any expiration from key.
func (c Commands) Persist(ctx context.Context, key string) (bool, error) {
	v, err := c.exec.Do(ctx, "PERSIST", key)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// Type returns the Redis data structure type of key ("string", "hash", "list", "set", "zset", "stream", or "none").
func (c Commands) Type(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "TYPE", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// Rename renames key to newKey.
func (c Commands) Rename(ctx context.Context, key, newKey string) error {
	_, err := c.exec.Do(ctx, "RENAME", key, newKey)
	return err
}

// RenameNX renames key to newKey only if newKey does not already exist.
func (c Commands) RenameNX(ctx context.Context, key, newKey string) (bool, error) {
	v, err := c.exec.Do(ctx, "RENAMENX", key, newKey)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// Copy duplicates source key into dest key (Redis 6.2+).
func (c Commands) Copy(ctx context.Context, src, dst string, replace bool) (bool, error) {
	var v Value
	var err error
	if replace {
		v, err = c.exec.Do(ctx, "COPY", src, dst, "REPLACE")
	} else {
		v, err = c.exec.Do(ctx, "COPY", src, dst)
	}
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// Scan executes cursor-based key iteration without blocking the server like KEYS.
func (c Commands) Scan(ctx context.Context, cursor uint64, match string, count int64) (uint64, []string, error) {
	return c.ScanType(ctx, cursor, match, count, "")
}

// ScanType executes SCAN with optional MATCH, COUNT, and TYPE filters.
func (c Commands) ScanType(ctx context.Context, cursor uint64, match string, count int64, keyType string) (uint64, []string, error) {
	args := make([]any, 0, 8)
	args = append(args, "SCAN", cursor)
	if match != "" {
		args = append(args, "MATCH", match)
	}
	if count > 0 {
		args = append(args, "COUNT", count)
	}
	if keyType != "" {
		args = append(args, "TYPE", keyType)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, nil, err
	}
	return decodeScanReply(v)
}

func decodeScanReply(v Value) (uint64, []string, error) {
	vals, err := v.AsValues()
	if err != nil || len(vals) < 2 {
		return 0, nil, fmt.Errorf("%w: malformed SCAN reply", ErrProtocol)
	}
	nextCur, err := strconv.ParseUint(vals[0].String(), 10, 64)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: invalid SCAN cursor: %v", ErrProtocol, err)
	}
	items, err := vals[1].AsStringSlice()
	if err != nil {
		return 0, nil, err
	}
	return nextCur, items, nil
}

// ScanIterator provides safe, incremental cursor iteration over keys matching a glob pattern.
type ScanIterator struct {
	cmds    Commands
	match   string
	keyType string
	count   int64

	cursor  uint64
	started bool
	done    bool
	batch   []string
	idx     int
	err     error
}

// NewScanIterator creates a cursor-based key iterator using SCAN.
func (c Commands) NewScanIterator(match string, count int64) *ScanIterator {
	if count <= 0 {
		count = 100
	}
	return &ScanIterator{
		cmds:  c,
		match: match,
		count: count,
	}
}

// Next advances the iterator to the next matching key, fetching subsequent SCAN pages as needed.
func (it *ScanIterator) Next(ctx context.Context) bool {
	if it.err != nil {
		return false
	}
	it.idx++
	if it.started && it.idx < len(it.batch) {
		return true
	}
	if it.done {
		return false
	}
	for {
		nextCur, keys, err := it.cmds.ScanType(ctx, it.cursor, it.match, it.count, it.keyType)
		if err != nil {
			it.err = err
			return false
		}
		it.started = true
		it.cursor = nextCur
		if nextCur == 0 {
			it.done = true
		}
		if len(keys) > 0 {
			it.batch = keys
			it.idx = 0
			return true
		}
		if it.done {
			return false
		}
	}
}

// Key returns the current key after Next returns true.
func (it *ScanIterator) Key() string {
	if it.idx >= 0 && it.idx < len(it.batch) {
		return it.batch[it.idx]
	}
	return ""
}

// Err returns any error encountered during SCAN pagination.
func (it *ScanIterator) Err() error {
	return it.err
}

// ----------------------------------------------------------------------------
// Hashes
// ----------------------------------------------------------------------------

// HSet sets field-value pairs in hash key and returns the count of newly added fields.
func (c Commands) HSet(ctx context.Context, key string, pairs ...any) (int64, error) {
	args := make([]any, 0, 2+len(pairs))
	args = append(args, "HSET", key)
	args = append(args, pairs...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// HSetMap sets all entries of fields in hash key.
func (c Commands) HSetMap(ctx context.Context, key string, fields map[string]string) (int64, error) {
	if len(fields) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 2+len(fields)*2)
	args = append(args, "HSET", key)
	for f, val := range fields {
		args = append(args, f, val)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// HSetNX sets field=value only if field does not yet exist in hash key.
func (c Commands) HSetNX(ctx context.Context, key, field string, value any) (bool, error) {
	v, err := c.exec.Do(ctx, "HSETNX", key, field, value)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// HGet retrieves field from hash key. Returns ("", ErrNil) if missing.
func (c Commands) HGet(ctx context.Context, key, field string) (string, error) {
	v, err := c.exec.Do(ctx, "HGET", key, field)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// HGetBytes retrieves binary-safe []byte for field in hash key.
func (c Commands) HGetBytes(ctx context.Context, key, field string) ([]byte, error) {
	v, err := c.exec.Do(ctx, "HGET", key, field)
	if err != nil {
		return nil, err
	}
	return v.AsBytes()
}

// HMGet retrieves multiple fields from hash key in order.
func (c Commands) HMGet(ctx context.Context, key string, fields ...string) ([]Value, error) {
	args := make([]any, 0, 2+len(fields))
	args = append(args, "HMGET", key)
	for _, f := range fields {
		args = append(args, f)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	return v.AsValues()
}

// HGetAll retrieves all field-value pairs from hash key (decoding both RESP2 arrays and RESP3 maps).
func (c Commands) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	v, err := c.exec.Do(ctx, "HGETALL", key)
	if err != nil {
		return nil, err
	}
	return v.AsStringMap()
}

// HDel deletes fields from hash key and returns the count of removed fields.
func (c Commands) HDel(ctx context.Context, key string, fields ...string) (int64, error) {
	if len(fields) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 2+len(fields))
	args = append(args, "HDEL", key)
	for _, f := range fields {
		args = append(args, f)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// HExists reports whether field exists in hash key.
func (c Commands) HExists(ctx context.Context, key, field string) (bool, error) {
	v, err := c.exec.Do(ctx, "HEXISTS", key, field)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// HLen returns the number of fields in hash key.
func (c Commands) HLen(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "HLEN", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// HKeys returns all field names in hash key.
func (c Commands) HKeys(ctx context.Context, key string) ([]string, error) {
	v, err := c.exec.Do(ctx, "HKEYS", key)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

// HVals returns all field values in hash key.
func (c Commands) HVals(ctx context.Context, key string) ([]string, error) {
	v, err := c.exec.Do(ctx, "HVALS", key)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

// HIncrBy increments integer hash field by delta.
func (c Commands) HIncrBy(ctx context.Context, key, field string, delta int64) (int64, error) {
	v, err := c.exec.Do(ctx, "HINCRBY", key, field, delta)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// HIncrByFloat increments float hash field by delta.
func (c Commands) HIncrByFloat(ctx context.Context, key, field string, delta float64) (float64, error) {
	v, err := c.exec.Do(ctx, "HINCRBYFLOAT", key, field, delta)
	if err != nil {
		return 0, err
	}
	return v.AsFloat64()
}

// HScan iterates hash fields matching pattern.
func (c Commands) HScan(ctx context.Context, key string, cursor uint64, match string, count int64) (uint64, map[string]string, error) {
	args := []any{"HSCAN", key, cursor}
	if match != "" {
		args = append(args, "MATCH", match)
	}
	if count > 0 {
		args = append(args, "COUNT", count)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, nil, err
	}
	nextCur, flat, err := decodeScanReply(v)
	if err != nil {
		return 0, nil, err
	}
	out := make(map[string]string, len(flat)/2)
	for i := 0; i+1 < len(flat); i += 2 {
		out[flat[i]] = flat[i+1]
	}
	return nextCur, out, nil
}

// ----------------------------------------------------------------------------
// Lists & Blocking Queues
// ----------------------------------------------------------------------------

func (c Commands) pushList(ctx context.Context, cmd, key string, values ...any) (int64, error) {
	args := make([]any, 0, 2+len(values))
	args = append(args, cmd, key)
	args = append(args, values...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) LPush(ctx context.Context, key string, values ...any) (int64, error) {
	return c.pushList(ctx, "LPUSH", key, values...)
}

func (c Commands) LPushX(ctx context.Context, key string, values ...any) (int64, error) {
	return c.pushList(ctx, "LPUSHX", key, values...)
}

func (c Commands) RPush(ctx context.Context, key string, values ...any) (int64, error) {
	return c.pushList(ctx, "RPUSH", key, values...)
}

func (c Commands) RPushX(ctx context.Context, key string, values ...any) (int64, error) {
	return c.pushList(ctx, "RPUSHX", key, values...)
}

func (c Commands) LPop(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "LPOP", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) LPopCount(ctx context.Context, key string, count int) ([]string, error) {
	v, err := c.exec.Do(ctx, "LPOP", key, count)
	if err != nil {
		return nil, err
	}
	if v.IsNull() {
		return nil, ErrNil
	}
	return v.AsStringSlice()
}

func (c Commands) RPop(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "RPOP", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) RPopCount(ctx context.Context, key string, count int) ([]string, error) {
	v, err := c.exec.Do(ctx, "RPOP", key, count)
	if err != nil {
		return nil, err
	}
	if v.IsNull() {
		return nil, ErrNil
	}
	return v.AsStringSlice()
}

func blockingSocketTimeout(blockDur time.Duration) time.Duration {
	if blockDur <= 0 {
		return -1 // Unbounded server block; bounded by ctx cancellation/deadline
	}
	return blockDur + 2*time.Second
}

// BLPop blocks until an element is popped from the head of the first non-empty key or timeout elapses.
// Returns ("", "", ErrNil) on server timeout, or ctx.Err() immediately if ctx is cancelled.
func (c Commands) BLPop(ctx context.Context, timeout time.Duration, keys ...string) (string, string, error) {
	return c.bPop(ctx, "BLPOP", timeout, keys...)
}

// BRPop blocks until an element is popped from the tail of the first non-empty key or timeout elapses.
func (c Commands) BRPop(ctx context.Context, timeout time.Duration, keys ...string) (string, string, error) {
	return c.bPop(ctx, "BRPOP", timeout, keys...)
}

func (c Commands) bPop(ctx context.Context, cmd string, timeout time.Duration, keys ...string) (string, string, error) {
	args := make([]any, 0, 2+len(keys))
	args = append(args, cmd)
	for _, k := range keys {
		args = append(args, k)
	}
	sec := float64(timeout) / float64(time.Second)
	if timeout < 0 {
		sec = 0
	}
	args = append(args, sec)

	v, err := c.exec.DoTimeout(ctx, blockingSocketTimeout(timeout), args...)
	if err != nil {
		return "", "", err
	}
	if v.IsNull() {
		return "", "", ErrNil
	}
	items, err := v.AsStringSlice()
	if err != nil || len(items) < 2 {
		return "", "", fmt.Errorf("%w: unexpected %s reply", ErrProtocol, cmd)
	}
	return items[0], items[1], nil
}

// LMove atomically pops from src ("LEFT" or "RIGHT") and pushes onto dst ("LEFT" or "RIGHT") (Redis 6.2+).
func (c Commands) LMove(ctx context.Context, src, dst, whereFrom, whereTo string) (string, error) {
	v, err := c.exec.Do(ctx, "LMOVE", src, dst, strings.ToUpper(whereFrom), strings.ToUpper(whereTo))
	if err != nil {
		return "", err
	}
	return v.AsString()
}

// BLMove is the blocking variant of LMove (Redis 6.2+).
func (c Commands) BLMove(ctx context.Context, src, dst, whereFrom, whereTo string, timeout time.Duration) (string, error) {
	sec := float64(timeout) / float64(time.Second)
	if timeout < 0 {
		sec = 0
	}
	v, err := c.exec.DoTimeout(ctx, blockingSocketTimeout(timeout), "BLMOVE", src, dst, strings.ToUpper(whereFrom), strings.ToUpper(whereTo), sec)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) LLen(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "LLEN", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) LIndex(ctx context.Context, key string, index int64) (string, error) {
	v, err := c.exec.Do(ctx, "LINDEX", key, index)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) LRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	v, err := c.exec.Do(ctx, "LRANGE", key, start, stop)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

func (c Commands) LSet(ctx context.Context, key string, index int64, value any) error {
	_, err := c.exec.Do(ctx, "LSET", key, index, value)
	return err
}

func (c Commands) LRem(ctx context.Context, key string, count int64, value any) (int64, error) {
	v, err := c.exec.Do(ctx, "LREM", key, count, value)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) LTrim(ctx context.Context, key string, start, stop int64) error {
	_, err := c.exec.Do(ctx, "LTRIM", key, start, stop)
	return err
}

// ----------------------------------------------------------------------------
// Sets
// ----------------------------------------------------------------------------

func (c Commands) SAdd(ctx context.Context, key string, members ...any) (int64, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "SADD", key)
	args = append(args, members...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) SRem(ctx context.Context, key string, members ...any) (int64, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "SREM", key)
	args = append(args, members...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) SIsMember(ctx context.Context, key string, member any) (bool, error) {
	v, err := c.exec.Do(ctx, "SISMEMBER", key, member)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

// SMIsMember checks set membership for multiple members in a single round-trip (Redis 6.2+).
func (c Commands) SMIsMember(ctx context.Context, key string, members ...any) ([]bool, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "SMISMEMBER", key)
	args = append(args, members...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]bool, len(vals))
	for i, elem := range vals {
		b, _ := elem.AsBool()
		out[i] = b
	}
	return out, nil
}

func (c Commands) SMembers(ctx context.Context, key string) ([]string, error) {
	v, err := c.exec.Do(ctx, "SMEMBERS", key)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

func (c Commands) SCard(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "SCARD", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) SPop(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "SPOP", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) SRandMember(ctx context.Context, key string) (string, error) {
	v, err := c.exec.Do(ctx, "SRANDMEMBER", key)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) SMove(ctx context.Context, src, dst string, member any) (bool, error) {
	v, err := c.exec.Do(ctx, "SMOVE", src, dst, member)
	if err != nil {
		return false, err
	}
	return v.AsBool()
}

func (c Commands) setOp(ctx context.Context, cmd string, keys ...string) ([]string, error) {
	args := make([]any, 0, 1+len(keys))
	args = append(args, cmd)
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

func (c Commands) SInter(ctx context.Context, keys ...string) ([]string, error) {
	return c.setOp(ctx, "SINTER", keys...)
}

func (c Commands) SUnion(ctx context.Context, keys ...string) ([]string, error) {
	return c.setOp(ctx, "SUNION", keys...)
}

func (c Commands) SDiff(ctx context.Context, keys ...string) ([]string, error) {
	return c.setOp(ctx, "SDIFF", keys...)
}

func (c Commands) SScan(ctx context.Context, key string, cursor uint64, match string, count int64) (uint64, []string, error) {
	args := []any{"SSCAN", key, cursor}
	if match != "" {
		args = append(args, "MATCH", match)
	}
	if count > 0 {
		args = append(args, "COUNT", count)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, nil, err
	}
	return decodeScanReply(v)
}

// ----------------------------------------------------------------------------
// Sorted Sets (ZSET)
// ----------------------------------------------------------------------------

func (c Commands) ZAdd(ctx context.Context, key string, members ...ZMember) (int64, error) {
	return c.ZAddArgs(ctx, key, ZAddOptions{}, members...)
}

func (c Commands) ZAddArgs(ctx context.Context, key string, opts ZAddOptions, members ...ZMember) (int64, error) {
	if len(members) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 4+len(members)*2)
	args = append(args, "ZADD", key)
	if opts.NX {
		args = append(args, "NX")
	} else if opts.XX {
		args = append(args, "XX")
	}
	if opts.GT {
		args = append(args, "GT")
	} else if opts.LT {
		args = append(args, "LT")
	}
	if opts.CH {
		args = append(args, "CH")
	}
	for _, m := range members {
		args = append(args, m.Score, m.Member)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZRem(ctx context.Context, key string, members ...any) (int64, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "ZREM", key)
	args = append(args, members...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZIncrBy(ctx context.Context, key string, increment float64, member string) (float64, error) {
	v, err := c.exec.Do(ctx, "ZINCRBY", key, increment, member)
	if err != nil {
		return 0, err
	}
	return v.AsFloat64()
}

func (c Commands) ZScore(ctx context.Context, key, member string) (float64, error) {
	v, err := c.exec.Do(ctx, "ZSCORE", key, member)
	if err != nil {
		return 0, err
	}
	return v.AsFloat64()
}

// ZMScore retrieves scores for multiple members in a Sorted Set (Redis 6.2+).
// Missing members have nil entries represented as Value.IsNull() in ZMScoreRaw, or 0 with found[i]=false.
func (c Commands) ZMScore(ctx context.Context, key string, members ...string) ([]float64, []bool, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "ZMSCORE", key)
	for _, m := range members {
		args = append(args, m)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, nil, err
	}
	scores := make([]float64, len(vals))
	found := make([]bool, len(vals))
	for i, elem := range vals {
		if elem.IsNull() {
			continue
		}
		sc, err := elem.AsFloat64()
		if err != nil {
			return nil, nil, err
		}
		scores[i] = sc
		found[i] = true
	}
	return scores, found, nil
}

func (c Commands) ZCard(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "ZCARD", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZCount(ctx context.Context, key, min, max string) (int64, error) {
	v, err := c.exec.Do(ctx, "ZCOUNT", key, min, max)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZRank(ctx context.Context, key, member string) (int64, error) {
	v, err := c.exec.Do(ctx, "ZRANK", key, member)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZRevRank(ctx context.Context, key, member string) (int64, error) {
	v, err := c.exec.Do(ctx, "ZREVRANK", key, member)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	v, err := c.exec.Do(ctx, "ZRANGE", key, start, stop)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

func (c Commands) ZRevRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	v, err := c.exec.Do(ctx, "ZREVRANGE", key, start, stop)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

func (c Commands) ZRangeWithScores(ctx context.Context, key string, start, stop int64) ([]ZMember, error) {
	v, err := c.exec.Do(ctx, "ZRANGE", key, start, stop, "WITHSCORES")
	if err != nil {
		return nil, err
	}
	return decodeZMembers(v)
}

func (c Commands) ZRevRangeWithScores(ctx context.Context, key string, start, stop int64) ([]ZMember, error) {
	v, err := c.exec.Do(ctx, "ZREVRANGE", key, start, stop, "WITHSCORES")
	if err != nil {
		return nil, err
	}
	return decodeZMembers(v)
}

func (c Commands) ZRangeByScore(ctx context.Context, key string, opt ZRangeBy) ([]string, error) {
	args := []any{"ZRANGEBYSCORE", key, opt.Min, opt.Max}
	if opt.Offset != 0 || opt.Count != 0 {
		args = append(args, "LIMIT", opt.Offset, opt.Count)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

func (c Commands) ZRangeByScoreWithScores(ctx context.Context, key string, opt ZRangeBy) ([]ZMember, error) {
	args := []any{"ZRANGEBYSCORE", key, opt.Min, opt.Max, "WITHSCORES"}
	if opt.Offset != 0 || opt.Count != 0 {
		args = append(args, "LIMIT", opt.Offset, opt.Count)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	return decodeZMembers(v)
}

func (c Commands) ZRemRangeByRank(ctx context.Context, key string, start, stop int64) (int64, error) {
	v, err := c.exec.Do(ctx, "ZREMRANGEBYRANK", key, start, stop)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZRemRangeByScore(ctx context.Context, key, min, max string) (int64, error) {
	v, err := c.exec.Do(ctx, "ZREMRANGEBYSCORE", key, min, max)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) ZPopMin(ctx context.Context, key string, count int64) ([]ZMember, error) {
	var v Value
	var err error
	if count > 0 {
		v, err = c.exec.Do(ctx, "ZPOPMIN", key, count)
	} else {
		v, err = c.exec.Do(ctx, "ZPOPMIN", key)
	}
	if err != nil {
		return nil, err
	}
	return decodeZMembers(v)
}

func (c Commands) ZPopMax(ctx context.Context, key string, count int64) ([]ZMember, error) {
	var v Value
	var err error
	if count > 0 {
		v, err = c.exec.Do(ctx, "ZPOPMAX", key, count)
	} else {
		v, err = c.exec.Do(ctx, "ZPOPMAX", key)
	}
	if err != nil {
		return nil, err
	}
	return decodeZMembers(v)
}

func (c Commands) BZPopMin(ctx context.Context, timeout time.Duration, keys ...string) (string, ZMember, error) {
	return c.bzPop(ctx, "BZPOPMIN", timeout, keys...)
}

func (c Commands) BZPopMax(ctx context.Context, timeout time.Duration, keys ...string) (string, ZMember, error) {
	return c.bzPop(ctx, "BZPOPMAX", timeout, keys...)
}

func (c Commands) bzPop(ctx context.Context, cmd string, timeout time.Duration, keys ...string) (string, ZMember, error) {
	args := make([]any, 0, 2+len(keys))
	args = append(args, cmd)
	for _, k := range keys {
		args = append(args, k)
	}
	sec := float64(timeout) / float64(time.Second)
	if timeout < 0 {
		sec = 0
	}
	args = append(args, sec)
	v, err := c.exec.DoTimeout(ctx, blockingSocketTimeout(timeout), args...)
	if err != nil {
		return "", ZMember{}, err
	}
	if v.IsNull() {
		return "", ZMember{}, ErrNil
	}
	vals, err := v.AsValues()
	if err != nil || len(vals) < 3 {
		return "", ZMember{}, fmt.Errorf("%w: invalid %s reply", ErrProtocol, cmd)
	}
	sc, err := vals[2].AsFloat64()
	if err != nil {
		return "", ZMember{}, err
	}
	return vals[0].String(), ZMember{Member: vals[1].String(), Score: sc}, nil
}

// decodeZMembers handles BOTH RESP2 flat [member, score, ...] arrays AND RESP3 nested [[member, score], ...] 2-tuples!
func decodeZMembers(v Value) ([]ZMember, error) {
	if v.IsNull() {
		return nil, nil
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	if len(vals) == 0 {
		return nil, nil
	}
	// RESP3 nested 2-element array form: [[member, score], ...]
	if vals[0].Type == TypeArray && len(vals[0].Array) == 2 {
		out := make([]ZMember, 0, len(vals))
		for _, pair := range vals {
			if len(pair.Array) < 2 {
				return nil, fmt.Errorf("%w: malformed RESP3 ZMember pair", ErrProtocol)
			}
			sc, err := pair.Array[1].AsFloat64()
			if err != nil {
				return nil, err
			}
			out = append(out, ZMember{Member: pair.Array[0].String(), Score: sc})
		}
		return out, nil
	}
	// RESP2 flat alternating [member, score, ...] form
	if len(vals)%2 != 0 {
		return nil, fmt.Errorf("%w: odd ZMember flat array length %d", ErrProtocol, len(vals))
	}
	out := make([]ZMember, 0, len(vals)/2)
	for i := 0; i+1 < len(vals); i += 2 {
		sc, err := vals[i+1].AsFloat64()
		if err != nil {
			return nil, err
		}
		out = append(out, ZMember{Member: vals[i].String(), Score: sc})
	}
	return out, nil
}

// ----------------------------------------------------------------------------
// Bitmaps & Bit Operations
// ----------------------------------------------------------------------------

func (c Commands) SetBit(ctx context.Context, key string, offset int64, bit int) (int64, error) {
	v, err := c.exec.Do(ctx, "SETBIT", key, offset, bit)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) GetBit(ctx context.Context, key string, offset int64) (int64, error) {
	v, err := c.exec.Do(ctx, "GETBIT", key, offset)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) BitCount(ctx context.Context, key string) (int64, error) {
	v, err := c.exec.Do(ctx, "BITCOUNT", key)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) BitCountRange(ctx context.Context, key string, start, end int64) (int64, error) {
	v, err := c.exec.Do(ctx, "BITCOUNT", key, start, end)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// BitOp executes BITOP <AND|OR|XOR|NOT> destKey keys...
func (c Commands) BitOp(ctx context.Context, op, destKey string, keys ...string) (int64, error) {
	args := make([]any, 0, 3+len(keys))
	args = append(args, "BITOP", strings.ToUpper(op), destKey)
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) BitPos(ctx context.Context, key string, bit int) (int64, error) {
	v, err := c.exec.Do(ctx, "BITPOS", key, bit)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// ----------------------------------------------------------------------------
// Probabilistic Structures (HyperLogLog)
// ----------------------------------------------------------------------------

func (c Commands) PFAdd(ctx context.Context, key string, els ...any) (int64, error) {
	args := make([]any, 0, 2+len(els))
	args = append(args, "PFADD", key)
	args = append(args, els...)
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) PFCount(ctx context.Context, keys ...string) (int64, error) {
	args := make([]any, 0, 1+len(keys))
	args = append(args, "PFCOUNT")
	for _, k := range keys {
		args = append(args, k)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) PFMerge(ctx context.Context, dest string, keys ...string) error {
	args := make([]any, 0, 2+len(keys))
	args = append(args, "PFMERGE", dest)
	for _, k := range keys {
		args = append(args, k)
	}
	_, err := c.exec.Do(ctx, args...)
	return err
}

// ----------------------------------------------------------------------------
// Geospatial Operations
// ----------------------------------------------------------------------------

func (c Commands) GeoAdd(ctx context.Context, key string, locs ...GeoLocation) (int64, error) {
	args := make([]any, 0, 2+len(locs)*3)
	args = append(args, "GEOADD", key)
	for _, loc := range locs {
		args = append(args, loc.Longitude, loc.Latitude, loc.Name)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

func (c Commands) GeoDist(ctx context.Context, key, member1, member2, unit string) (float64, error) {
	if unit == "" {
		unit = "km"
	}
	v, err := c.exec.Do(ctx, "GEODIST", key, member1, member2, strings.ToLower(unit))
	if err != nil {
		return 0, err
	}
	return v.AsFloat64()
}

func (c Commands) GeoPos(ctx context.Context, key string, members ...string) ([]*GeoLocation, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "GEOPOS", key)
	for _, m := range members {
		args = append(args, m)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]*GeoLocation, len(vals))
	for i, elem := range vals {
		if elem.IsNull() {
			continue
		}
		coords, err := elem.AsValues()
		if err != nil || len(coords) < 2 {
			continue
		}
		lon, err1 := coords[0].AsFloat64()
		lat, err2 := coords[1].AsFloat64()
		if err1 == nil && err2 == nil {
			name := ""
			if i < len(members) {
				name = members[i]
			}
			out[i] = &GeoLocation{Name: name, Longitude: lon, Latitude: lat}
		}
	}
	return out, nil
}

func (c Commands) GeoHash(ctx context.Context, key string, members ...string) ([]string, error) {
	args := make([]any, 0, 2+len(members))
	args = append(args, "GEOHASH", key)
	for _, m := range members {
		args = append(args, m)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	return v.AsStringSlice()
}

// GeoSearch executes GEOSEARCH (Redis 6.2+) with radius or bounding-box filters.
func (c Commands) GeoSearch(ctx context.Context, key string, q GeoSearchQuery) ([]GeoLocation, error) {
	args := make([]any, 0, 14)
	args = append(args, "GEOSEARCH", key)
	if q.Member != "" {
		args = append(args, "FROMMEMBER", q.Member)
	} else {
		args = append(args, "FROMLONLAT", q.Longitude, q.Latitude)
	}
	unit := strings.ToLower(q.Unit)
	if unit == "" {
		unit = "km"
	}
	if q.BoxWidth > 0 && q.BoxHeight > 0 {
		args = append(args, "BYBOX", q.BoxWidth, q.BoxHeight, unit)
	} else {
		args = append(args, "BYRADIUS", q.Radius, unit)
	}
	if q.Sort != "" {
		args = append(args, strings.ToUpper(q.Sort))
	}
	if q.Count > 0 {
		args = append(args, "COUNT", q.Count)
	}
	if q.WithCoord {
		args = append(args, "WITHCOORD")
	}
	if q.WithDist {
		args = append(args, "WITHDIST")
	}
	if q.WithHash {
		args = append(args, "WITHHASH")
	}

	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}

	hasExtra := q.WithCoord || q.WithDist || q.WithHash
	out := make([]GeoLocation, 0, len(vals))
	for _, elem := range vals {
		if !hasExtra {
			out = append(out, GeoLocation{Name: elem.String()})
			continue
		}
		fields, err := elem.AsValues()
		if err != nil || len(fields) == 0 {
			continue
		}
		loc := GeoLocation{Name: fields[0].String()}
		idx := 1
		// Redis order of GEOSEARCH extra fields: WITHDIST, WITHHASH, WITHCOORD
		if q.WithDist && idx < len(fields) {
			loc.Dist, _ = fields[idx].AsFloat64()
			idx++
		}
		if q.WithHash && idx < len(fields) {
			loc.GeoHash, _ = fields[idx].AsInt64()
			idx++
		}
		if q.WithCoord && idx < len(fields) {
			if coords, err := fields[idx].AsValues(); err == nil && len(coords) >= 2 {
				loc.Longitude, _ = coords[0].AsFloat64()
				loc.Latitude, _ = coords[1].AsFloat64()
			}
		}
		out = append(out, loc)
	}
	return out, nil
}

// ----------------------------------------------------------------------------
// Lua Scripting & Redis 7+ Functions
// ----------------------------------------------------------------------------

func (c Commands) Eval(ctx context.Context, script string, keys []string, args ...any) (Value, error) {
	return c.exec.Do(ctx, buildEvalArgs("EVAL", script, keys, args)...)
}

func (c Commands) EvalRO(ctx context.Context, script string, keys []string, args ...any) (Value, error) {
	return c.exec.Do(ctx, buildEvalArgs("EVAL_RO", script, keys, args)...)
}

func (c Commands) EvalSha(ctx context.Context, sha1 string, keys []string, args ...any) (Value, error) {
	return c.exec.Do(ctx, buildEvalArgs("EVALSHA", sha1, keys, args)...)
}

func (c Commands) ScriptLoad(ctx context.Context, script string) (string, error) {
	v, err := c.exec.Do(ctx, "SCRIPT", "LOAD", script)
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) ScriptExists(ctx context.Context, hashes ...string) ([]bool, error) {
	args := make([]any, 0, 2+len(hashes))
	args = append(args, "SCRIPT", "EXISTS")
	for _, h := range hashes {
		args = append(args, h)
	}
	v, err := c.exec.Do(ctx, args...)
	if err != nil {
		return nil, err
	}
	vals, err := v.AsValues()
	if err != nil {
		return nil, err
	}
	out := make([]bool, len(vals))
	for i, elem := range vals {
		out[i], _ = elem.AsBool()
	}
	return out, nil
}

func (c Commands) ScriptFlush(ctx context.Context) error {
	_, err := c.exec.Do(ctx, "SCRIPT", "FLUSH")
	return err
}

// FunctionLoad registers a Redis 7+ library (e.g. "#!lua name=mylib\nredis.register_function(...)").
func (c Commands) FunctionLoad(ctx context.Context, code string, replace bool) (string, error) {
	var v Value
	var err error
	if replace {
		v, err = c.exec.Do(ctx, "FUNCTION", "LOAD", "REPLACE", code)
	} else {
		v, err = c.exec.Do(ctx, "FUNCTION", "LOAD", code)
	}
	if err != nil {
		return "", err
	}
	return v.AsString()
}

func (c Commands) FunctionDelete(ctx context.Context, libName string) error {
	_, err := c.exec.Do(ctx, "FUNCTION", "DELETE", libName)
	return err
}

func (c Commands) FunctionFlush(ctx context.Context) error {
	_, err := c.exec.Do(ctx, "FUNCTION", "FLUSH")
	return err
}

// FCall invokes a loaded Redis 7+ function by name.
func (c Commands) FCall(ctx context.Context, fnName string, keys []string, args ...any) (Value, error) {
	return c.exec.Do(ctx, buildEvalArgs("FCALL", fnName, keys, args)...)
}

// FCallRO invokes a read-only Redis 7+ function.
func (c Commands) FCallRO(ctx context.Context, fnName string, keys []string, args ...any) (Value, error) {
	return c.exec.Do(ctx, buildEvalArgs("FCALL_RO", fnName, keys, args)...)
}

// ----------------------------------------------------------------------------
// Pub/Sub Publishing Commands
// ----------------------------------------------------------------------------

// Publish posts payload to channel and returns the count of receiving subscribers on that node.
func (c Commands) Publish(ctx context.Context, channel string, payload any) (int64, error) {
	v, err := c.exec.Do(ctx, "PUBLISH", channel, payload)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}

// SPublish posts payload to a Redis 7+ sharded Pub/Sub channel routed by hash slot.
func (c Commands) SPublish(ctx context.Context, shardChannel string, payload any) (int64, error) {
	v, err := c.exec.Do(ctx, "SPUBLISH", shardChannel, payload)
	if err != nil {
		return 0, err
	}
	return v.AsInt64()
}
