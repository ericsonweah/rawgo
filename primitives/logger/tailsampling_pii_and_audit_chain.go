package logger

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/logger module.
const Version = "0.2.0"

// ErrAuditChainTampered indicates that a hash-chained audit log record failed HMAC-SHA256
// or monotonic sequence / prev_hash verification.
var ErrAuditChainTampered = errors.New("logger: tamper-evident audit chain verification failed")

// ============================================================================
// 1. Trace-Aware Adaptive Tail-Sampling Handler (TailSamplingHandler)
// ============================================================================

// TailSamplerConfig configures trace-aware adaptive tail sampling over slog.Handler.
type TailSamplerConfig struct {
	// BaseSampleBps is the deterministic trace sampling rate in basis points [0..10000]
	// for normal traces that never experience errors or high latency (e.g. 500 = 5%).
	BaseSampleBps int
	// SlowThreshold promotes an entire trace to 100% retention when any record carries
	// a duration attribute ("duration", "latency", "elapsed", "duration_ms") >= SlowThreshold.
	SlowThreshold time.Duration
	// MaxTrackedTraces bounds concurrent buffered traces in memory (defaults to 1024).
	MaxTrackedTraces int
	// MaxRecordsPerTrace bounds buffered records per undecided trace (defaults to 64).
	MaxRecordsPerTrace int
	// ErrorMinLevel sets the severity threshold that promotes an entire trace to 100% retention
	// (defaults to slog.LevelError).
	ErrorMinLevel slog.Level
}

type bufferedTraceRecord struct {
	rec         slog.Record
	boundAttrs  []slog.Attr
	boundGroups []string
}

type traceSampleBuffer struct {
	traceID  string
	promoted bool
	records  []bufferedTraceRecord
	seq      uint64
}

type tailSamplerCore struct {
	cfg  TailSamplerConfig
	next slog.Handler

	mu       sync.Mutex
	clockSeq uint64
	traces   map[string]*traceSampleBuffer

	emittedRecords  atomic.Uint64
	droppedRecords  atomic.Uint64
	promotedTraces  atomic.Uint64
	sampledOutTrace atomic.Uint64
}

// TailSamplingStats reports point-in-time counters for a TailSamplingHandler.
type TailSamplingStats struct {
	TrackedTraces    int    `json:"tracked_traces"`
	EmittedRecords   uint64 `json:"emitted_records"`
	DroppedRecords   uint64 `json:"dropped_records"`
	PromotedTraces   uint64 `json:"promoted_traces"`
	SampledOutTraces uint64 `json:"sampled_out_traces"`
}

// TailSamplingHandler wraps a downstream slog.Handler with trace-aware tail sampling:
// normal traces are buffered and sampled deterministically at BaseSampleBps on FlushTrace,
// while any trace encountering an error (Level >= ErrorMinLevel) or latency >= SlowThreshold
// flushes 100% of its buffered history AND streams all subsequent records immediately.
type TailSamplingHandler struct {
	core        *tailSamplerCore
	boundAttrs  []slog.Attr
	boundGroups []string
}

// NewTailSamplingHandler wraps next with trace-aware tail sampling.
func NewTailSamplingHandler(next slog.Handler, cfg TailSamplerConfig) *TailSamplingHandler {
	if cfg.BaseSampleBps < 0 {
		cfg.BaseSampleBps = 0
	}
	if cfg.BaseSampleBps > 10000 {
		cfg.BaseSampleBps = 10000
	}
	if cfg.MaxTrackedTraces <= 0 {
		cfg.MaxTrackedTraces = 1024
	}
	if cfg.MaxRecordsPerTrace <= 0 {
		cfg.MaxRecordsPerTrace = 64
	}
	if cfg.ErrorMinLevel == 0 {
		cfg.ErrorMinLevel = slog.LevelError
	}
	return &TailSamplingHandler{
		core: &tailSamplerCore{
			cfg:    cfg,
			next:   next,
			traces: make(map[string]*traceSampleBuffer, min(cfg.MaxTrackedTraces, 128)),
		},
	}
}

