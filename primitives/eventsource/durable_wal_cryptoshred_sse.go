package eventsource

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// CryptoShreddedMask replaces encrypted PII field values once a subject's DEK has been destroyed.
	CryptoShreddedMask = "[CRYPTO_SHREDDED]"
)

var (
	// ErrHashChainCorrupted indicates the tamper-evident SHA-256 event hash chain failed verification.
	ErrHashChainCorrupted = errors.New("eventsource: SHA-256 event hash chain verification failed")

	walFrameMagic = [4]byte{'R', 'E', 'S', 'W'}
)

// --- 1. Tamper-Evident SHA-256 Hash Chain & Crash-Safe CRC32 WAL Persistence ---

func computeDomainEventHash(ev DomainEvent) string {
	// encoding/json sorts map[string]any keys deterministically in Go's standard library.
	payloadBytes, _ := json.Marshal(ev.Payload)
	h := sha256.New()
	fmt.Fprintf(h, "%d|%s|%d|%s|%d|%s|%d|",
		ev.GlobalSeq, ev.StreamID, ev.Version, ev.EventType, ev.SchemaVersion, ev.SubjectID, ev.Timestamp.UTC().UnixNano())
	_, _ = h.Write(payloadBytes)
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(ev.PrevHash))
	return hex.EncodeToString(h.Sum(nil))
}

// HashChainVerification summarizes cryptographic verification of the immutable global event log.
type HashChainVerification struct {
	VerifiedEvents int64  `json:"verified_events"`
	HeadSeq        int64  `json:"head_seq"`
	HeadHash       string `json:"head_hash"`
	Intact         bool   `json:"intact"`
}

// VerifyHashChain recomputes every SHA-256 link from GlobalSeq 1..N to detect any bitrot,
// deletion, reordering, or unauthorized payload mutation.
func (s *SnapshotEventStore) VerifyHashChain() (*HashChainVerification, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var prev string
	for i, ev := range s.globalLog {
		expectedSeq := int64(i + 1)
		if ev.GlobalSeq != expectedSeq {
			return &HashChainVerification{VerifiedEvents: int64(i), Intact: false},
				fmt.Errorf("%w: sequence gap at index %d (got seq %d, expected %d)", ErrHashChainCorrupted, i, ev.GlobalSeq, expectedSeq)
		}
		if ev.PrevHash != prev {
			return &HashChainVerification{VerifiedEvents: int64(i), Intact: false},
				fmt.Errorf("%w: broken PrevHash link at seq %d", ErrHashChainCorrupted, ev.GlobalSeq)
		}
		computed := computeDomainEventHash(ev)
		if ev.EventHash != computed {
			return &HashChainVerification{VerifiedEvents: int64(i), Intact: false},
				fmt.Errorf("%w: payload or metadata hash mismatch at seq %d", ErrHashChainCorrupted, ev.GlobalSeq)
		}
		prev = computed
	}

	return &HashChainVerification{
		VerifiedEvents: int64(len(s.globalLog)),
		HeadSeq:        s.globalSeq,
		HeadHash:       prev,
		Intact:         true,
	}, nil
}

// DurableEventStoreConfig configures crash-safe WAL persistence, snapshotting, upcasting, and crypto-shredding.
type DurableEventStoreConfig struct {
	SnapshotInterval int
	SyncEveryAppend  bool
	Reducer          ReducerFunc
	Upcasters        *UpcasterChain
	CryptoVault      *CryptoShreddingVault
}

type durableWALHandle struct {
	dir             string
	file            *os.File
	syncEveryAppend bool
	recoveredEvents int64
	truncatedBytes  int64
}

func (w *durableWALHandle) appendBatch(batch []DomainEvent) error {
	if w == nil || w.file == nil || len(batch) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, ev := range batch {
		raw, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		var hdr [12]byte
		copy(hdr[0:4], walFrameMagic[:])
		binary.LittleEndian.PutUint32(hdr[4:8], crc32.ChecksumIEEE(raw))
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(raw)))
		_, _ = buf.Write(hdr[:])
		_, _ = buf.Write(raw)
	}
	if _, err := w.file.Write(buf.Bytes()); err != nil {
		return err
	}
	if w.syncEveryAppend {
		return w.file.Sync()
	}
	return nil
}

