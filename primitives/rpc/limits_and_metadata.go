package rpc

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MaxWireTimeoutMicros caps wire timeout representations to 24 hours in microseconds
// (86,400,000,000 us) to prevent uint64-to-time.Duration (int64 nanoseconds) overflow.
const MaxWireTimeoutMicros uint64 = 24 * 60 * 60 * 1_000_000

// Limits defines explicit resource, payload, metadata, concurrency, and timeout bounds
// for both Server and Client instances.
type Limits struct {
	MaxRequestBytes           int
	MaxResponseBytes          int
	MaxDecompressedBytes      int
	MaxHeaderBytes            int
	MaxMetadataEntries        int
	MaxMetadataKeyBytes       int
	MaxMetadataValueBytes     int
	MaxConcurrentCalls        int
	MaxConcurrentCallsPerConn int
	MaxAdmissionQueue         int
	MaxAdmissionWait          time.Duration
	MaxConns                  int
	MaxConnsPerIP             int
	MaxPendingHandshakes      int
	MaxPendingClientCalls     int
	MaxConnsPerEndpoint       int
	MaxQueuedWriteBytes       int
	MaxWireTimeout            time.Duration
	MaxHandlerTimeout         time.Duration
	FrameReadTimeout          time.Duration
	WriteTimeout              time.Duration
	IdleTimeout               time.Duration
	HandshakeTimeout          time.Duration
	ShutdownDrainTimeout      time.Duration
}

// DefaultLimits returns conservative, production-safe resource bounds.
func DefaultLimits() Limits {
	return Limits{
		MaxRequestBytes:           4 << 20,  // 4 MiB
		MaxResponseBytes:          4 << 20,  // 4 MiB
		MaxDecompressedBytes:      4 << 20,  // 4 MiB
		MaxHeaderBytes:            16 << 10, // 16 KiB
		MaxMetadataEntries:        64,
		MaxMetadataKeyBytes:       128,
		MaxMetadataValueBytes:     1024,
		MaxConcurrentCalls:        512,
		MaxConcurrentCallsPerConn: 64,
		MaxAdmissionQueue:         128,
		MaxAdmissionWait:          2 * time.Second,
		MaxConns:                  2048,
		MaxConnsPerIP:             128,
		MaxPendingHandshakes:      128,
		MaxPendingClientCalls:     1024,
		MaxConnsPerEndpoint:       8,
		MaxQueuedWriteBytes:       4 << 20, // 4 MiB
		MaxWireTimeout:            24 * time.Hour,
		MaxHandlerTimeout:         30 * time.Second,
		FrameReadTimeout:          10 * time.Second,
		WriteTimeout:              10 * time.Second,
		IdleTimeout:               60 * time.Second,
		HandshakeTimeout:          5 * time.Second,
		ShutdownDrainTimeout:      5 * time.Second,
	}
}

func (l Limits) normalized() Limits {
	def := DefaultLimits()
	if l.MaxRequestBytes <= 0 {
		l.MaxRequestBytes = def.MaxRequestBytes
	}
	if l.MaxResponseBytes <= 0 {
		l.MaxResponseBytes = def.MaxResponseBytes
	}
	if l.MaxDecompressedBytes <= 0 {
		l.MaxDecompressedBytes = l.MaxRequestBytes
	}
	if l.MaxHeaderBytes <= 0 {
		l.MaxHeaderBytes = def.MaxHeaderBytes
	}
	if l.MaxHeaderBytes > math.MaxUint16 {
		l.MaxHeaderBytes = math.MaxUint16
	}
	if l.MaxMetadataEntries <= 0 {
		l.MaxMetadataEntries = def.MaxMetadataEntries
	}
	if l.MaxMetadataKeyBytes <= 0 {
		l.MaxMetadataKeyBytes = def.MaxMetadataKeyBytes
	}
	if l.MaxMetadataValueBytes <= 0 {
		l.MaxMetadataValueBytes = def.MaxMetadataValueBytes
	}
	if l.MaxConcurrentCalls <= 0 {
		l.MaxConcurrentCalls = def.MaxConcurrentCalls
	}
	if l.MaxConcurrentCallsPerConn <= 0 {
		l.MaxConcurrentCallsPerConn = def.MaxConcurrentCallsPerConn
	}
	if l.MaxAdmissionQueue < 0 {
		l.MaxAdmissionQueue = 0
	}
	if l.MaxAdmissionWait <= 0 {
		l.MaxAdmissionWait = def.MaxAdmissionWait
	}
	if l.MaxConns <= 0 {
		l.MaxConns = def.MaxConns
	}
	if l.MaxConnsPerIP <= 0 {
		l.MaxConnsPerIP = def.MaxConnsPerIP
	}
	if l.MaxPendingHandshakes <= 0 {
		l.MaxPendingHandshakes = def.MaxPendingHandshakes
	}
	if l.MaxPendingClientCalls <= 0 {
		l.MaxPendingClientCalls = def.MaxPendingClientCalls
	}
	if l.MaxConnsPerEndpoint <= 0 {
		l.MaxConnsPerEndpoint = def.MaxConnsPerEndpoint
	}
	if l.MaxQueuedWriteBytes <= 0 {
		l.MaxQueuedWriteBytes = def.MaxQueuedWriteBytes
	}
	if l.MaxWireTimeout <= 0 {
		l.MaxWireTimeout = def.MaxWireTimeout
	}
	if l.MaxHandlerTimeout <= 0 {
		l.MaxHandlerTimeout = def.MaxHandlerTimeout
	}
	if l.FrameReadTimeout <= 0 {
		l.FrameReadTimeout = def.FrameReadTimeout
	}
	if l.WriteTimeout <= 0 {
		l.WriteTimeout = def.WriteTimeout
	}
	if l.IdleTimeout <= 0 {
		l.IdleTimeout = def.IdleTimeout
	}
	if l.HandshakeTimeout <= 0 {
		l.HandshakeTimeout = def.HandshakeTimeout
	}
	if l.ShutdownDrainTimeout <= 0 {
		l.ShutdownDrainTimeout = def.ShutdownDrainTimeout
	}
	return l
}

