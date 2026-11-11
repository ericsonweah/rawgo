package rpc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrStaleEpoch indicates an incoming RPC carried a fencing epoch older than the target's persisted resource epoch.
var ErrStaleEpoch = errors.New("rpc: stale resource fencing epoch rejected")

type persistedIdemRecord struct {
	PayloadHashHex string             `json:"payload_hash_hex"`
	StatusCode     ErrorCode          `json:"status_code"`
	Payload        []byte             `json:"payload,omitempty"`
	Metadata       Metadata           `json:"metadata,omitempty"`
	ErrEnvelope    *WireErrorEnvelope `json:"err_envelope,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
	ExpiresAt      time.Time          `json:"expires_at"`
}

type persistedIdemSnapshot struct {
	Version      int                            `json:"version"`
	Entries      map[string]persistedIdemRecord `json:"entries"`
	Order        []string                       `json:"order"`
	SHA256Digest string                         `json:"sha256_digest"`
}

// FileIdempotencyStore is a durable, crash-safe implementation of IdempotencyStore that persists
// completed idempotency records atomically on disk across server or remote-agent restarts.
type FileIdempotencyStore struct {
	filePath string
	mem      *MemoryIdempotencyStore
	diskMu   sync.Mutex
}

// OpenFileIdempotencyStore opens or initializes a durable FileIdempotencyStore at filePath.
func OpenFileIdempotencyStore(filePath string, cfg IdempotencyConfig) (*FileIdempotencyStore, error) {
	filePath = filepath.Clean(strings.TrimSpace(filePath))
	if filePath == "" {
		return nil, errors.New("rpc: filePath is required for FileIdempotencyStore")
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		return nil, err
	}
	mem := NewMemoryIdempotencyStore(cfg)
	fs := &FileIdempotencyStore{
		filePath: filePath,
		mem:      mem,
	}
	if err := fs.loadFromDisk(); err != nil {
		return nil, err
	}
	return fs, nil
}

func computeIdemSnapshotDigest(snap persistedIdemSnapshot) string {
	snap.SHA256Digest = ""
	b, _ := json.Marshal(snap)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *FileIdempotencyStore) loadFromDisk() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snap persistedIdemSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return fmt.Errorf("rpc: corrupt FileIdempotencyStore %q: %w", s.filePath, err)
	}
	if snap.SHA256Digest == "" || snap.SHA256Digest != computeIdemSnapshotDigest(snap) {
		return fmt.Errorf("rpc: FileIdempotencyStore %q failed SHA-256 integrity check", s.filePath)
	}

	now := s.mem.cfg.Clock()
	s.mem.mu.Lock()
	defer s.mem.mu.Unlock()
	for _, k := range snap.Order {
		pRec, ok := snap.Entries[k]
		if !ok || !now.Before(pRec.ExpiresAt) {
			continue
		}
		hashBytes, err := hex.DecodeString(pRec.PayloadHashHex)
		if err != nil || len(hashBytes) != 32 {
			continue
		}
		var h [32]byte
		copy(h[:], hashBytes)
		rec := IdempotencyRecord{
			PayloadHash: h,
			StatusCode:  pRec.StatusCode,
			Payload:     append([]byte(nil), pRec.Payload...),
			Metadata:    pRec.Metadata,
			ErrEnvelope: pRec.ErrEnvelope,
			CreatedAt:   pRec.CreatedAt,
			ExpiresAt:   pRec.ExpiresAt,
		}
		doneCh := make(chan struct{})
		close(doneCh)
		s.mem.items[k] = &idemEntry{
			key:         k,
			payloadHash: h,
			inFlight:    false,
			doneCh:      doneCh,
			record:      cloneIdempotencyRecord(rec),
		}
		s.mem.order = append(s.mem.order, k)
	}
	return nil
}

func (s *FileIdempotencyStore) persistCompletedToDisk() error {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()

	now := s.mem.cfg.Clock()
	snap := persistedIdemSnapshot{
		Version: 1,
		Entries: make(map[string]persistedIdemRecord),
	}

	s.mem.mu.Lock()
	for _, k := range s.mem.order {
		ent, ok := s.mem.items[k]
		if !ok || ent == nil || ent.inFlight || !now.Before(ent.record.ExpiresAt) {
			continue
		}
		snap.Entries[k] = persistedIdemRecord{
			PayloadHashHex: hex.EncodeToString(ent.payloadHash[:]),
			StatusCode:     ent.record.StatusCode,
			Payload:        append([]byte(nil), ent.record.Payload...),
			Metadata:       ent.record.Metadata,
			ErrEnvelope:    ent.record.ErrEnvelope,
			CreatedAt:      ent.record.CreatedAt,
			ExpiresAt:      ent.record.ExpiresAt,
		}
		snap.Order = append(snap.Order, k)
	}
	s.mem.mu.Unlock()

	snap.SHA256Digest = computeIdemSnapshotDigest(snap)
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return writeRPCFileAtomic(s.filePath, data)
}

// Size returns the current number of entries in the durable store.
func (s *FileIdempotencyStore) Size() int {
	return s.mem.Size()
}

// BeginOrLookup implements IdempotencyStore with durable persistence upon completion.
func (s *FileIdempotencyStore) BeginOrLookup(
	ctx context.Context,
	scopeKey string,
	payloadHash [32]byte,
) (IdempotencyLookupStatus, *IdempotencyRecord, func(rec IdempotencyRecord), func(), error) {
	status, rec, memComplete, memAbort, err := s.mem.BeginOrLookup(ctx, scopeKey, payloadHash)
	if err != nil || status == IdempotencyReplayed {
		return status, rec, nil, nil, err
	}
	wrappedComplete := func(r IdempotencyRecord) {
		memComplete(r)
		_ = s.persistCompletedToDisk()
	}
	return IdempotencyProceed, nil, wrappedComplete, memAbort, nil
}

// ============================================================================
// Durable Monotonic Resource Epoch Fence Store (Stale Worker Protection)
// ============================================================================

// FileEpochFenceStore persists monotonic (resourceKey -> epoch) watermarks so remote host agents
// reject late RPC mutations from partitioned or stale workers across restarts.
type FileEpochFenceStore struct {
	mu       sync.Mutex
	filePath string
	epochs   map[string]uint64
}

// OpenFileEpochFenceStore opens or initializes a durable FileEpochFenceStore at filePath (pass "" for in-memory).
func OpenFileEpochFenceStore(filePath string) (*FileEpochFenceStore, error) {
	filePath = strings.TrimSpace(filePath)
	st := &FileEpochFenceStore{
		filePath: filePath,
		epochs:   make(map[string]uint64),
	}
	if filePath == "" {
		return st, nil
	}
	filePath = filepath.Clean(filePath)
	st.filePath = filePath
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &st.epochs); err != nil {
		return nil, fmt.Errorf("rpc: corrupt epoch fence store %q: %w", filePath, err)
	}
	if st.epochs == nil {
		st.epochs = make(map[string]uint64)
	}
	return st, nil
}

// CurrentEpoch returns the highest epoch recorded for resourceKey.
func (s *FileEpochFenceStore) CurrentEpoch(resourceKey string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epochs[strings.TrimSpace(resourceKey)]
}

// VerifyAndAdvance checks that incomingEpoch >= CurrentEpoch(resourceKey), advances the persisted watermark
// when incomingEpoch is higher, and returns a structured CodeConflict *RPCError wrapping ErrStaleEpoch if stale.
func (s *FileEpochFenceStore) VerifyAndAdvance(resourceKey string, incomingEpoch uint64) (uint64, error) {
	resourceKey = strings.TrimSpace(resourceKey)
	if resourceKey == "" || incomingEpoch == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := s.epochs[resourceKey]
	if incomingEpoch < cur {
		return cur, &RPCError{
			Code:    CodeConflict,
			Message: fmt.Sprintf("stale worker epoch %d rejected for resource %q (active epoch %d)", incomingEpoch, resourceKey, cur),
			Outcome: OutcomeNotDispatched,
			Details: map[string]string{
				"reason":         "stale_epoch",
				"resource_key":   resourceKey,
				"incoming_epoch": fmt.Sprintf("%d", incomingEpoch),
				"active_epoch":   fmt.Sprintf("%d", cur),
			},
			Cause: ErrStaleEpoch,
		}
	}
	if incomingEpoch > cur {
		s.epochs[resourceKey] = incomingEpoch
		cur = incomingEpoch
		if s.filePath != "" {
			data, err := json.MarshalIndent(s.epochs, "", "  ")
			if err != nil {
				return cur, err
			}
			if err := writeRPCFileAtomic(s.filePath, data); err != nil {
				return cur, err
			}
		}
	}
	return cur, nil
}

func writeRPCFileAtomic(destPath string, data []byte) error {
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	tmpPath := destPath + ".tmp." + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}
