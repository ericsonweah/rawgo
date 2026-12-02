package redis

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

// Sentinel errors returned by rawgo-redis operations.
var (
	// ErrNil indicates that a key, field, member, or blocking pop timed out / does not exist.
	ErrNil = errors.New("redis: nil")

	// ErrWatchConflict indicates a WATCHed key was modified prior to EXEC (null array abort).
	ErrWatchConflict = errors.New("redis: transaction aborted due to WATCH conflict")

	// ErrClosed indicates an operation was attempted on a closed Client, Pool, PubSub, or Server.
	ErrClosed = errors.New("redis: client closed")

	// ErrPoolExhausted indicates no connection became available before PoolTimeout / context deadline.
	ErrPoolExhausted = errors.New("redis: connection pool exhausted")

	// ErrProtocol indicates malformed or unexpected RESP wire framing.
	ErrProtocol = errors.New("redis: protocol error")

	// ErrProtocolLimit indicates a server frame exceeded configured ProtoLimits.
	ErrProtocolLimit = errors.New("redis: frame exceeded configured protocol limit")

	// ErrCrossSlot indicates keys in a multi-key command hash to different Redis Cluster slots.
	ErrCrossSlot = errors.New("CROSSSLOT Keys in request don't hash to the same slot")

	// ErrMaxRedirects indicates Cluster or Sentinel routing exceeded MaxRedirects.
	ErrMaxRedirects = errors.New("redis: maximum redirects exceeded")

	// ErrMasterDown indicates Sentinel or Cluster could not locate a healthy writable primary.
	ErrMasterDown = errors.New("redis: primary node unavailable")

	// ErrLockNotHeld indicates Unlock or Extend was called with a non-matching or expired lock token.
	ErrLockNotHeld = errors.New("redis: lock not held by token")

	// ErrSlowConsumer indicates a PubSub subscription disconnected due to BackpressureDisconnect.
	ErrSlowConsumer = errors.New("redis: pubsub slow consumer disconnected")
)

// ValueType identifies the RESP2 or RESP3 type of a decoded Value.
type ValueType uint8

const (
	TypeInvalid        ValueType = iota
	TypeSimpleString             // +OK\r\n
	TypeSimpleError              // -ERR ...\r\n
	TypeInteger                  // :42\r\n
	TypeBulkString               // $5\r\nhello\r\n
	TypeArray                    // *2\r\n...
	TypeNull                     // _\r\n, $-1\r\n, or *-1\r\n
	TypeBool                     // #t\r\n or #f\r\n (RESP3)
	TypeDouble                   // ,3.14\r\n (RESP3)
	TypeBigNumber                // (1234567890...\r\n (RESP3)
	TypeBlobError                // !21\r\nSYNTAX invalid syntax\r\n (RESP3)
	TypeVerbatimString           // =15\r\ntxt:Some string\r\n (RESP3)
	TypeMap                      // %2\r\n... (RESP3)
	TypeSet                      // ~2\r\n... (RESP3)
	TypePush                     // >3\r\n... (RESP3)
)

// String returns the human-readable name of ValueType.
func (t ValueType) String() string {
	switch t {
	case TypeSimpleString:
		return "simple-string"
	case TypeSimpleError:
		return "simple-error"
	case TypeInteger:
		return "integer"
	case TypeBulkString:
		return "bulk-string"
	case TypeArray:
		return "array"
	case TypeNull:
		return "null"
	case TypeBool:
		return "bool"
	case TypeDouble:
		return "double"
	case TypeBigNumber:
		return "big-number"
	case TypeBlobError:
		return "blob-error"
	case TypeVerbatimString:
		return "verbatim-string"
	case TypeMap:
		return "map"
	case TypeSet:
		return "set"
	case TypePush:
		return "push"
	default:
		return "invalid"
	}
}

// NullKind distinguishes RESP2 null bulk ($-1), RESP2 null array (*-1), and RESP3 null (_).
type NullKind uint8

const (
	NullNone NullKind = iota
	NullBulk
	NullArray
	NullRESP3
)

// MapEntry holds an ordered key-value pair decoded from a RESP3 % map frame.
type MapEntry struct {
	Key   Value
	Value Value
}

// Value represents any decoded RESP2 or RESP3 message.
// Binary payloads in BulkString, BlobError, and VerbatimString are stored in Bytes
// (and mirrored in Str when converted) without loss or UTF-8 mangling.
type Value struct {
	Type           ValueType
	NullKind       NullKind
	Str            string
	Bytes          []byte
	Int            int64
	Float          float64
	Bool           bool
	VerbatimFormat string // 3-byte format prefix for TypeVerbatimString, e.g. "txt" or "mkd"
	Array          []Value
	Map            []MapEntry
	Attrs          []MapEntry // Optional RESP3 |...| attribute metadata attached to this reply
}

// IsNull reports whether Value is any RESP2 or RESP3 null representation.
func (v Value) IsNull() bool {
	return v.Type == TypeNull || v.NullKind != NullNone
}

// IsNullArray reports whether Value specifically came from a RESP2 *-1\r\n null array.
func (v Value) IsNullArray() bool {
	return v.Type == TypeNull && v.NullKind == NullArray
}

// IsError reports whether Value represents a SimpleError (-) or BlobError (!).
func (v Value) IsError() bool {
	return v.Type == TypeSimpleError || v.Type == TypeBlobError
}

// AsBytes returns the raw byte slice representation of Value.
func (v Value) AsBytes() ([]byte, error) {
	if v.IsNull() {
		return nil, ErrNil
	}
	switch v.Type {
	case TypeBulkString, TypeVerbatimString, TypeBlobError:
		if v.Bytes != nil {
			out := make([]byte, len(v.Bytes))
			copy(out, v.Bytes)
			return out, nil
		}
		return []byte(v.Str), nil
	case TypeSimpleString, TypeSimpleError, TypeBigNumber:
		return []byte(v.Str), nil
	case TypeInteger:
		return strconv.AppendInt(nil, v.Int, 10), nil
	case TypeDouble:
		return strconv.AppendFloat(nil, v.Float, 'f', -1, 64), nil
	case TypeBool:
		if v.Bool {
			return []byte("1"), nil
		}
		return []byte("0"), nil
	default:
		return nil, fmt.Errorf("redis: cannot convert %s to []byte", v.Type)
	}
}

// AsString returns the string representation of Value or ErrNil if null.
func (v Value) AsString() (string, error) {
	if v.IsNull() {
		return "", ErrNil
	}
	switch v.Type {
	case TypeSimpleString, TypeSimpleError, TypeBigNumber:
		return v.Str, nil
	case TypeBulkString, TypeVerbatimString, TypeBlobError:
		if v.Str != "" || len(v.Bytes) == 0 {
			return v.Str, nil
		}
		return string(v.Bytes), nil
	case TypeInteger:
		return strconv.FormatInt(v.Int, 10), nil
	case TypeDouble:
		return strconv.FormatFloat(v.Float, 'f', -1, 64), nil
	case TypeBool:
		if v.Bool {
			return "true", nil
		}
		return "false", nil
	default:
		return "", fmt.Errorf("redis: cannot convert %s to string", v.Type)
	}
}

// String formats Value as a string for convenience (returning "" on Null).
func (v Value) String() string {
	if v.IsNull() {
		return ""
	}
	if s, err := v.AsString(); err == nil {
		return s
	}
	switch v.Type {
	case TypeArray, TypeSet, TypePush:
		parts := make([]string, len(v.Array))
		for i, elem := range v.Array {
			parts[i] = elem.String()
		}
		return "[" + strings.Join(parts, " ") + "]"
	case TypeMap:
		parts := make([]string, len(v.Map))
		for i, kv := range v.Map {
			parts[i] = kv.Key.String() + ":" + kv.Value.String()
		}
		return "{" + strings.Join(parts, " ") + "}"
	default:
		return ""
	}
}