// Metadata holds string key-value pairs carried in RPC request or response headers.
type Metadata map[string]string

// Reserved and canonical metadata keys.
const (
	MetaKeyCorrelationID     = "correlation-id"
	MetaKeyTraceParent       = "traceparent"
	MetaKeyIdempotencyKey    = "idempotency-key"
	MetaKeyAuthToken         = "authorization"
	MetaKeyCallerService     = "caller-service"
	MetaKeySignature         = "rpc-signature"
	MetaKeyTimestampMs       = "rpc-timestamp-ms"
	MetaKeyNonce             = "rpc-nonce"
	MetaKeyKeyID             = "rpc-key-id"
	MetaKeyDeprecated        = "rpc-deprecated"
	MetaKeyDeprecationNotice = "rpc-deprecation-notice"
	MetaKeyNegotiatedVersion = "rpc-negotiated-version"
	MetaKeyIdempotentReplay  = "rpc-idempotent-replayed"
)

func trimASCIIWhitespace(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	if s[0] > ' ' && s[n-1] > ' ' {
		return s
	}
	return strings.TrimSpace(s)
}

func lowerASCIIIfNeeded(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 0x80 {
			return strings.ToLower(s)
		}
	}
	return s
}

// NormalizeMetadataKey trims and lowercases a metadata key.
func NormalizeMetadataKey(k string) string {
	return lowerASCIIIfNeeded(trimASCIIWhitespace(k))
}

// IsValidMetadataKey reports whether k is a valid non-empty ASCII token ([a-zA-Z0-9_.-]).
func IsValidMetadataKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		ch := k[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if !isAlpha && !isDigit && ch != '-' && ch != '_' && ch != '.' {
			return false
		}
	}
	return true
}

// IsValidMetadataValue reports whether v is valid UTF-8 and contains no ASCII control characters
// (0x00..0x1F except horizontal tab 0x09, and 0x7F).
func IsValidMetadataValue(v string) bool {
	if !utf8.ValidString(v) {
		return false
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		if (ch < 0x20 && ch != '\t') || ch == 0x7f {
			return false
		}
	}
	return true
}