// OpenDurableEventStore opens or creates a durable hash-chained SnapshotEventStore in dir,
// replaying `events.wal` (truncating any incomplete torn tail frame) and restoring `snapshots.json`.
func OpenDurableEventStore(dir string, cfg DurableEventStoreConfig) (*SnapshotEventStore, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("eventsource: empty durable directory path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("eventsource: mkdir %q: %w", dir, err)
	}

	walPath := filepath.Join(dir, "events.wal")
	f, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("eventsource: open events.wal: %w", err)
	}

	store := NewSnapshotEventStore(SnapshotEventStoreConfig{
		SnapshotInterval: cfg.SnapshotInterval,
		Reducer:          cfg.Reducer,
		Upcasters:        cfg.Upcasters,
		CryptoVault:      cfg.CryptoVault,
	})
	wh := &durableWALHandle{
		dir:             dir,
		file:            f,
		syncEveryAppend: cfg.SyncEveryAppend,
	}

	if err := store.replayDurableWALLocked(wh); err != nil {
		_ = f.Close()
		return nil, err
	}
	_ = store.loadPersistedSnapshotsLocked(dir)
	store.wal = wh
	return store, nil
}

func (s *SnapshotEventStore) replayDurableWALLocked(wh *durableWALHandle) error {
	stat, err := wh.file.Stat()
	if err != nil {
		return err
	}
	total := stat.Size()
	var offset int64
	var hdr [12]byte

	for offset < total {
		if _, err := wh.file.ReadAt(hdr[:], offset); err != nil {
			break
		}
		if !bytes.Equal(hdr[0:4], walFrameMagic[:]) {
			break
		}
		crcExpected := binary.LittleEndian.Uint32(hdr[4:8])
		frameLen := binary.LittleEndian.Uint32(hdr[8:12])
		if frameLen == 0 || frameLen > 32<<20 || offset+12+int64(frameLen) > total {
			break
		}
		payload := make([]byte, frameLen)
		if _, err := wh.file.ReadAt(payload, offset+12); err != nil {
			break
		}
		if crc32.ChecksumIEEE(payload) != crcExpected {
			break
		}
		var ev DomainEvent
		if err := json.Unmarshal(payload, &ev); err != nil {
			break
		}
		offset += 12 + int64(frameLen)

		s.rawStreams[ev.StreamID] = append(s.rawStreams[ev.StreamID], ev)
		s.globalLog = append(s.globalLog, ev)
		if ev.GlobalSeq > s.globalSeq {
			s.globalSeq = ev.GlobalSeq
		}
		s.lastEventHash = ev.EventHash
		if ev.SubjectID != "" {
			if s.subjectStreams[ev.SubjectID] == nil {
				s.subjectStreams[ev.SubjectID] = make(map[string]bool)
			}
			s.subjectStreams[ev.SubjectID][ev.StreamID] = true
		}
		wh.recoveredEvents++
	}

	if offset < total {
		if err := wh.file.Truncate(offset); err != nil {
			return err
		}
		if err := wh.file.Sync(); err != nil {
			return err
		}
		wh.truncatedBytes = total - offset
	}
	_, err = wh.file.Seek(offset, io.SeekStart)
	return err
}

func (s *SnapshotEventStore) persistSnapshotsLocked() error {
	if s.wal == nil || s.wal.dir == "" {
		return nil
	}
	raw, err := json.Marshal(s.snapshots)
	if err != nil {
		return err
	}
	target := filepath.Join(s.wal.dir, "snapshots.json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func (s *SnapshotEventStore) loadPersistedSnapshotsLocked(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "snapshots.json"))
	if err != nil {
		return err
	}
	var loaded map[string][]Snapshot
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	if loaded != nil {
		s.snapshots = loaded
	}
	return nil
}

// RecoveryStats returns the number of WAL events replayed and torn tail bytes truncated on open.
func (s *SnapshotEventStore) RecoveryStats() (replayedEvents int64, truncatedBytes int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.wal == nil {
		return 0, 0
	}
	return s.wal.recoveredEvents, s.wal.truncatedBytes
}

// Close flushes snapshots and closes the underlying durable WAL file handle (if opened via OpenDurableEventStore).
func (s *SnapshotEventStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wal == nil || s.wal.file == nil {
		return nil
	}
	_ = s.persistSnapshotsLocked()
	_ = s.wal.file.Sync()
	err := s.wal.file.Close()
	s.wal.file = nil
	return err
}

// --- 2. Per-Subject AES-256-GCM Envelope Crypto-Shredding Vault (GDPR Erasure) ---

const shredEnvelopeMarker = "__rawgo_shred_v1"

// CryptoShreddingVault manages per-subject 256-bit AES-GCM Data Encryption Keys (DEKs)
// so sensitive PII inside immutable, hash-chained DomainEvents can be cryptographically erased
// by destroying the subject's DEK without mutating any bytes in `events.wal`.
type CryptoShreddingVault struct {
	mu       sync.RWMutex
	filePath string
	keys     map[string][]byte // subjectID -> 32-byte AES-256 key
	shredded map[string]bool   // subjectID -> true once erased
}

type persistedKeyVault struct {
	Keys     map[string]string `json:"keys"`
	Shredded map[string]bool   `json:"shredded"`
}

// NewCryptoShreddingVault creates or loads a per-subject AES-256-GCM key vault.
// Pass an empty keyStorePath for in-memory operation or a file path for atomic disk persistence.
func NewCryptoShreddingVault(keyStorePath string) (*CryptoShreddingVault, error) {
	v := &CryptoShreddingVault{
		filePath: strings.TrimSpace(keyStorePath),
		keys:     make(map[string][]byte),
		shredded: make(map[string]bool),
	}
	if v.filePath != "" {
		if raw, err := os.ReadFile(v.filePath); err == nil {
			var disk persistedKeyVault
			if err := json.Unmarshal(raw, &disk); err != nil {
				return nil, fmt.Errorf("eventsource: parse key vault: %w", err)
			}
			for subj, b64 := range disk.Keys {
				k, decErr := base64.StdEncoding.DecodeString(b64)
				if decErr == nil && len(k) == 32 {
					v.keys[subj] = k
				}
			}
			for subj, erased := range disk.Shredded {
				v.shredded[subj] = erased
			}
		}
	}
	return v, nil
}

func (v *CryptoShreddingVault) saveLocked() error {
	if v.filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(v.filePath), 0o755); err != nil {
		return err
	}
	disk := persistedKeyVault{
		Keys:     make(map[string]string, len(v.keys)),
		Shredded: make(map[string]bool, len(v.shredded)),
	}
	for subj, k := range v.keys {
		disk.Keys[subj] = base64.StdEncoding.EncodeToString(k)
	}
	for subj, erased := range v.shredded {
		disk.Shredded[subj] = erased
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	tmp := v.filePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, v.filePath)
}