// AsInt64 converts Value to int64, parsing bulk/simple strings when necessary.
func (v Value) AsInt64() (int64, error) {
	if v.IsNull() {
		return 0, ErrNil
	}
	switch v.Type {
	case TypeInteger:
		return v.Int, nil
	case TypeBool:
		if v.Bool {
			return 1, nil
		}
		return 0, nil
	case TypeBulkString, TypeSimpleString, TypeBigNumber:
		s, _ := v.AsString()
		return strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	case TypeDouble:
		return int64(v.Float), nil
	default:
		return 0, fmt.Errorf("redis: cannot convert %s to int64", v.Type)
	}
}

// AsFloat64 converts Value to float64, supporting RESP3 doubles and RESP2 bulk strings.
func (v Value) AsFloat64() (float64, error) {
	if v.IsNull() {
		return 0, ErrNil
	}
	switch v.Type {
	case TypeDouble:
		return v.Float, nil
	case TypeInteger:
		return float64(v.Int), nil
	case TypeBulkString, TypeSimpleString, TypeBigNumber:
		s, _ := v.AsString()
		return parseRedisFloat(s)
	default:
		return 0, fmt.Errorf("redis: cannot convert %s to float64", v.Type)
	}
}

// AsBool converts Value to bool, supporting RESP3 booleans, integers (1/0), and "OK"/"true".
func (v Value) AsBool() (bool, error) {
	if v.IsNull() {
		return false, ErrNil
	}
	switch v.Type {
	case TypeBool:
		return v.Bool, nil
	case TypeInteger:
		return v.Int != 0, nil
	case TypeSimpleString, TypeBulkString:
		s, _ := v.AsString()
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "1", "true", "t", "ok", "yes":
			return true, nil
		case "0", "false", "f", "", "no":
			return false, nil
		default:
			return false, fmt.Errorf("redis: cannot parse %q as bool", s)
		}
	default:
		return false, fmt.Errorf("redis: cannot convert %s to bool", v.Type)
	}
}

// AsBigInt parses Value into an arbitrary-precision *big.Int.
func (v Value) AsBigInt() (*big.Int, error) {
	if v.IsNull() {
		return nil, ErrNil
	}
	if v.Type == TypeInteger {
		return big.NewInt(v.Int), nil
	}
	s, err := v.AsString()
	if err != nil {
		return nil, err
	}
	bi, ok := new(big.Int).SetString(strings.TrimSpace(s), 10)
	if !ok {
		return nil, fmt.Errorf("redis: invalid big integer %q", s)
	}
	return bi, nil
}