// ValidateMetadata validates metadata count, key syntax, value safety, and total byte size against lim.
func ValidateMetadata(md Metadata, lim Limits) error {
	lim = lim.normalized()
	if len(md) == 0 {
		return nil
	}
	if len(md) > lim.MaxMetadataEntries {
		return &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("metadata entry count %d exceeds limit %d", len(md), lim.MaxMetadataEntries),
			Cause:   ErrMessageTooLarge,
		}
	}

	type seenEntry struct {
		norm string
		raw  string
	}
	var stackSeen [8]seenEntry
	var seenSlice []seenEntry
	var seenMap map[string]string
	useSlice := len(md) <= len(stackSeen)
	if useSlice {
		seenSlice = stackSeen[:0]
	} else {
		seenMap = make(map[string]string, len(md))
	}

	totalBytes := 0
	for rawKey, val := range md {
		trimmedKey := trimASCIIWhitespace(rawKey)
		if !IsValidMetadataKey(trimmedKey) {
			return &RPCError{
				Code:    CodeInvalidArgument,
				Message: fmt.Sprintf("invalid metadata key %q", rawKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		normKey := lowerASCIIIfNeeded(trimmedKey)
		if useSlice {
			for i := range seenSlice {
				if seenSlice[i].norm == normKey && seenSlice[i].raw != rawKey {
					return &RPCError{
						Code:    CodeProtocolError,
						Message: fmt.Sprintf("duplicate case-insensitive metadata key %q and %q", seenSlice[i].raw, rawKey),
						Cause:   ErrDuplicateMetadataKey,
					}
				}
			}
			seenSlice = append(seenSlice, seenEntry{norm: normKey, raw: rawKey})
		} else {
			if prevKey, dup := seenMap[normKey]; dup && prevKey != rawKey {
				return &RPCError{
					Code:    CodeProtocolError,
					Message: fmt.Sprintf("duplicate case-insensitive metadata key %q and %q", prevKey, rawKey),
					Cause:   ErrDuplicateMetadataKey,
				}
			}
			seenMap[normKey] = rawKey
		}
		if len(normKey) > lim.MaxMetadataKeyBytes {
			return &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("metadata key %q length %d exceeds limit %d", normKey, len(normKey), lim.MaxMetadataKeyBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
		if len(val) > lim.MaxMetadataValueBytes {
			return &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("metadata value for %q length %d exceeds limit %d", normKey, len(val), lim.MaxMetadataValueBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
		if !IsValidMetadataValue(val) {
			return &RPCError{
				Code:    CodeInvalidArgument,
				Message: fmt.Sprintf("invalid UTF-8 or control characters in metadata value for %q", normKey),
				Cause:   ErrInvalidMetadata,
			}
		}
		totalBytes += 4 + len(normKey) + len(val)
		if totalBytes > lim.MaxHeaderBytes {
			return &RPCError{
				Code:    CodeMessageTooLarge,
				Message: fmt.Sprintf("total metadata size %d exceeds MaxHeaderBytes %d", totalBytes, lim.MaxHeaderBytes),
				Cause:   ErrMessageTooLarge,
			}
		}
	}
	return nil
}

// CloneMetadata returns a normalized copy of md.
func CloneMetadata(md Metadata) Metadata {
	if len(md) == 0 {
		return nil
	}
	out := make(Metadata, len(md))
	for k, v := range md {
		nk := NormalizeMetadataKey(k)
		if nk != "" {
			out[nk] = v
		}
	}
	return out
}

// IsSensitiveMetadataKey reports whether key matches credential, secret, or token patterns.
func IsSensitiveMetadataKey(key string) bool {
	k := NormalizeMetadataKey(key)
	switch k {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "api-key", "rpc-signature", "x-rpc-signature":
		return true
	}
	for _, sub := range []string{"secret", "password", "passwd", "token", "credential", "private-key", "private_key", "apikey", "api_key"} {
		if strings.Contains(k, sub) {
			return true
		}
	}
	return false
}

// RedactMetadata returns a copy of md with sensitive values replaced by "[REDACTED]".
func RedactMetadata(md Metadata) Metadata {
	if len(md) == 0 {
		return nil
	}
	out := make(Metadata, len(md))
	for k, v := range md {
		if IsSensitiveMetadataKey(k) {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// ComputeRemainingMicros computes the remaining execution budget from ctx (and optional overrideTimeout).
// It returns:
//   - timeoutMicros: remaining microseconds (> 0 when hasDeadline is true and not expired)
//   - hasDeadline: whether a deadline applies
//   - expired: whether the deadline has already elapsed
func ComputeRemainingMicros(ctx context.Context, overrideTimeout time.Duration, maxWireTimeout time.Duration) (timeoutMicros uint64, hasDeadline bool, expired bool) {
	now := time.Now()
	var effectiveDeadline time.Time
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if err == context.DeadlineExceeded {
				return 0, true, true
			}
		}
		if dl, ok := ctx.Deadline(); ok {
			effectiveDeadline = dl
			hasDeadline = true
		}
	}
	if overrideTimeout > 0 {
		cand := now.Add(overrideTimeout)
		if !hasDeadline || cand.Before(effectiveDeadline) {
			effectiveDeadline = cand
			hasDeadline = true
		}
	}
	if !hasDeadline {
		return 0, false, false
	}
	rem := effectiveDeadline.Sub(now)
	if rem <= 0 {
		return 0, true, true
	}
	if maxWireTimeout <= 0 {
		maxWireTimeout = 24 * time.Hour
	}
	if rem > maxWireTimeout {
		rem = maxWireTimeout
	}
	us := uint64(rem / time.Microsecond)
	if us == 0 {
		us = 1 // At least 1 microsecond if rem > 0
	}
	if us > MaxWireTimeoutMicros {
		us = MaxWireTimeoutMicros
	}
	return us, true, false
}

// ParseWireTimeoutMicros validates and converts a wire TimeoutMicros value into a time.Duration,
// subtracting elapsedSinceReceive and capping at serverMaxTimeout.
func ParseWireTimeoutMicros(timeoutMicros uint64, hasDeadlineFlag bool, elapsedSinceReceive time.Duration, serverMaxTimeout time.Duration) (remaining time.Duration, hasDeadline bool, expired bool, err error) {
	if !hasDeadlineFlag && timeoutMicros == 0 {
		if serverMaxTimeout > 0 {
			rem := serverMaxTimeout - elapsedSinceReceive
			if rem <= 0 {
				return 0, true, true, nil
			}
			return rem, true, false, nil
		}
		return 0, false, false, nil
	}
	if timeoutMicros == 0 {
		return 0, true, true, nil
	}
	if timeoutMicros > MaxWireTimeoutMicros {
		return 0, true, false, &RPCError{
			Code:    CodeProtocolError,
			Message: fmt.Sprintf("wire timeout %d us exceeds maximum %d us", timeoutMicros, MaxWireTimeoutMicros),
			Cause:   ErrProtocolError,
		}
	}
	wireDur := time.Duration(timeoutMicros) * time.Microsecond
	if serverMaxTimeout > 0 && wireDur > serverMaxTimeout {
		wireDur = serverMaxTimeout
	}
	rem := wireDur - elapsedSinceReceive
	if rem <= 0 {
		return 0, true, true, nil
	}
	return rem, true, false, nil
}

// CallInfo contains contextual metadata for an active server-side RPC invocation.
type CallInfo struct {
	Service           string
	Method            string
	RequestedVersion  string
	NegotiatedVersion string
	CallID            uint64
	CorrelationID     string
	TraceParent       string
	IdempotencyKey    string
	Idempotent        bool
	Transport         string // "frame", "http", or "inproc"
	PeerAddr          string
	CodecName         string
	VerifiedPeer      *VerifiedPeerIdentity
	Principal         *Principal
	RequestMetadata   Metadata

	respMu           sync.Mutex
	responseMetadata Metadata
}

// SetResponseMetadata sets a response metadata header to be transmitted back to the caller.
func (ci *CallInfo) SetResponseMetadata(key, value string) error {
	if ci == nil {
		return nil
	}
	nk := NormalizeMetadataKey(key)
	if !IsValidMetadataKey(nk) || !IsValidMetadataValue(value) {
		return ErrInvalidMetadata
	}
	ci.respMu.Lock()
	if ci.responseMetadata == nil {
		ci.responseMetadata = make(Metadata, 2)
	}
	ci.responseMetadata[nk] = value
	ci.respMu.Unlock()
	return nil
}

func (ci *CallInfo) takeResponseMetadata() Metadata {
	if ci == nil {
		return nil
	}
	ci.respMu.Lock()
	md := ci.responseMetadata
	ci.responseMetadata = nil
	ci.respMu.Unlock()
	return md
}

// ResponseMetadata returns a snapshot of the outgoing response metadata.
func (ci *CallInfo) ResponseMetadata() Metadata {
	if ci == nil {
		return nil
	}
	ci.respMu.Lock()
	defer ci.respMu.Unlock()
	return CloneMetadata(ci.responseMetadata)
}

type callInfoCtxKey struct{}

// WithCallInfo attaches CallInfo to ctx.
func WithCallInfo(ctx context.Context, info *CallInfo) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callInfoCtxKey{}, info)
}

// CallInfoFromContext extracts the active *CallInfo from ctx, if present.
func CallInfoFromContext(ctx context.Context) (*CallInfo, bool) {
	if ctx == nil {
		return nil, false
	}
	info, ok := ctx.Value(callInfoCtxKey{}).(*CallInfo)
	return info, ok && info != nil
}

// SetResponseHeader attaches a response metadata entry to the active CallInfo in ctx.
func SetResponseHeader(ctx context.Context, key, value string) error {
	if info, ok := CallInfoFromContext(ctx); ok {
		return info.SetResponseMetadata(key, value)
	}
	return nil
}