func (v *CryptoShreddingVault) getOrCreateKey(subjectID string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.shredded[subjectID] {
		return nil, fmt.Errorf("eventsource: subject %q has been crypto-shredded", subjectID)
	}
	if k, ok := v.keys[subjectID]; ok {
		return bytes.Clone(k), nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	v.keys[subjectID] = key
	if err := v.saveLocked(); err != nil {
		return nil, err
	}
	return bytes.Clone(key), nil
}

// SealPayload encrypts the specified top-level payload keys under subjectID's AES-256-GCM DEK.
func (v *CryptoShreddingVault) SealPayload(subjectID string, sensitiveFields []string, payload map[string]any) (map[string]any, error) {
	subjectID = strings.TrimSpace(subjectID)
	if v == nil || subjectID == "" || len(sensitiveFields) == 0 || len(payload) == 0 {
		return deepCloneMap(payload), nil
	}
	dek, err := v.getOrCreateKey(subjectID)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	out := deepCloneMap(payload)
	for _, field := range sensitiveFields {
		val, exists := out[field]
		if !exists || val == nil {
			continue
		}
		var plainBytes []byte
		if sVal, isStr := val.(string); isStr {
			// Fast-path & byte-exact for arbitrary UTF-8 or raw byte strings without JSON U+FFFD coercion
			plainBytes = make([]byte, 1+len(sVal))
			plainBytes[0] = 0x01
			copy(plainBytes[1:], sVal)
		} else {
			marshaled, mErr := json.Marshal(val)
			if mErr != nil {
				return nil, mErr
			}
			plainBytes = make([]byte, 1+len(marshaled))
			plainBytes[0] = 0x02
			copy(plainBytes[1:], marshaled)
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		aad := []byte(subjectID + ":" + field)
		ct := gcm.Seal(nil, nonce, plainBytes, aad)
		out[field] = map[string]any{
			shredEnvelopeMarker: true,
			"subject":           subjectID,
			"field":             field,
			"nonce":             base64.StdEncoding.EncodeToString(nonce),
			"ct":                base64.StdEncoding.EncodeToString(ct),
		}
	}
	return out, nil
}

// UnsealPayload transparently decrypts sealed envelopes in payload, or replaces them with
// "[CRYPTO_SHREDDED]" if the subject's DEK has been erased.
func (v *CryptoShreddingVault) UnsealPayload(payload map[string]any) map[string]any {
	if v == nil || len(payload) == 0 {
		return deepCloneMap(payload)
	}
	out := deepCloneMap(payload)
	for k, rawVal := range out {
		env, ok := rawVal.(map[string]any)
		if !ok || env[shredEnvelopeMarker] != true {
			continue
		}
		subj, _ := env["subject"].(string)
		field, _ := env["field"].(string)
		nonceB64, _ := env["nonce"].(string)
		ctB64, _ := env["ct"].(string)

		v.mu.RLock()
		dek, hasKey := v.keys[subj]
		erased := v.shredded[subj]
		if hasKey {
			dek = bytes.Clone(dek)
		}
		v.mu.RUnlock()

		if erased || !hasKey {
			out[k] = CryptoShreddedMask
			continue
		}
		nonce, err1 := base64.StdEncoding.DecodeString(nonceB64)
		ct, err2 := base64.StdEncoding.DecodeString(ctB64)
		block, err3 := aes.NewCipher(dek)
		if err1 != nil || err2 != nil || err3 != nil {
			out[k] = CryptoShreddedMask
			continue
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil || len(nonce) != gcm.NonceSize() {
			out[k] = CryptoShreddedMask
			continue
		}
		plainBytes, err := gcm.Open(nil, nonce, ct, []byte(subj+":"+field))
		if err != nil || len(plainBytes) == 0 {
			out[k] = CryptoShreddedMask
			continue
		}
		switch plainBytes[0] {
		case 0x01:
			out[k] = string(plainBytes[1:])
		case 0x02:
			var restored any
			if err := json.Unmarshal(plainBytes[1:], &restored); err != nil {
				out[k] = CryptoShreddedMask
				continue
			}
			out[k] = restored
		default:
			var restored any
			if err := json.Unmarshal(plainBytes, &restored); err != nil {
				out[k] = CryptoShreddedMask
				continue
			}
			out[k] = restored
		}
	}
	return out
}

// ShredSubject permanently zeroes and deletes subjectID's DEK.
func (v *CryptoShreddingVault) ShredSubject(subjectID string) error {
	subjectID = strings.TrimSpace(subjectID)
	if subjectID == "" {
		return errors.New("eventsource: empty subjectID")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if existing, ok := v.keys[subjectID]; ok {
		for i := range existing {
			existing[i] = 0
		}
		delete(v.keys, subjectID)
	}
	v.shredded[subjectID] = true
	return v.saveLocked()
}

// ShredSubjectData erases subjectID's DEK in the store's CryptoVault and purges any cached
// materialized snapshots containing pre-shredded plaintext for that subject while leaving the
// raw hash-chained WAL 100% intact.
func (s *SnapshotEventStore) ShredSubjectData(subjectID string) error {
	subjectID = strings.TrimSpace(subjectID)
	s.mu.Lock()
	vault := s.cryptoVault
	if vault == nil {
		s.mu.Unlock()
		return errors.New("eventsource: store has no CryptoShreddingVault configured")
	}
	if err := vault.ShredSubject(subjectID); err != nil {
		s.mu.Unlock()
		return err
	}
	for streamID := range s.subjectStreams[subjectID] {
		delete(s.snapshots, streamID)
	}
	if s.wal != nil {
		_ = s.persistSnapshotsLocked()
	}
	s.mu.Unlock()
	return nil
}

// --- 3. High-Fanout EventSource SSE Live Tail Handler ---

// SSEOptions configures the net/http Server-Sent Events (EventSource) live event tailer.
type SSEOptions struct {
	HeartbeatInterval time.Duration // Defaults to 15s
	BatchSize         int           // Defaults to 128
}

// SSEHandler returns a zero-polling net/http Handler streaming committed events in GlobalSeq order
// with automatic Last-Event-ID (or ?since_seq=) catch-up and optional ?stream_id= / ?event_type= filters.
func (s *SnapshotEventStore) SSEHandler(opts ...SSEOptions) http.Handler {
	var cfg SSEOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 15 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 128
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var cursor int64
		if lastID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); lastID != "" {
			if n, err := strconv.ParseInt(lastID, 10, 64); err == nil && n >= 0 {
				cursor = n
			}
		} else if qSeq := strings.TrimSpace(r.URL.Query().Get("since_seq")); qSeq != "" {
			if n, err := strconv.ParseInt(qSeq, 10, 64); err == nil && n >= 0 {
				cursor = n
			}
		}

		filterStream := strings.TrimSpace(r.URL.Query().Get("stream_id"))
		filterType := strings.TrimSpace(r.URL.Query().Get("event_type"))
		oneShotCatchup := r.URL.Query().Get("catchup_only") == "1"

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-transform")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		_ = rc.Flush()

		wakeCh, unsubscribe := s.subscribeWakeup()
		defer unsubscribe()

		ticker := time.NewTicker(cfg.HeartbeatInterval)
		defer ticker.Stop()

		for {
			for {
				batch, err := s.ReadGlobalFrom(cursor, cfg.BatchSize)
				if err != nil || len(batch) == 0 {
					break
				}
				for _, ev := range batch {
					cursor = ev.GlobalSeq
					if filterStream != "" && ev.StreamID != filterStream {
						continue
					}
					if filterType != "" && ev.EventType != filterType {
						continue
					}
					encoded, mErr := json.Marshal(ev)
					if mErr != nil {
						continue
					}
					if _, wErr := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.GlobalSeq, ev.EventType, encoded); wErr != nil {
						return
					}
				}
				_ = rc.Flush()
			}

			if oneShotCatchup {
				return
			}

			select {
			case <-r.Context().Done():
				return
			case <-wakeCh:
			case <-ticker.C:
				if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
					return
				}
				_ = rc.Flush()
			}
		}
	})
}