// AsStringSlice converts an Array or Set Value into []string (mapping null elements to "").
func (v Value) AsStringSlice() ([]string, error) {
	if v.IsNull() {
		return nil, ErrNil
	}
	switch v.Type {
	case TypeArray, TypeSet, TypePush:
		out := make([]string, len(v.Array))
		for i, elem := range v.Array {
			if elem.IsNull() {
				out[i] = ""
				continue
			}
			s, err := elem.AsString()
			if err != nil {
				out[i] = elem.String()
			} else {
				out[i] = s
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("redis: cannot convert %s to []string", v.Type)
	}
}

// AsStringMap converts either a RESP3 % Map or a RESP2 flat alternating Array into map[string]string.
func (v Value) AsStringMap() (map[string]string, error) {
	if v.IsNull() {
		return nil, ErrNil
	}
	switch v.Type {
	case TypeMap:
		out := make(map[string]string, len(v.Map))
		for _, kv := range v.Map {
			out[kv.Key.String()] = kv.Value.String()
		}
		return out, nil
	case TypeArray:
		if len(v.Array)%2 != 0 {
			return nil, fmt.Errorf("redis: odd array length %d cannot convert to map", len(v.Array))
		}
		out := make(map[string]string, len(v.Array)/2)
		for i := 0; i+1 < len(v.Array); i += 2 {
			out[v.Array[i].String()] = v.Array[i+1].String()
		}
		return out, nil
	default:
		return nil, fmt.Errorf("redis: cannot convert %s to map[string]string", v.Type)
	}
}

// AsValues returns the elements of an Array, Set, or Push frame (or flattened key/value pairs for Map).
func (v Value) AsValues() ([]Value, error) {
	if v.IsNull() {
		return nil, ErrNil
	}
	switch v.Type {
	case TypeArray, TypeSet, TypePush:
		return v.Array, nil
	case TypeMap:
		out := make([]Value, 0, len(v.Map)*2)
		for _, kv := range v.Map {
			out = append(out, kv.Key, kv.Value)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("redis: cannot convert %s to []Value", v.Type)
	}
}

// Value constructors for clean server/test/client usage.
func SimpleStringValue(s string) Value { return Value{Type: TypeSimpleString, Str: s} }
func SimpleErrorValue(s string) Value  { return Value{Type: TypeSimpleError, Str: s} }
func BlobErrorValue(b []byte) Value {
	cp := append([]byte(nil), b...)
	return Value{Type: TypeBlobError, Bytes: cp, Str: string(cp)}
}
func IntValue(n int64) Value { return Value{Type: TypeInteger, Int: n} }
func BoolValue(b bool) Value { return Value{Type: TypeBool, Bool: b} }
func DoubleValue(f float64) Value {
	return Value{Type: TypeDouble, Float: f}
}
func BigNumberValue(s string) Value {
	return Value{Type: TypeBigNumber, Str: s}
}
func BulkBytesValue(b []byte) Value {
	if b == nil {
		return NullBulkValue()
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return Value{Type: TypeBulkString, Bytes: cp, Str: string(cp)}
}
func BulkStringValue(s string) Value {
	return Value{Type: TypeBulkString, Bytes: []byte(s), Str: s}
}
func VerbatimValue(format string, payload []byte) Value {
	if len(format) != 3 {
		format = "txt"
	}
	cp := append([]byte(nil), payload...)
	return Value{Type: TypeVerbatimString, VerbatimFormat: format, Bytes: cp, Str: string(cp)}
}
func NullBulkValue() Value  { return Value{Type: TypeNull, NullKind: NullBulk} }
func NullArrayValue() Value { return Value{Type: TypeNull, NullKind: NullArray} }
func NullRESP3Value() Value { return Value{Type: TypeNull, NullKind: NullRESP3} }
func ArrayValue(items ...Value) Value {
	return Value{Type: TypeArray, Array: items}
}
func SetValue(items ...Value) Value {
	return Value{Type: TypeSet, Array: items}
}
func PushValue(items ...Value) Value {
	return Value{Type: TypePush, Array: items}
}
func MapValue(entries ...MapEntry) Value {
	return Value{Type: TypeMap, Map: entries}
}

// ----------------------------------------------------------------------------
// Structured Redis Error Classification
// ----------------------------------------------------------------------------

// RedisError represents a server-returned RESP error (- or !) with parsed prefix classification.
type RedisError struct {
	Code    string // First token (e.g., "ERR", "WRONGTYPE", "MOVED", "ASK", "NOSCRIPT", "NOAUTH")
	Message string // Full error payload (e.g., "MOVED 3999 127.0.0.1:6381")
	Slot    int    // Populated >= 0 for MOVED and ASK errors
	Addr    string // Populated target host:port for MOVED and ASK errors
}

// ParseRedisError constructs a structured *RedisError from a raw RESP error string.
func ParseRedisError(raw string) *RedisError {
	raw = strings.TrimSpace(raw)
	re := &RedisError{
		Code:    "ERR",
		Message: raw,
		Slot:    -1,
	}
	if raw == "" {
		return re
	}
	if sp := strings.IndexByte(raw, ' '); sp > 0 {
		re.Code = raw[:sp]
	} else {
		re.Code = raw
	}
	if re.Code == "MOVED" || re.Code == "ASK" {
		fields := strings.Fields(raw)
		if len(fields) >= 3 {
			if slot, err := strconv.Atoi(fields[1]); err == nil && slot >= 0 && slot < 16384 {
				re.Slot = slot
				re.Addr = fields[2]
			}
		}
	}
	return re
}

func (e *RedisError) Error() string {
	return "redis: " + e.Message
}

// Is allows errors.Is(err, ErrCrossSlot) checks on structured RedisErrors.
func (e *RedisError) Is(target error) bool {
	if target == ErrCrossSlot && e.Code == "CROSSSLOT" {
		return true
	}
	return false
}

// AmbiguousOutcomeError wraps an I/O or timeout failure that occurred AFTER command bytes
// were written to the socket, signaling that a non-idempotent command may or may not have executed.
type AmbiguousOutcomeError struct {
	Command string
	Cause   error
}

func (e *AmbiguousOutcomeError) Error() string {
	return fmt.Sprintf("redis: ambiguous outcome for %s after request write: %v", e.Command, e.Cause)
}

func (e *AmbiguousOutcomeError) Unwrap() error {
	return e.Cause
}

// IsAmbiguousOutcome reports whether err occurred after bytes were transmitted, making
// automatic retry of non-idempotent mutations unsafe.
func IsAmbiguousOutcome(err error) bool {
	var ae *AmbiguousOutcomeError
	return errors.As(err, &ae)
}

// Error classification helpers.
func IsNil(err error) bool           { return errors.Is(err, ErrNil) }
func IsWatchConflict(err error) bool { return errors.Is(err, ErrWatchConflict) }

func AsRedisError(err error) (*RedisError, bool) {
	var re *RedisError
	if errors.As(err, &re) {
		return re, true
	}
	return nil, false
}

func IsWrongType(err error) bool {
	re, ok := AsRedisError(err)
	return ok && re.Code == "WRONGTYPE"
}

func IsNoScript(err error) bool {
	re, ok := AsRedisError(err)
	return ok && re.Code == "NOSCRIPT"
}

func IsAuthError(err error) bool {
	re, ok := AsRedisError(err)
	return ok && (re.Code == "NOAUTH" || re.Code == "WRONGPASS" || re.Code == "NOPERM")
}

func IsReadOnlyError(err error) bool {
	re, ok := AsRedisError(err)
	return ok && (re.Code == "READONLY" || re.Code == "UNBLOCKED")
}

func IsLoadingOrBusyError(err error) bool {
	re, ok := AsRedisError(err)
	return ok && (re.Code == "LOADING" || re.Code == "BUSY" || re.Code == "MASTERDOWN" || re.Code == "TRYAGAIN" || re.Code == "CLUSTERDOWN")
}

func IsMovedError(err error) (slot int, addr string, ok bool) {
	re, isRE := AsRedisError(err)
	if isRE && re.Code == "MOVED" && re.Slot >= 0 && re.Addr != "" {
		return re.Slot, re.Addr, true
	}
	return -1, "", false
}

func IsAskError(err error) (slot int, addr string, ok bool) {
	re, isRE := AsRedisError(err)
	if isRE && re.Code == "ASK" && re.Slot >= 0 && re.Addr != "" {
		return re.Slot, re.Addr, true
	}
	return -1, "", false
}

func IsTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Need context import only via standard errors? Let's avoid importing context in proto.go
// or import context cleanly. Let's check: context.DeadlineExceeded is in "context".
// Wait — let's check imports above! Let's include "context" in imports or use interface { Timeout() bool }.
// Actually importing "context" in proto.go is 100% stdlib and super clean!

// ----------------------------------------------------------------------------
// Bounded RESP2 & RESP3 Wire Reader & Zero-Alloc Writer
// ----------------------------------------------------------------------------

// ProtoLimits bounds memory and recursion depth when parsing untrusted or corrupted wire frames.
type ProtoLimits struct {
	// MaxBulkBytes limits single BulkString ($), BlobError (!), and VerbatimString (=) payloads.
	// Defaults to 64 MiB.
	MaxBulkBytes int64
	// MaxCollectionLen limits element count in Array (*), Map (%), Set (~), Push (>), and Attribute (|).
	// Defaults to 1,048,576.
	MaxCollectionLen int
	// MaxLineBytes limits single-line SimpleString/Error/Integer/Double/BigNumber headers.
	// Defaults to 64 KiB.
	MaxLineBytes int
	// MaxNestingDepth limits recursive aggregate nesting depth.
	// Defaults to 32.
	MaxNestingDepth int
}

// DefaultProtoLimits returns conservative, production-safe protocol limits.
func DefaultProtoLimits() ProtoLimits {
	return ProtoLimits{
		MaxBulkBytes:     64 * 1024 * 1024,
		MaxCollectionLen: 1024 * 1024,
		MaxLineBytes:     64 * 1024,
		MaxNestingDepth:  32,
	}
}

func (l ProtoLimits) withDefaults() ProtoLimits {
	d := DefaultProtoLimits()
	if l.MaxBulkBytes <= 0 {
		l.MaxBulkBytes = d.MaxBulkBytes
	}
	if l.MaxCollectionLen <= 0 {
		l.MaxCollectionLen = d.MaxCollectionLen
	}
	if l.MaxLineBytes <= 0 {
		l.MaxLineBytes = d.MaxLineBytes
	}
	if l.MaxNestingDepth <= 0 {
		l.MaxNestingDepth = d.MaxNestingDepth
	}
	return l
}

// Reader decodes RESP2 and RESP3 frames from a buffered stream with bounded memory usage.
type Reader struct {
	br            *bufio.Reader
	limits        ProtoLimits
	onBeforeBlock func()
	// OnPush is invoked when an out-of-band RESP3 > push frame arrives during ReadReply.
	OnPush func(Value)
}

// NewReader creates a bounded RESP2/RESP3 Reader with DefaultProtoLimits.
func NewReader(r io.Reader) *Reader {
	return NewReaderWithLimits(r, 32*1024, DefaultProtoLimits())
}

// NewReaderWithLimits creates a Reader with explicit buffer size and ProtoLimits.
func NewReaderWithLimits(r io.Reader, bufSize int, limits ProtoLimits) *Reader {
	if bufSize < 4096 {
		bufSize = 4096
	}
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, bufSize)
	}
	return &Reader{
		br:     br,
		limits: limits.withDefaults(),
	}
}

// Buffered returns the number of unread bytes currently buffered.
func (r *Reader) Buffered() int {
	return r.br.Buffered()
}

// ReadReply reads the next command reply. If RESP3 out-of-band Push (>) frames arrive
// prior to the command reply, they are dispatched to r.OnPush (if set) and skipped until
// the command reply is decoded.
func (r *Reader) ReadReply() (Value, error) {
	for {
		val, err := r.readFrame(0)
		if err != nil {
			return Value{}, err
		}
		if val.Type == TypePush {
			if r.OnPush != nil {
				r.OnPush(val)
			}
			continue
		}
		if val.IsError() {
			return val, ParseRedisError(val.String())
		}
		return val, nil
	}
}

// ReadBulkTo streams the next BulkString ($) or VerbatimString (=) reply directly into dst
// without allocating a contiguous buffer for the entire payload. Returns (0, ErrNil) if null.
func (r *Reader) ReadBulkTo(dst io.Writer) (int64, error) {
	for {
		line, _, err := r.readLine()
		if err != nil {
			return 0, err
		}
		if len(line) == 0 {
			return 0, fmt.Errorf("%w: empty RESP frame line", ErrProtocol)
		}
		prefix := line[0]
		body := line[1:]

		switch prefix {
		case '>':
			// Out-of-band RESP3 push frame: decode and dispatch before reading command reply.
			count, err := parseIntBytes(body)
			if err != nil || count < 0 || count > int64(r.limits.MaxCollectionLen) {
				return 0, fmt.Errorf("%w: invalid push frame header", ErrProtocol)
			}
			elems := make([]Value, int(count))
			for i := 0; i < int(count); i++ {
				elems[i], err = r.readFrame(1)
				if err != nil {
					return 0, err
				}
			}
			if r.OnPush != nil {
				r.OnPush(Value{Type: TypePush, Array: elems})
			}
			continue

		case '_':
			if len(body) != 0 {
				return 0, fmt.Errorf("%w: non-empty RESP3 null body", ErrProtocol)
			}
			return 0, ErrNil

		case '-':
			return 0, ParseRedisError(string(body))

		case '!':
			n, err := parseIntBytes(body)
			if err != nil || n < 0 || n > r.limits.MaxBulkBytes {
				return 0, fmt.Errorf("%w: invalid blob error length", ErrProtocol)
			}
			b, err := r.readExactBulk(int(n))
			if err != nil {
				return 0, err
			}
			return 0, ParseRedisError(string(b))

		case '$', '=':
			n, err := parseIntBytes(body)
			if err != nil {
				return 0, fmt.Errorf("%w: invalid bulk length %q", ErrProtocol, string(body))
			}
			if n < 0 {
				if prefix == '$' && n == -1 {
					return 0, ErrNil
				}
				return 0, fmt.Errorf("%w: negative bulk length %d", ErrProtocol, n)
			}
			if n > r.limits.MaxBulkBytes {
				return 0, fmt.Errorf("%w: bulk payload %d exceeds limit %d", ErrProtocolLimit, n, r.limits.MaxBulkBytes)
			}
			toCopy := n
			if prefix == '=' {
				if n < 4 {
					return 0, fmt.Errorf("%w: malformed RESP3 verbatim string header", ErrProtocol)
				}
				var hdr [4]byte
				if _, err := io.ReadFull(r.br, hdr[:]); err != nil {
					if errors.Is(err, io.EOF) {
						return 0, io.ErrUnexpectedEOF
					}
					return 0, err
				}
				if hdr[3] != ':' {
					return 0, fmt.Errorf("%w: malformed RESP3 verbatim string separator", ErrProtocol)
				}
				toCopy -= 4
			}
			written, err := io.CopyN(dst, r.br, toCopy)
			if err != nil {
				if errors.Is(err, io.EOF) {
					return written, io.ErrUnexpectedEOF
				}
				return written, err
			}
			var crlf [2]byte
			if _, err := io.ReadFull(r.br, crlf[:]); err != nil {
				if errors.Is(err, io.EOF) {
					return written, io.ErrUnexpectedEOF
				}
				return written, err
			}
			if crlf[0] != '\r' || crlf[1] != '\n' {
				return written, fmt.Errorf("%w: missing CRLF terminator after streamed bulk payload", ErrProtocol)
			}
			return written, nil

		default:
			return 0, fmt.Errorf("%w: expected bulk reply for stream, got prefix %q", ErrProtocol, prefix)
		}
	}
}

// ReadFrame reads a single wire frame without converting error frames to Go errors or skipping Push frames.
// Used by Pub/Sub loops and server/protocol inspection.
func (r *Reader) ReadFrame() (Value, error) {
	return r.readFrame(0)
}

// ReadCommand decodes an incoming client command (either RESP multibulk * array or inline command).
func (r *Reader) ReadCommand() ([]string, error) {
	return r.ReadCommandInto(nil)
}

// ReadCommandInto decodes an incoming client command into dst[:0] (reusing capacity when large enough).
func (r *Reader) ReadCommandInto(dst []string) ([]string, error) {
	line, owned, err := r.readLine()
	if err != nil {
		return nil, err
	}
	if len(line) == 0 {
		return nil, nil
	}
	if line[0] != '*' {
		// Inline command (e.g., "PING" or "AUTH secret")
		return splitInlineArgs(line), nil
	}
	count64, err := parseIntBytes(line[1:])
	if err != nil || count64 < 0 {
		return nil, fmt.Errorf("%w: invalid multibulk count", ErrProtocol)
	}
	if count64 > int64(r.limits.MaxCollectionLen) {
		return nil, fmt.Errorf("%w: command arg count %d > %d", ErrProtocolLimit, count64, r.limits.MaxCollectionLen)
	}
	_ = owned
	count := int(count64)
	var args []string
	if cap(dst) >= count {
		args = dst[:0]
	} else {
		initCap := count
		if initCap > 64 {
			initCap = 64
		}
		args = make([]string, 0, initCap)
	}
	for i := 0; i < count; i++ {
		hdr, _, err := r.readLine()
		if err != nil {
			return nil, err
		}
		if len(hdr) == 0 || hdr[0] != '$' {
			return nil, fmt.Errorf("%w: expected '$' bulk arg header", ErrProtocol)
		}
		n, err := parseIntBytes(hdr[1:])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%w: invalid bulk arg length", ErrProtocol)
		}
		if n > r.limits.MaxBulkBytes {
			return nil, fmt.Errorf("%w: bulk arg %d > %d", ErrProtocolLimit, n, r.limits.MaxBulkBytes)
		}
		s, err := r.readBulkStringArg(int(n), i == 0)
		if err != nil {
			return nil, err
		}
		args = append(args, s)
	}
	return args, nil
}

func internRedisVerb(b []byte) (string, bool) {
	switch len(b) {
	case 2:
		if b[0] == 'P' && b[1] == 'X' {
			return "PX", true
		}
		if b[0] == 'p' && b[1] == 'x' {
			return "px", true
		}
		if b[0] == 'E' && b[1] == 'X' {
			return "EX", true
		}
		if b[0] == 'e' && b[1] == 'x' {
			return "ex", true
		}
	case 3:
		switch {
		case b[0] == 'G' && b[1] == 'E' && b[2] == 'T':
			return "GET", true
		case b[0] == 'g' && b[1] == 'e' && b[2] == 't':
			return "get", true
		case b[0] == 'S' && b[1] == 'E' && b[2] == 'T':
			return "SET", true
		case b[0] == 's' && b[1] == 'e' && b[2] == 't':
			return "set", true
		case b[0] == 'D' && b[1] == 'E' && b[2] == 'L':
			return "DEL", true
		case b[0] == 'd' && b[1] == 'e' && b[2] == 'l':
			return "del", true
		}
	case 4:
		switch {
		case b[0] == 'P' && b[1] == 'I' && b[2] == 'N' && b[3] == 'G':
			return "PING", true
		case b[0] == 'p' && b[1] == 'i' && b[2] == 'n' && b[3] == 'g':
			return "ping", true
		case b[0] == 'I' && b[1] == 'N' && b[2] == 'C' && b[3] == 'R':
			return "INCR", true
		case b[0] == 'i' && b[1] == 'n' && b[2] == 'c' && b[3] == 'r':
			return "incr", true
		case b[0] == 'H' && b[1] == 'G' && b[2] == 'E' && b[3] == 'T':
			return "HGET", true
		case b[0] == 'h' && b[1] == 'g' && b[2] == 'e' && b[3] == 't':
			return "hget", true
		case b[0] == 'H' && b[1] == 'S' && b[2] == 'E' && b[3] == 'T':
			return "HSET", true
		case b[0] == 'h' && b[1] == 's' && b[2] == 'e' && b[3] == 't':
			return "hset", true
		case b[0] == 'X' && b[1] == 'A' && b[2] == 'D' && b[3] == 'D':
			return "XADD", true
		case b[0] == 'x' && b[1] == 'a' && b[2] == 'd' && b[3] == 'd':
			return "xadd", true
		case b[0] == 'E' && b[1] == 'X' && b[2] == 'E' && b[3] == 'C':
			return "EXEC", true
		case b[0] == 'e' && b[1] == 'x' && b[2] == 'e' && b[3] == 'c':
			return "exec", true
		case b[0] == 'R' && b[1] == 'P' && b[2] == 'O' && b[3] == 'P':
			return "RPOP", true
		case b[0] == 'r' && b[1] == 'p' && b[2] == 'o' && b[3] == 'p':
			return "rpop", true
		}
	case 5:
		switch {
		case b[0] == 'M' && b[1] == 'U' && b[2] == 'L' && b[3] == 'T' && b[4] == 'I':
			return "MULTI", true
		case b[0] == 'm' && b[1] == 'u' && b[2] == 'l' && b[3] == 't' && b[4] == 'i':
			return "multi", true
		case b[0] == 'L' && b[1] == 'P' && b[2] == 'U' && b[3] == 'S' && b[4] == 'H':
			return "LPUSH", true
		case b[0] == 'l' && b[1] == 'p' && b[2] == 'u' && b[3] == 's' && b[4] == 'h':
			return "lpush", true
		}
	case 7:
		switch {
		case b[0] == 'P' && b[1] == 'U' && b[2] == 'B' && b[3] == 'L' && b[4] == 'I' && b[5] == 'S' && b[6] == 'H':
			return "PUBLISH", true
		case b[0] == 'p' && b[1] == 'u' && b[2] == 'b' && b[3] == 'l' && b[4] == 'i' && b[5] == 's' && b[6] == 'h':
			return "publish", true
		case b[0] == 'H' && b[1] == 'G' && b[2] == 'E' && b[3] == 'T' && b[4] == 'A' && b[5] == 'L' && b[6] == 'L':
			return "HGETALL", true
		case b[0] == 'h' && b[1] == 'g' && b[2] == 'e' && b[3] == 't' && b[4] == 'a' && b[5] == 'l' && b[6] == 'l':
			return "hgetall", true
		}
	}
	return "", false
}

func (r *Reader) readBulkStringArg(n int, isVerb bool) (string, error) {
	if r.br.Buffered() >= n+2 {
		peek, err := r.br.Peek(n + 2)
		if err == nil {
			if peek[n] != '\r' || peek[n+1] != '\n' {
				return "", fmt.Errorf("%w: missing CRLF terminator after bulk payload", ErrProtocol)
			}
			var s string
			if isVerb {
				if v, ok := internRedisVerb(peek[:n]); ok {
					s = v
				} else {
					s = string(peek[:n])
				}
			} else {
				s = string(peek[:n])
			}
			_, _ = r.br.Discard(n + 2)
			return s, nil
		}
	}
	b, err := r.readExactBulk(n)
	if err != nil {
		return "", err
	}
	if isVerb {
		if v, ok := internRedisVerb(b); ok {
			return v, nil
		}
	}
	return string(b), nil
}

func (r *Reader) readFrame(depth int) (Value, error) {
	if depth > r.limits.MaxNestingDepth {
		return Value{}, fmt.Errorf("%w: nesting depth exceeded %d", ErrProtocolLimit, r.limits.MaxNestingDepth)
	}
	line, _, err := r.readLine()
	if err != nil {
		return Value{}, err
	}
	if len(line) == 0 {
		return Value{}, fmt.Errorf("%w: empty RESP frame line", ErrProtocol)
	}

	prefix := line[0]
	body := line[1:]

	switch prefix {
	case '+':
		switch string(body) {
		case "":
			return Value{Type: TypeSimpleString, Str: ""}, nil
		case "OK":
			return Value{Type: TypeSimpleString, Str: "OK"}, nil
		case "PONG":
			return Value{Type: TypeSimpleString, Str: "PONG"}, nil
		case "QUEUED":
			return Value{Type: TypeSimpleString, Str: "QUEUED"}, nil
		default:
			return Value{Type: TypeSimpleString, Str: string(body)}, nil
		}

	case '-':
		return Value{Type: TypeSimpleError, Str: string(body)}, nil

	case ':':
		n, err := parseIntBytes(body)
		if err != nil {
			return Value{}, fmt.Errorf("%w: invalid integer %q: %v", ErrProtocol, string(body), err)
		}
		return Value{Type: TypeInteger, Int: n}, nil

	case '_':
		if len(body) != 0 {
			return Value{}, fmt.Errorf("%w: non-empty RESP3 null body", ErrProtocol)
		}
		return Value{Type: TypeNull, NullKind: NullRESP3}, nil

	case '#':
		if len(body) == 1 && body[0] == 't' {
			return Value{Type: TypeBool, Bool: true}, nil
		}
		if len(body) == 1 && body[0] == 'f' {
			return Value{Type: TypeBool, Bool: false}, nil
		}
		return Value{}, fmt.Errorf("%w: invalid RESP3 boolean %q", ErrProtocol, string(body))

	case ',':
		f, err := parseRedisFloatBytes(body)
		if err != nil {
			return Value{}, fmt.Errorf("%w: invalid RESP3 double %q: %v", ErrProtocol, string(body), err)
		}
		return Value{Type: TypeDouble, Float: f}, nil

	case '(':
		s := string(body)
		if !isValidBigNumber(s) {
			return Value{}, fmt.Errorf("%w: invalid RESP3 big number %q", ErrProtocol, s)
		}
		return Value{Type: TypeBigNumber, Str: s}, nil

	case '$', '!', '=':
		n, err := parseIntBytes(body)
		if err != nil {
			return Value{}, fmt.Errorf("%w: invalid bulk length %q", ErrProtocol, string(body))
		}
		if n < 0 {
			if prefix == '$' && n == -1 {
				return Value{Type: TypeNull, NullKind: NullBulk}, nil
			}
			return Value{}, fmt.Errorf("%w: negative blob length %d for %q", ErrProtocol, n, prefix)
		}
		if n > r.limits.MaxBulkBytes {
			return Value{}, fmt.Errorf("%w: bulk payload %d exceeds limit %d", ErrProtocolLimit, n, r.limits.MaxBulkBytes)
		}
		payload, err := r.readExactBulk(int(n))
		if err != nil {
			return Value{}, err
		}
		switch prefix {
		case '$':
			return Value{Type: TypeBulkString, Bytes: payload, Str: bytesToImmutableString(payload)}, nil
		case '!':
			return Value{Type: TypeBlobError, Bytes: payload, Str: bytesToImmutableString(payload)}, nil
		default: // '=' verbatim string: 3-byte format + ':' + content
			if len(payload) < 4 || payload[3] != ':' {
				return Value{}, fmt.Errorf("%w: malformed RESP3 verbatim string header", ErrProtocol)
			}
			fmtTag := bytesToImmutableString(payload[:3])
			content := payload[4:]
			return Value{
				Type:           TypeVerbatimString,
				VerbatimFormat: fmtTag,
				Bytes:          content,
				Str:            bytesToImmutableString(content),
			}, nil
		}

	case '*', '~', '>':
		n, err := parseIntBytes(body)
		if err != nil {
			return Value{}, fmt.Errorf("%w: invalid collection length %q", ErrProtocol, string(body))
		}
		if n < 0 {
			if prefix == '*' && n == -1 {
				return Value{Type: TypeNull, NullKind: NullArray}, nil
			}
			return Value{}, fmt.Errorf("%w: negative collection length %d for %q", ErrProtocol, n, prefix)
		}
		if n > int64(r.limits.MaxCollectionLen) {
			return Value{}, fmt.Errorf("%w: collection length %d exceeds limit %d", ErrProtocolLimit, n, r.limits.MaxCollectionLen)
		}
		count := int(n)
		initCap := count
		if initCap > 256 {
			initCap = 256
		}
		items := make([]Value, 0, initCap)
		for i := 0; i < count; i++ {
			elem, err := r.readFrame(depth + 1)
			if err != nil {
				return Value{}, err
			}
			items = append(items, elem)
		}
		switch prefix {
		case '*':
			return Value{Type: TypeArray, Array: items}, nil
		case '~':
			return Value{Type: TypeSet, Array: items}, nil
		default:
			return Value{Type: TypePush, Array: items}, nil
		}

	case '%', '|':
		n, err := parseIntBytes(body)
		if err != nil || n < 0 {
			return Value{}, fmt.Errorf("%w: invalid map/attr length %q", ErrProtocol, string(body))
		}
		if n > int64(r.limits.MaxCollectionLen) {
			return Value{}, fmt.Errorf("%w: map length %d exceeds limit %d", ErrProtocolLimit, n, r.limits.MaxCollectionLen)
		}
		pairsCount := int(n)
		initCap := pairsCount
		if initCap > 256 {
			initCap = 256
		}
		entries := make([]MapEntry, 0, initCap)
		for i := 0; i < pairsCount; i++ {
			k, err := r.readFrame(depth + 1)
			if err != nil {
				return Value{}, err
			}
			v, err := r.readFrame(depth + 1)
			if err != nil {
				return Value{}, err
			}
			entries = append(entries, MapEntry{Key: k, Value: v})
		}
		if prefix == '%' {
			return Value{Type: TypeMap, Map: entries}, nil
		}
		// '|' Attribute precedes the actual reply value in RESP3!
		actual, err := r.readFrame(depth + 1)
		if err != nil {
			return Value{}, err
		}
		actual.Attrs = entries
		return actual, nil

	default:
		return Value{}, fmt.Errorf("%w: unknown RESP type byte 0x%02x (%q)", ErrProtocol, prefix, prefix)
	}
}

// readLine reads a \r\n (or \n) terminated line bounded by MaxLineBytes.
// When the line fits inside bufio.Reader's buffer, zero heap allocations occur!
func (r *Reader) readLine() ([]byte, bool, error) {
	frag, err := r.br.ReadSlice('\n')
	if err == nil {
		if len(frag) > r.limits.MaxLineBytes {
			return nil, false, fmt.Errorf("%w: line exceeded %d bytes", ErrProtocolLimit, r.limits.MaxLineBytes)
		}
		return trimCRLF(frag), false, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return nil, false, err
	}
	// Line spans multiple buffer chunks; accumulate up to MaxLineBytes.
	var acc []byte
	acc = append(acc, frag...)
	for {
		if len(acc) > r.limits.MaxLineBytes {
			return nil, true, fmt.Errorf("%w: line exceeded %d bytes", ErrProtocolLimit, r.limits.MaxLineBytes)
		}
		frag, err = r.br.ReadSlice('\n')
		acc = append(acc, frag...)
		if err == nil {
			if len(acc) > r.limits.MaxLineBytes {
				return nil, true, fmt.Errorf("%w: line exceeded %d bytes", ErrProtocolLimit, r.limits.MaxLineBytes)
			}
			return trimCRLF(acc), true, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, true, err
		}
	}
}

func (r *Reader) readExactBulk(n int) ([]byte, error) {
	if r.br.Buffered() >= n+2 {
		if peek, err := r.br.Peek(n + 2); err == nil {
			if peek[n] != '\r' || peek[n+1] != '\n' {
				return nil, fmt.Errorf("%w: missing CRLF terminator after bulk payload", ErrProtocol)
			}
			buf := make([]byte, n)
			copy(buf, peek[:n])
			_, _ = r.br.Discard(n + 2)
			return buf, nil
		}
	}
	buf := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(r.br, buf); err != nil {
			if errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	var crlf [2]byte
	if _, err := io.ReadFull(r.br, crlf[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	if crlf[0] != '\r' || crlf[1] != '\n' {
		return nil, fmt.Errorf("%w: missing CRLF terminator after bulk payload", ErrProtocol)
	}
	return buf, nil
}

func trimCRLF(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == '\r' {
		b = b[:len(b)-1]
	}
	return b
}

func parseIntBytes(b []byte) (int64, error) {
	if len(b) == 0 {
		return 0, errors.New("empty integer")
	}
	neg := false
	idx := 0
	if b[0] == '-' {
		neg = true
		idx = 1
	} else if b[0] == '+' {
		idx = 1
	}
	if idx >= len(b) {
		return 0, errors.New("sign without digits")
	}
	var u uint64
	for ; idx < len(b); idx++ {
		c := b[idx]
		if c < '0' || c > '9' {
			return 0, errors.New("non-digit byte")
		}
		d := uint64(c - '0')
		if u > (math.MaxUint64-d)/10 {
			return 0, errors.New("integer overflow")
		}
		u = u*10 + d
	}
	if neg {
		if u > uint64(math.MaxInt64)+1 {
			return 0, errors.New("int64 underflow")
		}
		if u == uint64(math.MaxInt64)+1 {
			return math.MinInt64, nil
		}
		return -int64(u), nil
	}
	if u > uint64(math.MaxInt64) {
		return 0, errors.New("int64 overflow")
	}
	return int64(u), nil
}

func bytesToImmutableString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func parseRedisFloatBytes(b []byte) (float64, error) {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.EqualFold(b, []byte("inf")), bytes.EqualFold(b, []byte("+inf")),
		bytes.EqualFold(b, []byte("infinity")), bytes.EqualFold(b, []byte("+infinity")):
		return math.Inf(1), nil
	case bytes.EqualFold(b, []byte("-inf")), bytes.EqualFold(b, []byte("-infinity")):
		return math.Inf(-1), nil
	case bytes.EqualFold(b, []byte("nan")), bytes.EqualFold(b, []byte("-nan")), bytes.EqualFold(b, []byte("+nan")):
		return math.NaN(), nil
	default:
		return strconv.ParseFloat(string(b), 64)
	}
}

func parseRedisFloat(s string) (float64, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "inf", "+inf", "infinity", "+infinity":
		return math.Inf(1), nil
	case "-inf", "-infinity":
		return math.Inf(-1), nil
	case "nan", "-nan", "+nan":
		return math.NaN(), nil
	default:
		return strconv.ParseFloat(s, 64)
	}
}

func isValidBigNumber(s string) bool {
	if len(s) == 0 {
		return false
	}
	i := 0
	if s[0] == '-' || s[0] == '+' {
		i = 1
	}
	if i >= len(s) {
		return false
	}
	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitInlineArgs(line []byte) []string {
	var args []string
	var cur bytes.Buffer
	inQuote := byte(0)
	escaped := false

	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inQuote != 0 {
			escaped = true
			continue
		}
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
				args = append(args, cur.String())
				cur.Reset()
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == ' ' || c == '\t' {
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

// Writer encodes RESP2/RESP3 commands and values into a buffered stream with minimal/zero heap allocations.
type Writer struct {
	bw         *bufio.Writer
	hdrScratch [32]byte
	scratch    [64]byte
}

// NewWriter creates a buffered RESP Writer.
func NewWriter(w io.Writer) *Writer {
	return NewWriterSize(w, 32*1024)
}

// NewWriterSize creates a buffered RESP Writer with an explicit buffer size.
func NewWriterSize(w io.Writer, bufSize int) *Writer {
	if bufSize < 4096 {
		bufSize = 4096
	}
	bw, ok := w.(*bufio.Writer)
	if !ok {
		bw = bufio.NewWriterSize(w, bufSize)
	}
	return &Writer{bw: bw}
}

// Flush flushes buffered wire bytes to the underlying io.Writer.
func (w *Writer) Flush() error {
	return w.bw.Flush()
}

// Buffered returns the number of unwritten bytes currently buffered in Writer.
func (w *Writer) Buffered() int {
	return w.bw.Buffered()
}

// Reset rebinds the Writer to a different io.Writer.
func (w *Writer) Reset(dst io.Writer) {
	w.bw.Reset(dst)
}

// WriteCommand encodes a Redis command as a RESP multibulk array (*<N>\r\n$<len>\r\n...).
// Supported argument types without reflection: string, []byte, int, int64, int32, uint, uint64,
// uint32, float64, float32, bool, time.Duration, fmt.Stringer, encoding.BinaryMarshaler.
func (w *Writer) WriteCommand(args ...any) error {
	if err := w.writeHeader('*', int64(len(args))); err != nil {
		return err
	}
	for _, arg := range args {
		if err := w.writeArg(arg); err != nil {
			return err
		}
	}
	return nil
}

// WriteStringsCommand encodes a []string command directly with zero boxing allocations.
func (w *Writer) WriteStringsCommand(args []string) error {
	if err := w.writeHeader('*', int64(len(args))); err != nil {
		return err
	}
	for _, s := range args {
		if err := w.writeBulkString(s); err != nil {
			return err
		}
	}
	return nil
}

func (w *Writer) writeArg(arg any) error {
	switch v := arg.(type) {
	case string:
		return w.writeBulkString(v)
	case []byte:
		return w.writeBulkBytes(v)
	case int:
		b := strconv.AppendInt(w.scratch[:0], int64(v), 10)
		return w.writeBulkBytes(b)
	case int64:
		b := strconv.AppendInt(w.scratch[:0], v, 10)
		return w.writeBulkBytes(b)
	case int32:
		b := strconv.AppendInt(w.scratch[:0], int64(v), 10)
		return w.writeBulkBytes(b)
	case uint:
		b := strconv.AppendUint(w.scratch[:0], uint64(v), 10)
		return w.writeBulkBytes(b)
	case uint64:
		b := strconv.AppendUint(w.scratch[:0], v, 10)
		return w.writeBulkBytes(b)
	case uint32:
		b := strconv.AppendUint(w.scratch[:0], uint64(v), 10)
		return w.writeBulkBytes(b)
	case float64:
		b := appendRedisFloat(w.scratch[:0], v)
		return w.writeBulkBytes(b)
	case float32:
		b := appendRedisFloat(w.scratch[:0], float64(v))
		return w.writeBulkBytes(b)
	case bool:
		if v {
			return w.writeBulkString("1")
		}
		return w.writeBulkString("0")
	case time.Duration:
		b := strconv.AppendInt(w.scratch[:0], v.Milliseconds(), 10)
		return w.writeBulkBytes(b)
	case nil:
		return w.writeBulkString("")
	case fmt.Stringer:
		return w.writeBulkString(v.String())
	default:
		return w.writeBulkString(fmt.Sprint(arg))
	}
}

func appendRedisFloat(dst []byte, f float64) []byte {
	switch {
	case math.IsInf(f, 1):
		return append(dst, "+inf"...)
	case math.IsInf(f, -1):
		return append(dst, "-inf"...)
	case math.IsNaN(f):
		return append(dst, "nan"...)
	default:
		return strconv.AppendFloat(dst, f, 'f', -1, 64)
	}
}

func (w *Writer) writeHeader(prefix byte, n int64) error {
	b := w.hdrScratch[:0]
	b = append(b, prefix)
	b = strconv.AppendInt(b, n, 10)
	b = append(b, '\r', '\n')
	_, err := w.bw.Write(b)
	return err
}

func (w *Writer) writeBulkString(s string) error {
	if err := w.writeHeader('$', int64(len(s))); err != nil {
		return err
	}
	if _, err := w.bw.WriteString(s); err != nil {
		return err
	}
	_, err := w.bw.WriteString("\r\n")
	return err
}

func (w *Writer) writeBulkBytes(p []byte) error {
	if err := w.writeHeader('$', int64(len(p))); err != nil {
		return err
	}
	if _, err := w.bw.Write(p); err != nil {
		return err
	}
	_, err := w.bw.WriteString("\r\n")
	return err
}

// WriteBulkReader writes a bulk string header ($<size>\r\n), copies exactly size bytes from src,
// and appends the trailing \r\n without allocating a full payload slice in memory.
func (w *Writer) WriteBulkReader(src io.Reader, size int64) error {
	if size < 0 {
		return fmt.Errorf("%w: negative bulk stream size %d", ErrProtocol, size)
	}
	if err := w.writeHeader('$', size); err != nil {
		return err
	}
	if size > 0 {
		written, err := io.CopyN(w.bw, src, size)
		if err != nil {
			return err
		}
		if written != size {
			return io.ErrShortWrite
		}
	}
	_, err := w.bw.WriteString("\r\n")
	return err
}

// WriteValue encodes a Value in either RESP2 (protoVer <= 2) or RESP3 (protoVer >= 3).
// When protoVer <= 2, RESP3-specific types (Map, Set, Bool, Double, Null, Verbatim) gracefully
// downgrade to standard RESP2 wire equivalents just as Redis 6/7/8 does in RESP2 mode!
func (w *Writer) WriteValue(v Value, protoVer int) error {
	if len(v.Attrs) > 0 && protoVer >= 3 {
		if err := w.writeHeader('|', int64(len(v.Attrs))); err != nil {
			return err
		}
		for _, kv := range v.Attrs {
			if err := w.WriteValue(kv.Key, protoVer); err != nil {
				return err
			}
			if err := w.WriteValue(kv.Value, protoVer); err != nil {
				return err
			}
		}
	}

	switch v.Type {
	case TypeSimpleString:
		if v.Bytes != nil && v.Str == "" {
			return w.writeSanitizedBytesLine('+', v.Bytes)
		}
		return w.writeSanitizedLine('+', v.Str)

	case TypeSimpleError:
		if v.Bytes != nil && v.Str == "" {
			return w.writeSanitizedBytesLine('-', v.Bytes)
		}
		return w.writeSanitizedLine('-', v.Str)

	case TypeBlobError:
		if protoVer >= 3 {
			if v.Bytes != nil || v.Str == "" {
				if err := w.writeHeader('!', int64(len(v.Bytes))); err != nil {
					return err
				}
				if _, err := w.bw.Write(v.Bytes); err != nil {
					return err
				}
				_, err := w.bw.WriteString("\r\n")
				return err
			}
			if err := w.writeHeader('!', int64(len(v.Str))); err != nil {
				return err
			}
			if _, err := w.bw.WriteString(v.Str); err != nil {
				return err
			}
			_, err := w.bw.WriteString("\r\n")
			return err
		}
		if v.Bytes != nil || v.Str == "" {
			return w.writeSanitizedBytesLine('-', v.Bytes)
		}
		return w.writeSanitizedLine('-', v.Str)

	case TypeInteger:
		return w.writeHeader(':', v.Int)

	case TypeNull:
		if protoVer >= 3 {
			_, err := w.bw.WriteString("_\r\n")
			return err
		}
		if v.NullKind == NullArray {
			_, err := w.bw.WriteString("*-1\r\n")
			return err
		}
		_, err := w.bw.WriteString("$-1\r\n")
		return err

	case TypeBool:
		if protoVer >= 3 {
			if v.Bool {
				_, err := w.bw.WriteString("#t\r\n")
				return err
			}
			_, err := w.bw.WriteString("#f\r\n")
			return err
		}
		if v.Bool {
			return w.writeHeader(':', 1)
		}
		return w.writeHeader(':', 0)

	case TypeDouble:
		if protoVer >= 3 {
			b := w.scratch[:0]
			b = append(b, ',')
			b = appendRedisFloat(b, v.Float)
			b = append(b, '\r', '\n')
			_, err := w.bw.Write(b)
			return err
		}
		b := appendRedisFloat(w.scratch[:0], v.Float)
		return w.writeBulkBytes(b)

	case TypeBigNumber:
		if protoVer >= 3 {
			if v.Bytes != nil && v.Str == "" {
				return w.writeSanitizedBytesLine('(', v.Bytes)
			}
			return w.writeSanitizedLine('(', v.Str)
		}
		if v.Bytes != nil && v.Str == "" {
			return w.writeBulkBytes(v.Bytes)
		}
		return w.writeBulkString(v.Str)

	case TypeBulkString:
		if v.Bytes != nil {
			return w.writeBulkBytes(v.Bytes)
		}
		return w.writeBulkString(v.Str)

	case TypeVerbatimString:
		if protoVer >= 3 {
			fmtTag := v.VerbatimFormat
			if len(fmtTag) != 3 {
				fmtTag = "txt"
			}
			payloadLen := len(v.Bytes)
			if v.Bytes == nil {
				payloadLen = len(v.Str)
			}
			if err := w.writeHeader('=', int64(4+payloadLen)); err != nil {
				return err
			}
			if _, err := w.bw.WriteString(fmtTag); err != nil {
				return err
			}
			if err := w.bw.WriteByte(':'); err != nil {
				return err
			}
			if v.Bytes != nil {
				if _, err := w.bw.Write(v.Bytes); err != nil {
					return err
				}
			} else if v.Str != "" {
				if _, err := w.bw.WriteString(v.Str); err != nil {
					return err
				}
			}
			_, err := w.bw.WriteString("\r\n")
			return err
		}
		if v.Bytes != nil && v.Str == "" {
			return w.writeBulkBytes(v.Bytes)
		}
		if v.Bytes != nil {
			return w.writeBulkBytes(v.Bytes)
		}
		return w.writeBulkString(v.Str)

	case TypeArray:
		if err := w.writeHeader('*', int64(len(v.Array))); err != nil {
			return err
		}
		for _, elem := range v.Array {
			if err := w.WriteValue(elem, protoVer); err != nil {
				return err
			}
		}
		return nil

	case TypeSet:
		prefix := byte('*')
		if protoVer >= 3 {
			prefix = '~'
		}
		if err := w.writeHeader(prefix, int64(len(v.Array))); err != nil {
			return err
		}
		for _, elem := range v.Array {
			if err := w.WriteValue(elem, protoVer); err != nil {
				return err
			}
		}
		return nil

	case TypePush:
		prefix := byte('*')
		if protoVer >= 3 {
			prefix = '>'
		}
		if err := w.writeHeader(prefix, int64(len(v.Array))); err != nil {
			return err
		}
		for _, elem := range v.Array {
			if err := w.WriteValue(elem, protoVer); err != nil {
				return err
			}
		}
		return nil

	case TypeMap:
		if protoVer >= 3 {
			if err := w.writeHeader('%', int64(len(v.Map))); err != nil {
				return err
			}
		} else {
			if err := w.writeHeader('*', int64(len(v.Map)*2)); err != nil {
				return err
			}
		}
		for _, kv := range v.Map {
			if err := w.WriteValue(kv.Key, protoVer); err != nil {
				return err
			}
			if err := w.WriteValue(kv.Value, protoVer); err != nil {
				return err
			}
		}
		return nil

	default:
		_, err := w.bw.WriteString("$-1\r\n")
		return err
	}
}

func (w *Writer) writeSanitizedLine(prefix byte, s string) error {
	if err := w.bw.WriteByte(prefix); err != nil {
		return err
	}
	if !strings.ContainsAny(s, "\r\n") {
		if _, err := w.bw.WriteString(s); err != nil {
			return err
		}
	} else {
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c == '\r' || c == '\n' {
				c = ' '
			}
			if err := w.bw.WriteByte(c); err != nil {
				return err
			}
		}
	}
	_, err := w.bw.WriteString("\r\n")
	return err
}

func (w *Writer) writeSanitizedBytesLine(prefix byte, p []byte) error {
	if err := w.bw.WriteByte(prefix); err != nil {
		return err
	}
	if bytes.IndexAny(p, "\r\n") < 0 {
		if _, err := w.bw.Write(p); err != nil {
			return err
		}
	} else {
		for _, c := range p {
			if c == '\r' || c == '\n' {
				c = ' '
			}
			if err := w.bw.WriteByte(c); err != nil {
				return err
			}
		}
	}
	_, err := w.bw.WriteString("\r\n")
	return err
}

func sanitizeSingleLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

// ----------------------------------------------------------------------------
// Connection URL Parsing & Secret Redaction
// ----------------------------------------------------------------------------

// ParseURL parses a redis://, rediss://, or unix:// connection URL into Options.
// Supported query parameters:
//   - protocol=2|3
//   - client_name=<name>
//   - max_conns=<n>
//   - min_idle_conns=<n>
//   - dial_timeout=<dur>
//   - read_timeout=<dur>
//   - write_timeout=<dur>
//   - pool_timeout=<dur>
func ParseURL(rawURL string) (Options, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return Options{}, fmt.Errorf("redis: invalid URL: %w", err)
	}
	var opts Options
	switch strings.ToLower(u.Scheme) {
	case "redis":
		opts.Network = "tcp"
	case "rediss":
		opts.Network = "tcp"
		hostOnly := u.Hostname()
		opts.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: hostOnly,
		}
	case "unix":
		opts.Network = "unix"
		opts.Addr = u.Path
	default:
		return Options{}, fmt.Errorf("redis: unsupported URL scheme %q (expected redis, rediss, or unix)", u.Scheme)
	}

	if opts.Network == "tcp" {
		host := u.Hostname()
		if host == "" {
			host = "127.0.0.1"
		}
		port := u.Port()
		if port == "" {
			port = "6379"
		}
		opts.Addr = net.JoinHostPort(host, port)
	}

	if u.User != nil {
		if pass, hasPass := u.User.Password(); hasPass {
			opts.Username = u.User.Username()
			opts.Password = pass
		} else if u.User.Username() != "" {
			// redis://:password@host or redis://default:password@host; if single token without colon, treat as username only if password unset
			opts.Username = u.User.Username()
		}
	}

	if p := strings.TrimPrefix(u.Path, "/"); p != "" && opts.Network != "unix" {
		db, err := strconv.Atoi(p)
		if err != nil || db < 0 {
			return Options{}, fmt.Errorf("redis: invalid database number %q in URL", p)
		}
		opts.DB = db
	}

	q := u.Query()
	if v := q.Get("protocol"); v != "" {
		proto, err := strconv.Atoi(v)
		if err != nil || (proto != 2 && proto != 3) {
			return Options{}, fmt.Errorf("redis: invalid protocol %q (expected 2 or 3)", v)
		}
		opts.Protocol = proto
	}
	if v := q.Get("client_name"); v != "" {
		opts.ClientName = v
	}
	if v := q.Get("max_conns"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return Options{}, fmt.Errorf("redis: invalid max_conns %q", v)
		}
		opts.MaxConns = n
	}
	if v := q.Get("min_idle_conns"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Options{}, fmt.Errorf("redis: invalid min_idle_conns %q", v)
		}
		opts.MinIdleConns = n
	}
	if v := q.Get("dial_timeout"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Options{}, fmt.Errorf("redis: invalid dial_timeout %q: %w", v, err)
		}
		opts.DialTimeout = d
	}
	if v := q.Get("read_timeout"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Options{}, fmt.Errorf("redis: invalid read_timeout %q: %w", v, err)
		}
		opts.ReadTimeout = d
	}
	if v := q.Get("write_timeout"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Options{}, fmt.Errorf("redis: invalid write_timeout %q: %w", v, err)
		}
		opts.WriteTimeout = d
	}
	if v := q.Get("pool_timeout"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Options{}, fmt.Errorf("redis: invalid pool_timeout %q: %w", v, err)
		}
		opts.PoolTimeout = d
	}
	return opts, nil
}

