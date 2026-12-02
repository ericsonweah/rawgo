package rawhttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// HeaderIdempotencyKey is the canonical IETF HTTP API Idempotency-Key request header.
	HeaderIdempotencyKey = "Idempotency-Key"
	// HeaderIdempotentReplayed indicates that the HTTP response was replayed from an idempotency store.
	HeaderIdempotentReplayed = "Idempotent-Replayed"
)

var (
	// ErrIdempotencyKeyMissing is returned when RequireKey is enabled and Idempotency-Key is absent.
	ErrIdempotencyKeyMissing = errors.New("rawhttp: missing required Idempotency-Key header")
	// ErrIdempotencyPayloadMismatch is returned when an Idempotency-Key is reused with a different request payload.
	ErrIdempotencyPayloadMismatch = errors.New("rawhttp: Idempotency-Key reused with different request parameters")
	// ErrIdempotencyInFlight is returned when a concurrent request with the same Idempotency-Key is still executing.
	ErrIdempotencyInFlight = errors.New("rawhttp: request with this Idempotency-Key is currently in flight")
)

// IdempotencyRecord represents a completed deterministic HTTP response bound to an Idempotency-Key.
type IdempotencyRecord struct {
	Scope       string              `json:"scope"`
	Key         string              `json:"key"`
	Fingerprint string              `json:"fingerprint"`
	Status      int                 `json:"status"`
	Headers     map[string][]string `json:"headers,omitempty"`
	Body        []byte              `json:"body,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
	ExpiresAt   time.Time           `json:"expires_at"`
}

// IdempotencyStore coordinates in-flight execution locks and completed response persistence.
type IdempotencyStore interface {
	TryBegin(ctx context.Context, scope, key, fingerprint string, now time.Time, ttl time.Duration) (existing *IdempotencyRecord, inFlight bool, waitCh <-chan struct{}, err error)
	Complete(ctx context.Context, scope, key string, rec IdempotencyRecord) error
	Abort(ctx context.Context, scope, key string) error
}

type idemEntry struct {
	fingerprint string
	inFlight    bool
	waitCh      chan struct{}
	record      *IdempotencyRecord
	expiresAt   time.Time
}

type idemShard struct {
	mu      sync.Mutex
	entries map[string]*idemEntry
}

// MemoryIdempotencyStore is a bounded, 16-way sharded in-memory IdempotencyStore with TTL expiration.
type MemoryIdempotencyStore struct {
	shards        [16]idemShard
	maxPerShard   int
}

// NewMemoryIdempotencyStore constructs a sharded MemoryIdempotencyStore capped at maxEntries total records.
func NewMemoryIdempotencyStore(maxEntries int) *MemoryIdempotencyStore {
	if maxEntries <= 0 {
		maxEntries = 16384
	}
	perShard := (maxEntries + 15) / 16
	if perShard < 16 {
		perShard = 16
	}
	s := &MemoryIdempotencyStore{maxPerShard: perShard}
	for i := range s.shards {
		s.shards[i].entries = make(map[string]*idemEntry)
	}
	return s
}

func (s *MemoryIdempotencyStore) shardFor(composite string) *idemShard {
	var h uint32 = 2166136261
	for i := 0; i < len(composite); i++ {
		h ^= uint32(composite[i])
		h *= 16777619
	}
	return &s.shards[h&15]
}

// TryBegin atomically claims execution ownership for (scope, key) or returns an existing/in-flight state.
func (s *MemoryIdempotencyStore) TryBegin(_ context.Context, scope, key, fingerprint string, now time.Time, ttl time.Duration) (*IdempotencyRecord, bool, <-chan struct{}, error) {
	composite := scope + "\x00" + key
	sh := s.shardFor(composite)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if existing, ok := sh.entries[composite]; ok {
		if !existing.inFlight && !existing.expiresAt.IsZero() && !now.Before(existing.expiresAt) {
			delete(sh.entries, composite)
		} else {
			if existing.fingerprint != fingerprint {
				return nil, false, nil, ErrIdempotencyPayloadMismatch
			}
			if existing.inFlight {
				return nil, true, existing.waitCh, nil
			}
			cp := cloneIdempotencyRecord(*existing.record)
			return &cp, false, nil, nil
		}
	}

	if len(sh.entries) >= s.maxPerShard {
		evictExpiredOrOldestLocked(sh.entries, now)
	}

	ch := make(chan struct{})
	sh.entries[composite] = &idemEntry{
		fingerprint: fingerprint,
		inFlight:    true,
		waitCh:      ch,
		expiresAt:   now.Add(ttl),
	}
	return nil, false, nil, nil
}

// Complete stores the deterministic response for (scope, key) and wakes any waiting callers.
func (s *MemoryIdempotencyStore) Complete(_ context.Context, scope, key string, rec IdempotencyRecord) error {
	composite := scope + "\x00" + key
	sh := s.shardFor(composite)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	cp := cloneIdempotencyRecord(rec)
	if entry, ok := sh.entries[composite]; ok {
		waitCh := entry.waitCh
		entry.inFlight = false
		entry.record = &cp
		entry.expiresAt = cp.ExpiresAt
		entry.waitCh = nil
		if waitCh != nil {
			close(waitCh)
		}
		return nil
	}

	sh.entries[composite] = &idemEntry{
		fingerprint: cp.Fingerprint,
		inFlight:    false,
		record:      &cp,
		expiresAt:   cp.ExpiresAt,
	}
	return nil
}

// Abort releases an in-flight claim without caching a response so transient 5xx/canceled calls can retry.
func (s *MemoryIdempotencyStore) Abort(_ context.Context, scope, key string) error {
	composite := scope + "\x00" + key
	sh := s.shardFor(composite)
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if entry, ok := sh.entries[composite]; ok && entry.inFlight {
		waitCh := entry.waitCh
		delete(sh.entries, composite)
		if waitCh != nil {
			close(waitCh)
		}
	}
	return nil
}

func evictExpiredOrOldestLocked(m map[string]*idemEntry, now time.Time) {
	var oldestKey string
	var oldestExp time.Time
	for k, v := range m {
		if v.inFlight {
			continue
		}
		if !v.expiresAt.IsZero() && !now.Before(v.expiresAt) {
			delete(m, k)
			return
		}
		if oldestKey == "" || v.expiresAt.Before(oldestExp) {
			oldestKey = k
			oldestExp = v.expiresAt
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}

func cloneIdempotencyRecord(r IdempotencyRecord) IdempotencyRecord {
	out := r
	if r.Body != nil {
		out.Body = bytes.Clone(r.Body)
	}
	if r.Headers != nil {
		out.Headers = make(map[string][]string, len(r.Headers))
		for k, vals := range r.Headers {
			out.Headers[k] = slices.Clone(vals)
		}
	}
	return out
}

// --- Crash-Safe CRC32-Framed WAL Idempotency Store ---

var walIdemMagic = [4]byte{'R', 'I', 'D', '1'}

// WALIdempotencyConfig configures durable crash-safe WAL persistence for Idempotency-Key records.
type WALIdempotencyConfig struct {
	MaxEntries     int
	SyncEveryWrite bool
}

// WALIdempotencyStore persists completed idempotency records in an append-only CRC32-IEEE framed WAL
// with automatic torn-tail truncation on startup recovery.
type WALIdempotencyStore struct {
	mem        *MemoryIdempotencyStore
	mu         sync.Mutex
	file       *os.File
	syncWrites bool
	recovered  int
	truncated  int64
}

// OpenWALIdempotencyStore opens or creates a durable WAL-backed IdempotencyStore at path,
// replaying valid non-expired records and truncating any torn trailing frame.
func OpenWALIdempotencyStore(path string, cfg WALIdempotencyConfig) (*WALIdempotencyStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("rawhttp: empty WAL idempotency path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("rawhttp: mkdir WAL dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("rawhttp: open WAL file: %w", err)
	}

	store := &WALIdempotencyStore{
		mem:        NewMemoryIdempotencyStore(cfg.MaxEntries),
		file:       f,
		syncWrites: cfg.SyncEveryWrite,
	}
	if err := store.replayAndRepairTail(time.Now().UTC()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return store, nil
}

// RecoveryStats returns the number of valid records replayed and torn tail bytes truncated on open.
func (w *WALIdempotencyStore) RecoveryStats() (replayedRecords int, truncatedBytes int64) {
	return w.recovered, w.truncated
}

func (w *WALIdempotencyStore) replayAndRepairTail(now time.Time) error {
	info, err := w.file.Stat()
	if err != nil {
		return err
	}
	totalSize := info.Size()
	var validOffset int64
	var header [12]byte

	for validOffset < totalSize {
		if _, err := w.file.ReadAt(header[:], validOffset); err != nil {
			// Torn 12-byte frame header at tail -> truncate cleanly to validOffset
			break
		}
		if !bytes.Equal(header[0:4], walIdemMagic[:]) {
			break
		}
		expectedCRC := binary.LittleEndian.Uint32(header[4:8])
		payloadLen := binary.LittleEndian.Uint32(header[8:12])
		if payloadLen == 0 || payloadLen > 16<<20 || validOffset+12+int64(payloadLen) > totalSize {
			break
		}
		payload := make([]byte, payloadLen)
		if _, err := w.file.ReadAt(payload, validOffset+12); err != nil {
			break
		}
		if crc32.ChecksumIEEE(payload) != expectedCRC {
			break
		}
		var rec IdempotencyRecord
		if err := json.Unmarshal(payload, &rec); err != nil {
			break
		}
		validOffset += 12 + int64(payloadLen)
		if rec.ExpiresAt.IsZero() || now.Before(rec.ExpiresAt) {
			_ = w.mem.Complete(context.Background(), rec.Scope, rec.Key, rec)
			w.recovered++
		}
	}

	if validOffset < totalSize {
		if err := w.file.Truncate(validOffset); err != nil {
			return fmt.Errorf("rawhttp: truncate torn WAL tail: %w", err)
		}
		if err := w.file.Sync(); err != nil {
			return err
		}
		w.truncated = totalSize - validOffset
	}
	_, err = w.file.Seek(validOffset, io.SeekStart)
	return err
}

func (w *WALIdempotencyStore) TryBegin(ctx context.Context, scope, key, fingerprint string, now time.Time, ttl time.Duration) (*IdempotencyRecord, bool, <-chan struct{}, error) {
	return w.mem.TryBegin(ctx, scope, key, fingerprint, now, ttl)
}

func (w *WALIdempotencyStore) Complete(ctx context.Context, scope, key string, rec IdempotencyRecord) error {
	payload, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	var frameHdr [12]byte
	copy(frameHdr[0:4], walIdemMagic[:])
	binary.LittleEndian.PutUint32(frameHdr[4:8], crc32.ChecksumIEEE(payload))
	binary.LittleEndian.PutUint32(frameHdr[8:12], uint32(len(payload)))

	w.mu.Lock()
	if w.file != nil {
		if _, err := w.file.Write(frameHdr[:]); err != nil {
			w.mu.Unlock()
			return err
		}
		if _, err := w.file.Write(payload); err != nil {
			w.mu.Unlock()
			return err
		}
		if w.syncWrites {
			if err := w.file.Sync(); err != nil {
				w.mu.Unlock()
				return err
			}
		}
	}
	w.mu.Unlock()

	return w.mem.Complete(ctx, scope, key, rec)
}

func (w *WALIdempotencyStore) Abort(ctx context.Context, scope, key string) error {
	return w.mem.Abort(ctx, scope, key)
}

// Close flushes and closes the underlying WAL file handle.
func (w *WALIdempotencyStore) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	_ = w.file.Sync()
	err := w.file.Close()
	w.file = nil
	return err
}

// --- HTTP Idempotency-Key Middleware (IETF draft-ietf-httpapi-idempotency-key-header) ---

// IdempotencyConfig configures HTTP Idempotency-Key deduplication and singleflight behavior.
type IdempotencyConfig struct {
	Store               IdempotencyStore
	TTL                 time.Duration
	RequireKey          bool
	Methods             []string
	MaxBodyBytes        int64
	MaxResponseBytes    int
	WaitInFlightTimeout time.Duration // 0 returns 409 Conflict immediately; >0 awaits in-flight completion.
	ScopeFunc           func(*http.Request) string
	NowFunc             func() time.Time
}

// IdempotencyMiddleware enforces IETF Idempotency-Key semantics across state-mutating HTTP requests.
func IdempotencyMiddleware(cfg IdempotencyConfig) Middleware {
	store := cfg.Store
	if store == nil {
		store = NewMemoryIdempotencyStore(16384)
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxJSONBytes
	}
	maxResp := cfg.MaxResponseBytes
	if maxResp <= 0 {
		maxResp = 2 << 20 // 2 MiB
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	methodSet := make(map[string]bool)
	if len(cfg.Methods) == 0 {
		methodSet[http.MethodPost] = true
		methodSet[http.MethodPatch] = true
	} else {
		for _, m := range cfg.Methods {
			methodSet[strings.ToUpper(strings.TrimSpace(m))] = true
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !methodSet[r.Method] {
				next.ServeHTTP(w, r)
				return
			}

			key := strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey))
			if key == "" {
				if cfg.RequireKey {
					_ = WriteProblem(w, r, ProblemDetails{
						Status: http.StatusBadRequest,
						Title:  "Idempotency-Key Missing",
						Code:   "idempotency_key_missing",
						Detail: "This endpoint requires a non-empty Idempotency-Key request header.",
					})
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if !isValidIdempotencyKey(key) {
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusBadRequest,
					Title:  "Invalid Idempotency-Key",
					Code:   "idempotency_key_invalid",
					Detail: "Idempotency-Key must be 1..255 printable ASCII characters.",
				})
				return
			}

			// Bound and hash the request body so payload-mismatch attacks are caught deterministically.
			bodyBytes, err := readBoundedBodyAndRestore(w, r, maxBody)
			if err != nil {
				_ = WriteError(w, r, err)
				return
			}
			fp := computeIdempotencyFingerprint(r.Method, r.URL.RequestURI(), bodyBytes)

			scope := ""
			if cfg.ScopeFunc != nil {
				scope = cfg.ScopeFunc(r)
			} else {
				scope = r.Host
			}

			now := nowFn()
			existing, inFlight, waitCh, err := store.TryBegin(r.Context(), scope, key, fp, now, ttl)
			if errors.Is(err, ErrIdempotencyPayloadMismatch) {
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusUnprocessableEntity,
					Title:  "Idempotency-Key Payload Mismatch",
					Code:   "idempotency_payload_mismatch",
					Detail: "Idempotency-Key was already used with a different request method, URI, or payload.",
				})
				return
			}
			if err != nil {
				_ = WriteError(w, r, err)
				return
			}

			// Optional bounded singleflight coalescing when another identical request is in flight
			if inFlight && cfg.WaitInFlightTimeout > 0 && waitCh != nil {
				timer := time.NewTimer(cfg.WaitInFlightTimeout)
				select {
				case <-waitCh:
					timer.Stop()
					existing, inFlight, _, err = store.TryBegin(r.Context(), scope, key, fp, nowFn(), ttl)
					if err != nil {
						_ = WriteError(w, r, err)
						return
					}
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					return
				}
			}

			if inFlight {
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusConflict,
					Title:  "Conflict",
					Code:   "idempotency_in_flight",
					Detail: "A concurrent request with the same Idempotency-Key is currently being processed.",
				})
				return
			}

			if existing != nil {
				writeReplayedIdempotencyRecord(w, *existing)
				return
			}

			// We own the in-flight slot; ensure Abort runs if handler panics or returns >=500.
			completed := false
			defer func() {
				if !completed {
					_ = store.Abort(context.Background(), scope, key)
				}
			}()

			capWriter := newIdempotencyCaptureWriter(w, maxResp)
			next.ServeHTTP(capWriter, r)

			status := capWriter.status
			if status == 0 {
				status = http.StatusOK
			}

			// Never cache 5xx transient server errors or oversized streaming responses
			if status >= 500 || capWriter.overflow || r.Context().Err() != nil {
				return
			}

			rec := IdempotencyRecord{
				Scope:       scope,
				Key:         key,
				Fingerprint: fp,
				Status:      status,
				Headers:     extractSafeReplayHeaders(w.Header()),
				Body:        capWriter.buf.Bytes(),
				CreatedAt:   now,
				ExpiresAt:   now.Add(ttl),
			}
			if err := store.Complete(r.Context(), scope, key, rec); err == nil {
				completed = true
			}
		})
	}
}

func isValidIdempotencyKey(k string) bool {
	if len(k) == 0 || len(k) > 255 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

func readBoundedBodyAndRestore(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, error) {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	data, err := io.ReadAll(limited)
	_ = r.Body.Close()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, ErrBodyTooLarge
		}
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return data, nil
}

func computeIdempotencyFingerprint(method, uri string, body []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, method)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, uri)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(body)
	var sum [32]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

func extractSafeReplayHeaders(h http.Header) map[string][]string {
	out := make(map[string][]string, len(h))
	for k, vals := range h {
		canon := http.CanonicalHeaderKey(k)
		switch canon {
		case "Set-Cookie", "Date", "Connection", "Keep-Alive", "Transfer-Encoding":
			continue
		}
		out[canon] = slices.Clone(vals)
	}
	return out
}

func writeReplayedIdempotencyRecord(w http.ResponseWriter, rec IdempotencyRecord) {
	for k, vals := range rec.Headers {
		w.Header()[k] = slices.Clone(vals)
	}
	w.Header().Set(HeaderIdempotentReplayed, "true")
	w.WriteHeader(rec.Status)
	if len(rec.Body) > 0 {
		_, _ = w.Write(rec.Body)
	}
}

type idempotencyCaptureWriter struct {
	http.ResponseWriter
	status    int
	committed bool
	maxBytes  int
	overflow  bool
	buf       bytes.Buffer
}

func newIdempotencyCaptureWriter(w http.ResponseWriter, maxBytes int) *idempotencyCaptureWriter {
	return &idempotencyCaptureWriter{
		ResponseWriter: w,
		maxBytes:       maxBytes,
	}
}

func (c *idempotencyCaptureWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

func (c *idempotencyCaptureWriter) WriteHeader(code int) {
	if !c.committed {
		c.status = code
		c.committed = true
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *idempotencyCaptureWriter) Write(p []byte) (int, error) {
	if !c.committed {
		c.status = http.StatusOK
		c.committed = true
	}
	if !c.overflow {
		if c.buf.Len()+len(p) <= c.maxBytes {
			_, _ = c.buf.Write(p)
		} else {
			c.overflow = true
			c.buf.Reset()
		}
	}
	return c.ResponseWriter.Write(p)
}