// Enabled delegates level filtering to the wrapped slog.Handler.
func (h *TailSamplingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if h == nil || h.core == nil || h.core.next == nil {
		return false
	}
	return h.core.next.Enabled(ctx, level)
}

func extractTraceAndSlowSignal(ctx context.Context, r slog.Record, bound []slog.Attr, slowThreshold time.Duration) (traceID string, isSlow bool, forceKeep bool) {
	checkAttr := func(a slog.Attr) {
		val := a.Value.Resolve()
		k := strings.ToLower(strings.TrimSpace(a.Key))
		switch k {
		case "trace_id", "traceid":
			if traceID == "" {
				traceID = strings.TrimSpace(val.String())
			}
		case "force_sample", "debug_trace":
			if val.Kind() == slog.KindBool && val.Bool() {
				forceKeep = true
			}
		case "duration", "latency", "elapsed":
			if slowThreshold > 0 && val.Kind() == slog.KindDuration && val.Duration() >= slowThreshold {
				isSlow = true
			}
		case "duration_ms", "latency_ms":
			if slowThreshold > 0 {
				switch val.Kind() {
				case slog.KindFloat64:
					if time.Duration(val.Float64()*float64(time.Millisecond)) >= slowThreshold {
						isSlow = true
					}
				case slog.KindInt64:
					if time.Duration(val.Int64())*time.Millisecond >= slowThreshold {
						isSlow = true
					}
				}
			}
		}
	}

	for _, a := range bound {
		checkAttr(a)
	}
	r.Attrs(func(a slog.Attr) bool {
		checkAttr(a)
		return true
	})
	if traceID == "" && ctx != nil {
		for _, ca := range DefaultContextExtractor(ctx) {
			checkAttr(ca)
		}
	}
	return traceID, isSlow, forceKeep
}

func tracePassesBaseRate(traceID string, bps int) bool {
	if bps >= 10000 {
		return true
	}
	if bps <= 0 {
		return false
	}
	h := uint64(14695981039346656037)
	for i := 0; i < len(traceID); i++ {
		h ^= uint64(traceID[i])
		h *= 1099511628211
	}
	return int(h%10000) < bps
}

func (c *tailSamplerCore) emitBufferedRecord(ctx context.Context, br bufferedTraceRecord) error {
	target := c.next
	for _, g := range br.boundGroups {
		target = target.WithGroup(g)
	}
	if len(br.boundAttrs) > 0 {
		target = target.WithAttrs(br.boundAttrs)
	}
	c.emittedRecords.Add(1)
	return target.Handle(ctx, br.rec)
}