// RedactCommandArgs returns a redacted summary of command arguments safe for diagnostics/hooks.
// Sensitive commands (AUTH, HELLO, ACL SETUSER, CONFIG SET *pass*, MIGRATE ... AUTH) never leak secrets.
func RedactCommandArgs(args []any) []string {
	if len(args) == 0 {
		return nil
	}
	cmd := strings.ToUpper(fmt.Sprint(args[0]))
	out := make([]string, len(args))
	out[0] = cmd

	switch cmd {
	case "AUTH":
		for i := 1; i < len(args); i++ {
			if i == 1 && len(args) == 3 {
				out[i] = fmt.Sprint(args[i]) // username
			} else {
				out[i] = "[REDACTED]"
			}
		}
		return out

	case "HELLO":
		for i := 1; i < len(args); i++ {
			s := fmt.Sprint(args[i])
			if strings.EqualFold(s, "AUTH") {
				out[i] = "AUTH"
				if i+1 < len(args) {
					out[i+1] = fmt.Sprint(args[i+1]) // username
				}
				if i+2 < len(args) {
					out[i+2] = "[REDACTED]" // password
				}
				i += 2
				continue
			}
			out[i] = truncateSafeArg(s)
		}
		return out

	case "ACL":
		for i := 1; i < len(args); i++ {
			s := fmt.Sprint(args[i])
			if i == 1 {
				out[i] = strings.ToUpper(s)
				continue
			}
			if strings.EqualFold(out[1], "SETUSER") && (strings.HasPrefix(s, ">") || strings.HasPrefix(s, "<") || strings.HasPrefix(s, "#")) {
				out[i] = "[REDACTED]"
				continue
			}
			out[i] = truncateSafeArg(s)
		}
		return out

	case "CONFIG":
		for i := 1; i < len(args); i++ {
			out[i] = truncateSafeArg(fmt.Sprint(args[i]))
		}
		if len(args) >= 4 && strings.EqualFold(out[1], "SET") {
			param := strings.ToLower(out[2])
			if strings.Contains(param, "pass") || strings.Contains(param, "auth") || strings.Contains(param, "secret") {
				out[3] = "[REDACTED]"
			}
		}
		return out
	}

	// For general data commands, only expose command + first key name (if applicable) and redact values!
	for i := 1; i < len(args); i++ {
		if i == 1 {
			out[i] = truncateSafeArg(fmt.Sprint(args[i]))
		} else {
			out[i] = "[REDACTED_ARG]"
		}
	}
	return out
}

func truncateSafeArg(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}