// Handle buffers or promotes trace-correlated records according to TailSamplerConfig.
func (h *TailSamplingHandler) Handle(ctx context.Context, r slog.Record) error {
	if h == nil || h.core == nil || h.core.next == nil {
		return nil
	}
	c := h.core
	traceID, isSlow, forceKeep := extractTraceAndSlowSignal(ctx, r, h.boundAttrs, c.cfg.SlowThreshold)
	mustKeep := r.Level >= c.cfg.ErrorMinLevel || isSlow || forceKeep

	// Untraced logs bypass trace buffering: keep errors/slow, sample normal logs by BaseSampleBps
	if traceID == "" {
		if mustKeep || tracePassesBaseRate(r.Message, c.cfg.BaseSampleBps) {
			return c.emitBufferedRecord(ctx, bufferedTraceRecord{
				rec:         r.Clone(),
				boundAttrs:  h.boundAttrs,
				boundGroups: h.boundGroups,
			})
		}
		c.droppedRecords.Add(1)
		return nil
	}

	var toFlush []bufferedTraceRecord
	streamImmediately := false

	c.mu.Lock()
	tb, exists := c.traces[traceID]
	if !exists {
		if len(c.traces) >= c.cfg.MaxTrackedTraces {
			// Evict oldest undecided trace using deterministic base-rate decision
			var oldestKey string
			var oldest *traceSampleBuffer
			for k, cand := range c.traces {
				if oldest == nil || cand.seq < oldest.seq {
					oldestKey = k
					oldest = cand
				}
			}
			if oldest != nil {
				delete(c.traces, oldestKey)
				if oldest.promoted || tracePassesBaseRate(oldestKey, c.cfg.BaseSampleBps) {
					toFlush = append(toFlush, oldest.records...)
				} else {
					c.sampledOutTrace.Add(1)
					c.droppedRecords.Add(uint64(len(oldest.records)))
				}
			}
		}
		c.clockSeq++
		tb = &traceSampleBuffer{
			traceID: traceID,
			seq:     c.clockSeq,
		}
		c.traces[traceID] = tb
	}

	if tb.promoted {
		streamImmediately = true
	} else if mustKeep {
		tb.promoted = true
		c.promotedTraces.Add(1)
		toFlush = append(toFlush, tb.records...)
		tb.records = nil
		streamImmediately = true
	} else if len(tb.records) < c.cfg.MaxRecordsPerTrace {
		tb.records = append(tb.records, bufferedTraceRecord{
			rec:         r.Clone(),
			boundAttrs:  h.boundAttrs,
			boundGroups: h.boundGroups,
		})
	} else {
		c.droppedRecords.Add(1)
	}
	c.mu.Unlock()

	var firstErr error
	for _, br := range toFlush {
		if err := c.emitBufferedRecord(ctx, br); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if streamImmediately {
		if err := c.emitBufferedRecord(ctx, bufferedTraceRecord{
			rec:         r.Clone(),
			boundAttrs:  h.boundAttrs,
			boundGroups: h.boundGroups,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// WithAttrs returns a derived TailSamplingHandler binding attrs.
func (h *TailSamplingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cp := make([]slog.Attr, len(h.boundAttrs)+len(attrs))
	copy(cp, h.boundAttrs)
	copy(cp[len(h.boundAttrs):], attrs)
	return &TailSamplingHandler{
		core:        h.core,
		boundAttrs:  cp,
		boundGroups: h.boundGroups,
	}
}

// WithGroup returns a derived TailSamplingHandler binding group name.
func (h *TailSamplingHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cp := make([]string, len(h.boundGroups)+1)
	copy(cp, h.boundGroups)
	cp[len(h.boundGroups)] = name
	return &TailSamplingHandler{
		core:        h.core,
		boundAttrs:  h.boundAttrs,
		boundGroups: cp,
	}
}

// CompleteTrace finalizes traceID: if promoted or selected by BaseSampleBps, all buffered
// records are flushed in order; otherwise buffered records are discarded without I/O.
func (h *TailSamplingHandler) CompleteTrace(ctx context.Context, traceID string) error {
	if h == nil || h.core == nil {
		return nil
	}
	c := h.core
	c.mu.Lock()
	tb, exists := c.traces[traceID]
	if exists {
		delete(c.traces, traceID)
	}
	c.mu.Unlock()
	if !exists {
		return nil
	}
	if tb.promoted || tracePassesBaseRate(traceID, c.cfg.BaseSampleBps) {
		var firstErr error
		for _, br := range tb.records {
			if err := c.emitBufferedRecord(ctx, br); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
	c.sampledOutTrace.Add(1)
	c.droppedRecords.Add(uint64(len(tb.records)))
	return nil
}

// Stats returns point-in-time counters from the TailSamplingHandler.
func (h *TailSamplingHandler) Stats() TailSamplingStats {
	h.core.mu.Lock()
	tracked := len(h.core.traces)
	h.core.mu.Unlock()
	return TailSamplingStats{
		TrackedTraces:    tracked,
		EmittedRecords:   h.core.emittedRecords.Load(),
		DroppedRecords:   h.core.droppedRecords.Load(),
		PromotedTraces:   h.core.promotedTraces.Load(),
		SampledOutTraces: h.core.sampledOutTrace.Load(),
	}
}

// ============================================================================
// 2. Linear-Time Zero-Regex Structural PII & Secret Token Scanner
// ============================================================================

// PIIRedactorConfig configures linear-time O(n) PII and token scrubbing.
type PIIRedactorConfig struct {
	// PreserveCardLast4 masks Luhn-valid PANs as "****-****-****-1234" instead of "[REDACTED_PAN]".
	PreserveCardLast4 bool
	// PreserveEmailDomain masks "alice@example.com" as "a***@example.com" instead of "[REDACTED_EMAIL]".
	PreserveEmailDomain bool
}

// StructuralPIIRedactor scrubs JWTs, API/Bearer tokens, Luhn-verified payment cards,
// and email addresses in linear O(n) time without regular-expression backtracking.
type StructuralPIIRedactor struct {
	cfg PIIRedactorConfig
}

// NewStructuralPIIRedactor creates a zero-regex StructuralPIIRedactor.
func NewStructuralPIIRedactor(cfg PIIRedactorConfig) *StructuralPIIRedactor {
	return &StructuralPIIRedactor{cfg: cfg}
}

func isBase64URLChar(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-' || b == '_'
}

func isTokenBodyChar(b byte) bool {
	return isBase64URLChar(b) || b == '.' || b == '/' || b == '+' || b == '='
}

func looksLikeCompactJWT(tok string) bool {
	if !strings.HasPrefix(tok, "eyJ") || len(tok) < 20 {
		return false
	}
	dots := 0
	segLen := 0
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c == '.' {
			if segLen == 0 {
				return false
			}
			dots++
			segLen = 0
			continue
		}
		if !isBase64URLChar(c) {
			return false
		}
		segLen++
	}
	return dots == 2 && segLen >= 4
}

func hasSecretTokenPrefix(tok string) bool {
	prefixes := []string{"sk_live_", "rk_live_", "sk_test_", "ghp_", "ghs_", "github_pat_", "xoxb-", "xoxp-", "ak_live_"}
	for _, p := range prefixes {
		if strings.HasPrefix(tok, p) && len(tok) >= len(p)+8 {
			return true
		}
	}
	return false
}

func isValidLuhnDigits(digits []byte) bool {
	n := len(digits)
	if n < 13 || n > 19 {
		return false
	}
	sum := 0
	alt := false
	allZero := true
	for i := n - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if d != 0 {
			allZero = false
		}
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return !allZero && sum%10 == 0
}

// RedactString scans s in O(n) time and redacts embedded JWTs, secret tokens,
// Bearer credentials, Luhn-valid payment cards, and email addresses.
// Clean strings with zero matches return s directly with 0 heap allocations.
func (sr *StructuralPIIRedactor) RedactString(s string) string {
	if s == "" {
		return ""
	}
	var out strings.Builder
	dirty := false
	copied := 0
	ensureDirty := func(upTo int) {
		if !dirty {
			dirty = true
			out.Grow(len(s) + 16)
		}
		if upTo > copied {
			out.WriteString(s[copied:upTo])
		}
	}

	n := len(s)
	i := 0
	for i < n {
		// 1. Check "Bearer <token>"
		if i+7 < n && (s[i] == 'B' || s[i] == 'b') && strings.EqualFold(s[i:i+7], "bearer ") {
			j := i + 7
			for j < n && s[j] == ' ' {
				j++
			}
			startTok := j
			for j < n && isTokenBodyChar(s[j]) {
				j++
			}
			if j-startTok >= 8 {
				ensureDirty(i)
				out.WriteString("Bearer [REDACTED_TOKEN]")
				i = j
				copied = j
				continue
			}
		}

		// 2. Candidate PAN sequence starting with digit
		if s[i] >= '0' && s[i] <= '9' && (i == 0 || s[i-1] < '0' || s[i-1] > '9') {
			var digits [20]byte
			dCount := 0
			j := i
			lastDigitEnd := i
			for j < n && dCount < 20 {
				c := s[j]
				if c >= '0' && c <= '9' {
					digits[dCount] = c
					dCount++
					j++
					lastDigitEnd = j
				} else if c == '-' || c == ' ' {
					j++
				} else {
					break
				}
			}
			nextIsDigit := lastDigitEnd < n && s[lastDigitEnd] >= '0' && s[lastDigitEnd] <= '9'
			if !nextIsDigit && dCount >= 13 && dCount <= 19 && isValidLuhnDigits(digits[:dCount]) {
				ensureDirty(i)
				if sr.cfg.PreserveCardLast4 {
					out.WriteString("****-****-****-")
					out.Write(digits[dCount-4 : dCount])
				} else {
					out.WriteString("[REDACTED_PAN]")
				}
				i = lastDigitEnd
				copied = lastDigitEnd
				continue
			}
		}

		// 3. Token / JWT / Email word scan
		if isBase64URLChar(s[i]) {
			j := i
			atIdx := -1
			for j < n {
				c := s[j]
				if isBase64URLChar(c) || c == '.' || c == '+' {
					j++
				} else if c == '@' && atIdx == -1 && j > i {
					atIdx = j
					j++
				} else {
					break
				}
			}
			end := j
			for end > i && s[end-1] == '.' {
				end--
			}
			word := s[i:end]
			if atIdx > i && atIdx < end-3 {
				domain := s[atIdx+1 : end]
				if strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") {
					ensureDirty(i)
					if sr.cfg.PreserveEmailDomain {
						out.WriteByte(s[i])
						out.WriteString("***@")
						out.WriteString(domain)
					} else {
						out.WriteString("[REDACTED_EMAIL]")
					}
					i = end
					copied = end
					continue
				}
			}
			if looksLikeCompactJWT(word) {
				ensureDirty(i)
				out.WriteString("[REDACTED_JWT]")
				i = end
				copied = end
				continue
			}
			if hasSecretTokenPrefix(word) {
				ensureDirty(i)
				out.WriteString("[REDACTED_TOKEN]")
				i = end
				copied = end
				continue
			}
			i = j
			continue
		}

		i++
	}
	if !dirty {
		return s
	}
	if copied < n {
		out.WriteString(s[copied:n])
	}
	return out.String()
}

// RedactFields recursively clones and scrubs string values inside nested map[string]any / []any structures.
func (sr *StructuralPIIRedactor) RedactFields(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = sr.redactAny(v)
	}
	return out
}

func (sr *StructuralPIIRedactor) redactAny(v any) any {
	switch tv := v.(type) {
	case string:
		return sr.RedactString(tv)
	case map[string]any:
		return sr.RedactFields(tv)
	case []any:
		cp := make([]any, len(tv))
		for i, elem := range tv {
			cp[i] = sr.redactAny(elem)
		}
		return cp
	case []string:
		cp := make([]string, len(tv))
		for i, elem := range tv {
			cp[i] = sr.RedactString(elem)
		}
		return cp
	default:
		return v
	}
}

// ============================================================================
// 3. HMAC-SHA256 Hash-Chained Tamper-Evident Audit Log (TamperEvidentAuditLog)
// ============================================================================

// AuditChainEnvelope is a single NDJSON line written by TamperEvidentAuditLog.
type AuditChainEnvelope struct {
	Seq       uint64          `json:"seq"`
	Timestamp string          `json:"ts"`
	PrevHash  string          `json:"prev_hash"`
	EntryHash string          `json:"entry_hash"`
	Record    json.RawMessage `json:"record"`
}

// TamperEvidentAuditLog wraps an io.Writer and chains every written JSON log line
// with a monotonic sequence number and HMAC-SHA256(key, seq || ts || prev_hash || record).
type TamperEvidentAuditLog struct {
	mu       sync.Mutex
	dst      io.Writer
	key      []byte
	seq      uint64
	prevHash string
	nowFn    func() time.Time
}

// NewTamperEvidentAuditLog creates a hash-chained audit writer keyed by hmacKey (>= 16 bytes).
func NewTamperEvidentAuditLog(dst io.Writer, hmacKey []byte) (*TamperEvidentAuditLog, error) {
	if dst == nil {
		return nil, errors.New("logger: nil audit destination writer")
	}
	if len(hmacKey) < 16 {
		return nil, errors.New("logger: audit HMAC key must be at least 16 bytes")
	}
	keyCopy := make([]byte, len(hmacKey))
	copy(keyCopy, hmacKey)
	genesis := sha256.Sum256([]byte("rawgo.logger.audit.genesis.v1"))
	return &TamperEvidentAuditLog{
		dst:      dst,
		key:      keyCopy,
		prevHash: hex.EncodeToString(genesis[:]),
		nowFn:    func() time.Time { return time.Now().UTC() },
	}, nil
}

func computeAuditEntryHMAC(key []byte, seq uint64, ts, prevHash string, canonicalRecord []byte) string {
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%d|%s|%s|", seq, ts, prevHash)
	_, _ = mac.Write(canonicalRecord)
	return hex.EncodeToString(mac.Sum(nil))
}

// Write implements io.Writer so TamperEvidentAuditLog can be passed directly as Config.Writer
// on a JSON Logger. Each newline-delimited JSON record is wrapped in an authenticated AuditChainEnvelope.
func (a *TamperEvidentAuditLog) Write(p []byte) (int, error) {
	trimmed := bytes.TrimSpace(p)
	if len(trimmed) == 0 {
		return len(p), nil
	}
	var compact bytes.Buffer
	if json.Valid(trimmed) {
		_ = json.Compact(&compact, trimmed)
	} else {
		quoted, _ := json.Marshal(string(trimmed))
		compact.Write(quoted)
	}
	recBytes := compact.Bytes()

	a.mu.Lock()
	defer a.mu.Unlock()

	nextSeq := a.seq + 1
	ts := a.nowFn().UTC().Format(time.RFC3339Nano)
	entryHash := computeAuditEntryHMAC(a.key, nextSeq, ts, a.prevHash, recBytes)

	env := AuditChainEnvelope{
		Seq:       nextSeq,
		Timestamp: ts,
		PrevHash:  a.prevHash,
		EntryHash: entryHash,
		Record:    json.RawMessage(recBytes),
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return 0, err
	}
	encoded = append(encoded, '\n')
	if _, err := a.dst.Write(encoded); err != nil {
		return 0, err
	}
	a.seq = nextSeq
	a.prevHash = entryHash
	return len(p), nil
}

// VerifyAuditLogChain verifies the entire NDJSON stream in r against hmacKey, detecting
// line modification, line deletion, truncation gaps, or reordering.
func VerifyAuditLogChain(r io.Reader, hmacKey []byte) (int, error) {
	if len(hmacKey) < 16 {
		return 0, fmt.Errorf("%w: invalid HMAC key length", ErrAuditChainTampered)
	}
	genesis := sha256.Sum256([]byte("rawgo.logger.audit.genesis.v1"))
	expectedPrev := hex.EncodeToString(genesis[:])
	var expectedSeq uint64 = 1
	count := 0

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var env AuditChainEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			return count, fmt.Errorf("%w: malformed JSON envelope at line %d: %v", ErrAuditChainTampered, count+1, err)
		}
		if env.Seq != expectedSeq {
			return count, fmt.Errorf("%w: sequence gap or reorder (got seq=%d, want %d)", ErrAuditChainTampered, env.Seq, expectedSeq)
		}
		if env.PrevHash != expectedPrev {
			return count, fmt.Errorf("%w: prev_hash mismatch at seq %d", ErrAuditChainTampered, env.Seq)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, env.Record); err != nil {
			return count, fmt.Errorf("%w: invalid embedded record JSON at seq %d", ErrAuditChainTampered, env.Seq)
		}
		wantHash := computeAuditEntryHMAC(hmacKey, env.Seq, env.Timestamp, env.PrevHash, compact.Bytes())
		if !hmac.Equal([]byte(env.EntryHash), []byte(wantHash)) {
			return count, fmt.Errorf("%w: HMAC mismatch at seq %d", ErrAuditChainTampered, env.Seq)
		}
		expectedPrev = env.EntryHash
		expectedSeq++
		count++
	}
	if err := sc.Err(); err != nil {
		return count, err
	}
	return count, nil
}
