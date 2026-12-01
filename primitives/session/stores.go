package session

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	numMemoryShards       = 32
	memoryShardMask       = numMemoryShards - 1
	maxCookieBytes        = 4096
	maxTombstonesPerShard = 1024
	defaultTombstoneTTL   = 2 * time.Hour
)

// ConcurrencyPolicy controls how backing stores handle concurrent writes to the
// same session ID from overlapping requests.
type ConcurrencyPolicy int

const (
	// ConcurrencyLastWriteWins merges non-conflicting key/flash/security deltas
	// against the latest stored version while preventing resurrection of revoked
	// sessions or already-consumed flash messages.
	ConcurrencyLastWriteWins ConcurrencyPolicy = iota

	// ConcurrencyStrictVersion rejects a Save with ErrSessionConflict if the
	// stored session Version changed since the request loaded the session.
	ConcurrencyStrictVersion
)

// Store persists and retrieves server-side session data.
type Store interface {
	Load(ctx context.Context, id string) (*Data, error)
	Save(ctx context.Context, data *Data) error
	Delete(ctx context.Context, id string) error
	CleanupExpired(ctx context.Context, now time.Time) (int, error)
}

// UserSessionStore is an optional extension implemented by stores that index
// sessions by UserID for multi-device listing and bulk revocation.
type UserSessionStore interface {
	Store
	ListByUser(ctx context.Context, userID string) ([]Data, error)
	DeleteByUser(ctx context.Context, userID string, exceptID string) (int, error)
}

func isValidHexSessionID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

type csprngChunk struct {
	buf [4096]byte
	pos int
}

var csprngChunkPool = sync.Pool{
	New: func() any {
		return &csprngChunk{pos: 4096}
	},
}

func readCSPRNG32(dst *[32]byte) error {
	ch := csprngChunkPool.Get().(*csprngChunk)
	if ch.pos+32 > len(ch.buf) {
		if _, err := rand.Read(ch.buf[:]); err != nil {
			csprngChunkPool.Put(ch)
			return err
		}
		ch.pos = 0
	}
	copy(dst[:], ch.buf[ch.pos:ch.pos+32])
	// Zero consumed CSPRNG bytes immediately so generated secrets never remain in pool memory.
	clear(ch.buf[ch.pos : ch.pos+32])
	ch.pos += 32
	csprngChunkPool.Put(ch)
	return nil
}

func generateSessionID() (string, error) {
	var b [32]byte
	if err := readCSPRNG32(&b); err != nil {
		return "", err
	}
	var out [64]byte
	hex.Encode(out[:], b[:])
	return string(out[:]), nil
}

func fnv32(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func cloneData(d *Data) *Data {
	if d == nil {
		return nil
	}
	cp := *d
	cp.base = nil
	cp.Values = make(map[string]string, len(d.Values))
	for k, v := range d.Values {
		cp.Values[k] = v
	}
	if len(d.Flashes) > 0 {
		cp.Flashes = make([]FlashMessage, len(d.Flashes))
		copy(cp.Flashes, d.Flashes)
	} else {
		cp.Flashes = nil
	}
	if len(d.FlashBag) > 0 {
		cp.FlashBag = make(map[string]string, len(d.FlashBag))
		for k, v := range d.FlashBag {
			cp.FlashBag[k] = v
		}
	} else {
		cp.FlashBag = nil
	}
	if len(d.OldInput) > 0 {
		cp.OldInput = make(map[string]string, len(d.OldInput))
		for k, v := range d.OldInput {
			cp.OldInput[k] = v
		}
	} else {
		cp.OldInput = nil
	}
	return &cp
}

// rebaseData merges a concurrent session update (incoming, which started from
// incoming.base) onto the newer stored record (latest) when ConcurrencyLastWriteWins
// is active. It preserves security state (UserID, AuthAt, CSRFSecret, CreatedAt,
// AbsoluteExpiresAt) and prevents a slow request that did not touch flashes from
// resurrecting flashes already popped by an earlier concurrent request.
func rebaseData(latest *Data, incoming *Data) Data {
	merged := *cloneData(incoming)
	base := incoming.base

	if !latest.CreatedAt.IsZero() && (merged.CreatedAt.IsZero() || latest.CreatedAt.Before(merged.CreatedAt)) {
		merged.CreatedAt = latest.CreatedAt
	}
	if !latest.AbsoluteExpiresAt.IsZero() {
		merged.AbsoluteExpiresAt = latest.AbsoluteExpiresAt
	}

	if base != nil {
		// Merge Values map delta relative to base
		vals := make(map[string]string, len(latest.Values)+len(incoming.Values))
		for k, v := range latest.Values {
			vals[k] = v
		}
		// Keys deleted in incoming relative to base
		for k := range base.Values {
			if _, stillExists := incoming.Values[k]; !stillExists {
				delete(vals, k)
			}
		}
		// Keys added or modified in incoming relative to base
		for k, v := range incoming.Values {
			if baseVal, existed := base.Values[k]; !existed || baseVal != v {
				vals[k] = v
			}
		}
		merged.Values = vals

		// Merge Flashes slice delta relative to base
		if slices.Equal(incoming.Flashes, base.Flashes) {
			// Incoming did not modify or pop flashes; keep latest.Flashes
			if len(latest.Flashes) > 0 {
				merged.Flashes = slices.Clone(latest.Flashes)
			} else {
				merged.Flashes = nil
			}
		}

		// Merge FlashBag map delta relative to base
		fb := make(map[string]string)
		for k, v := range latest.FlashBag {
			fb[k] = v
		}
		for k := range base.FlashBag {
			if _, ok := incoming.FlashBag[k]; !ok {
				delete(fb, k)
			}
		}
		for k, v := range incoming.FlashBag {
			if bv, ok := base.FlashBag[k]; !ok || bv != v {
				fb[k] = v
			}
		}
		if len(fb) > 0 {
			merged.FlashBag = fb
		} else {
			merged.FlashBag = nil
		}

		// Merge OldInput map delta relative to base
		oi := make(map[string]string)
		for k, v := range latest.OldInput {
			oi[k] = v
		}
		for k := range base.OldInput {
			if _, ok := incoming.OldInput[k]; !ok {
				delete(oi, k)
			}
		}
		for k, v := range incoming.OldInput {
			if bv, ok := base.OldInput[k]; !ok || bv != v {
				oi[k] = v
			}
		}
		if len(oi) > 0 {
			merged.OldInput = oi
		} else {
			merged.OldInput = nil
		}

		// Security state preservation
		if incoming.UserID == base.UserID && latest.UserID != "" {
			merged.UserID = latest.UserID
		}
		if incoming.AuthAt.Equal(base.AuthAt) && latest.AuthAt.After(merged.AuthAt) {
			merged.AuthAt = latest.AuthAt
		}
		if incoming.CSRFSecret == base.CSRFSecret && latest.CSRFSecret != "" {
			merged.CSRFSecret = latest.CSRFSecret
		}
		if incoming.DeviceName == base.DeviceName && latest.DeviceName != "" {
			merged.DeviceName = latest.DeviceName
		}
		if incoming.UserSecurityEpoch == base.UserSecurityEpoch && latest.UserSecurityEpoch > merged.UserSecurityEpoch {
			merged.UserSecurityEpoch = latest.UserSecurityEpoch
		}
		if incoming.DeviceMeta == base.DeviceMeta && latest.DeviceMeta != (DeviceMetadata{}) {
			merged.DeviceMeta = latest.DeviceMeta
		}
	}

	return merged
}

func syncCallerDataAfterSave(dst *Data, committed *Data) {
	if dst == nil || committed == nil {
		return
	}
	cp := cloneData(committed)
	cp.loadedVersion = committed.Version
	cp.policy = dst.policy
	cp.allowCreate = false
	*dst = *cp
}

// ============================================================================
// 1. 32-Shard MemoryStore with Bounded Capacity, Tombstones & User Index
// ============================================================================

type memoryShard struct {
	mu         sync.RWMutex
	sessions   map[string]Data
	tombstones map[string]time.Time
}

// MemoryStore is a 32-shard concurrency-safe in-memory session Store with an
// inverted UserID index, bounded capacity eviction, and revocation tombstones.
type MemoryStore struct {
	shards      [numMemoryShards]memoryShard
	maxPerShard int
	userMu      sync.RWMutex
	userIndex   map[string]map[string]struct{}
	epochMu     sync.RWMutex
	userEpochs  map[string]uint64
	nowFn       func() time.Time
}

// NewMemoryStore creates a 32-shard MemoryStore.
func NewMemoryStore() *MemoryStore {
	return NewBoundedMemoryStore(0)
}

// NewBoundedMemoryStore creates a 32-shard MemoryStore capped at maxSessions total
// active sessions (0 means unlimited). When a shard reaches capacity, expired
// sessions are purged first, followed by LRU eviction of the least-recently-active session.
func NewBoundedMemoryStore(maxSessions int) *MemoryStore {
	perShard := 0
	if maxSessions > 0 {
		perShard = (maxSessions + numMemoryShards - 1) / numMemoryShards
		if perShard < 1 {
			perShard = 1
		}
	}
	m := &MemoryStore{
		maxPerShard: perShard,
		userIndex:   make(map[string]map[string]struct{}),
		userEpochs:  make(map[string]uint64),
		nowFn:       func() time.Time { return time.Now().UTC() },
	}
	for i := 0; i < numMemoryShards; i++ {
		m.shards[i].sessions = make(map[string]Data)
		m.shards[i].tombstones = make(map[string]time.Time)
	}
	return m
}

func (m *MemoryStore) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (m *MemoryStore) shardFor(id string) *memoryShard {
	return &m.shards[fnv32(id)&memoryShardMask]
}

// Load retrieves a session by id if present and not expired.
func (m *MemoryStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	now := m.now()
	sh := m.shardFor(id)
	sh.mu.RLock()
	if exp, revoked := sh.tombstones[id]; revoked && now.Before(exp) {
		sh.mu.RUnlock()
		return nil, ErrSessionNotFound
	}
	d, ok := sh.sessions[id]
	sh.mu.RUnlock()
	if !ok {
		return nil, ErrSessionNotFound
	}
	if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
		_ = m.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	out := cloneData(&d)
	out.loadedVersion = d.Version
	return out, nil
}

func recordShardTombstoneLocked(sh *memoryShard, id string, exp time.Time, now time.Time) {
	if exp.IsZero() || !now.Before(exp) {
		exp = now.Add(defaultTombstoneTTL)
	}
	if len(sh.tombstones) >= maxTombstonesPerShard {
		var oldestID string
		var oldestExp time.Time
		for tid, texp := range sh.tombstones {
			if !now.Before(texp) {
				delete(sh.tombstones, tid)
				continue
			}
			if oldestID == "" || texp.Before(oldestExp) {
				oldestID = tid
				oldestExp = texp
			}
		}
		if len(sh.tombstones) >= maxTombstonesPerShard && oldestID != "" {
			delete(sh.tombstones, oldestID)
		}
	}
	sh.tombstones[id] = exp
}

// Save stores a copy of data in its shard, enforcing revocation tombstones,
// version concurrency policies, shard capacity limits, and UserID index coherence.
func (m *MemoryStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	now := m.now()
	sh := m.shardFor(data.ID)

	var evictedUser, evictedID string

	sh.mu.Lock()
	if exp, revoked := sh.tombstones[data.ID]; revoked {
		if now.Before(exp) {
			sh.mu.Unlock()
			return ErrSessionRevoked
		}
		delete(sh.tombstones, data.ID)
	}

	prev, hadPrev := sh.sessions[data.ID]
	if hadPrev && (!now.Before(prev.ExpiresAt) || (!prev.AbsoluteExpiresAt.IsZero() && !now.Before(prev.AbsoluteExpiresAt))) {
		delete(sh.sessions, data.ID)
		hadPrev = false
	}

	// If data came from a previously loaded session (loadedVersion > 0) and is no longer
	// present in the store, it was revoked or expired while the request was in flight.
	expectedVer := data.loadedVersion
	if expectedVer == 0 && data.Version > 0 && !data.allowCreate {
		expectedVer = data.Version
	}
	if expectedVer > 0 && !hadPrev {
		sh.mu.Unlock()
		return ErrSessionRevoked
	}

	var toStore Data
	if hadPrev {
		if expectedVer > 0 && prev.Version != expectedVer {
			if data.policy == ConcurrencyStrictVersion {
				sh.mu.Unlock()
				return ErrSessionConflict
			}
			toStore = rebaseData(&prev, data)
		} else {
			toStore = *cloneData(data)
		}
		toStore.Version = prev.Version + 1
	} else {
		// Enforcing bounded shard capacity before inserting a new session ID
		if m.maxPerShard > 0 && len(sh.sessions) >= m.maxPerShard {
			for eid, ed := range sh.sessions {
				if !now.Before(ed.ExpiresAt) {
					delete(sh.sessions, eid)
				}
			}
			if len(sh.sessions) >= m.maxPerShard {
				var lruID string
				var lruTime time.Time
				for eid, ed := range sh.sessions {
					if lruID == "" || ed.LastActiveAt.Before(lruTime) {
						lruID = eid
						lruTime = ed.LastActiveAt
					}
				}
				if lruID != "" {
					evicted := sh.sessions[lruID]
					evictedID = lruID
					evictedUser = evicted.UserID
					delete(sh.sessions, lruID)
				}
			}
		}
		toStore = *cloneData(data)
		if toStore.Version == 0 {
			toStore.Version = 1
		}
	}

	sh.sessions[data.ID] = toStore
	sh.mu.Unlock()

	syncCallerDataAfterSave(data, &toStore)

	if evictedUser != "" || (hadPrev && prev.UserID != toStore.UserID) || toStore.UserID != "" {
		m.userMu.Lock()
		if evictedUser != "" && evictedID != "" {
			if set := m.userIndex[evictedUser]; set != nil {
				delete(set, evictedID)
				if len(set) == 0 {
					delete(m.userIndex, evictedUser)
				}
			}
		}
		if hadPrev && prev.UserID != "" && prev.UserID != toStore.UserID {
			if set := m.userIndex[prev.UserID]; set != nil {
				delete(set, data.ID)
				if len(set) == 0 {
					delete(m.userIndex, prev.UserID)
				}
			}
		}
		if toStore.UserID != "" {
			set := m.userIndex[toStore.UserID]
			if set == nil {
				set = make(map[string]struct{})
				m.userIndex[toStore.UserID] = set
			}
			set[data.ID] = struct{}{}
		}
		m.userMu.Unlock()
	}
	return nil
}

// Delete removes id from its shard, records a revocation tombstone so stale
// concurrent requests cannot resurrect the session, and updates the UserID index.
func (m *MemoryStore) Delete(ctx context.Context, id string) error {
	if !isValidHexSessionID(id) {
		return nil
	}
	now := m.now()
	sh := m.shardFor(id)
	sh.mu.Lock()
	prev, ok := sh.sessions[id]
	tombExp := now.Add(defaultTombstoneTTL)
	if ok {
		if prev.ExpiresAt.After(tombExp) {
			tombExp = prev.ExpiresAt
		}
		delete(sh.sessions, id)
	}
	recordShardTombstoneLocked(sh, id, tombExp, now)
	sh.mu.Unlock()

	if ok && prev.UserID != "" {
		m.userMu.Lock()
		if set := m.userIndex[prev.UserID]; set != nil {
			delete(set, id)
			if len(set) == 0 {
				delete(m.userIndex, prev.UserID)
			}
		}
		m.userMu.Unlock()
	}
	return nil
}

// CleanupExpired purges all expired sessions and expired tombstones across all
// 32 shards and returns the number of expired sessions removed.
func (m *MemoryStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	now = now.UTC()
	removed := 0
	var expiredUsers [][2]string
	for i := 0; i < numMemoryShards; i++ {
		sh := &m.shards[i]
		sh.mu.Lock()
		for id, d := range sh.sessions {
			if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
				delete(sh.sessions, id)
				removed++
				if d.UserID != "" {
					expiredUsers = append(expiredUsers, [2]string{d.UserID, id})
				}
			}
		}
		for tid, texp := range sh.tombstones {
			if !now.Before(texp) {
				delete(sh.tombstones, tid)
			}
		}
		sh.mu.Unlock()
	}
	if len(expiredUsers) > 0 {
		m.userMu.Lock()
		for _, pair := range expiredUsers {
			if set := m.userIndex[pair[0]]; set != nil {
				delete(set, pair[1])
				if len(set) == 0 {
					delete(m.userIndex, pair[0])
				}
			}
		}
		m.userMu.Unlock()
	}
	return removed, nil
}

// ListByUser returns all non-expired sessions belonging to userID, sorted newest LastActiveAt first.
func (m *MemoryStore) ListByUser(ctx context.Context, userID string) ([]Data, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	m.userMu.RLock()
	idSet := m.userIndex[userID]
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	m.userMu.RUnlock()

	now := m.now()
	out := make([]Data, 0, len(ids))
	for _, id := range ids {
		if d, err := m.Load(ctx, id); err == nil && d != nil && d.UserID == userID && now.Before(d.ExpiresAt) {
			out = append(out, *d)
		}
	}
	slices.SortFunc(out, func(a, b Data) int {
		return b.LastActiveAt.Compare(a.LastActiveAt)
	})
	return out, nil
}

// DeleteByUser deletes all sessions belonging to userID except exceptID (if non-empty).
func (m *MemoryStore) DeleteByUser(ctx context.Context, userID string, exceptID string) (int, error) {
	sessions, err := m.ListByUser(ctx, userID)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, d := range sessions {
		if exceptID != "" && d.ID == exceptID {
			continue
		}
		if err := m.Delete(ctx, d.ID); err == nil {
			deleted++
		}
	}
	return deleted, nil
}

// CountActive returns the number of active sessions across all shards.
func (m *MemoryStore) CountActive() int {
	total := 0
	for i := 0; i < numMemoryShards; i++ {
		sh := &m.shards[i]
		sh.mu.RLock()
		total += len(sh.sessions)
		sh.mu.RUnlock()
	}
	return total
}

// ============================================================================
// 2. Cross-Process Coherent FileStore with Write-Through L1 Cache & Tombstones
// ============================================================================

// FileStore persists sessions as atomic JSON files inside a dedicated directory,
// accelerated by an in-memory 32-shard write-through L1 cache with disk stat
// coherence so multiple processes sharing the directory observe updates and revocations.
type FileStore struct {
	mu       sync.RWMutex
	dir      string
	l1       *MemoryStore
	modTimes map[string]int64
	fileInfo map[string]os.FileInfo
}

// NewFileStore initializes a durable FileStore rooted at dir and preloads active sessions into its L1 cache.
func NewFileStore(dir string) (*FileStore, error) {
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("session: create store dir: %w", err)
	}
	fs := &FileStore{
		dir:      cleanDir,
		l1:       NewMemoryStore(),
		modTimes: make(map[string]int64),
		fileInfo: make(map[string]os.FileInfo),
	}
	now := time.Now().UTC()
	if entries, err := os.ReadDir(cleanDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				continue
			}
			if strings.HasPrefix(name, "revoked_") && strings.HasSuffix(name, ".tomb") {
				id := strings.TrimSuffix(strings.TrimPrefix(name, "revoked_"), ".tomb")
				if isValidHexSessionID(id) {
					sh := fs.l1.shardFor(id)
					sh.mu.Lock()
					recordShardTombstoneLocked(sh, id, now.Add(defaultTombstoneTTL), now)
					sh.mu.Unlock()
				}
				continue
			}
			if !strings.HasPrefix(name, "sess_") || !strings.HasSuffix(name, ".json") {
				continue
			}
			fullPath := filepath.Join(cleanDir, name)
			info, err := os.Stat(fullPath)
			if err != nil {
				continue
			}
			raw, err := os.ReadFile(fullPath)
			if err != nil {
				continue
			}
			var d Data
			if err := json.Unmarshal(raw, &d); err == nil && isValidHexSessionID(d.ID) && now.Before(d.ExpiresAt) {
				if d.Values == nil {
					d.Values = make(map[string]string)
				}
				d.allowCreate = true
				_ = fs.l1.Save(context.Background(), &d)
				fs.modTimes[d.ID] = info.ModTime().UnixNano()
				fs.fileInfo[d.ID] = info
			}
		}
	}
	return fs, nil
}

func (fs *FileStore) setNowFunc(fn func() time.Time) {
	fs.l1.nowFn = fn
}

func (fs *FileStore) pathForID(id string) (string, error) {
	if !isValidHexSessionID(id) {
		return "", ErrInvalidSessionID
	}
	return filepath.Join(fs.dir, "sess_"+id+".json"), nil
}

func (fs *FileStore) tombPathForID(id string) (string, error) {
	if !isValidHexSessionID(id) {
		return "", ErrInvalidSessionID
	}
	return filepath.Join(fs.dir, "revoked_"+id+".tomb"), nil
}

// Load reads and validates a session from L1 cache after verifying disk coherence,
// or falls back to reading from disk.
func (fs *FileStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	p, err := fs.pathForID(id)
	if err != nil {
		return nil, err
	}
	tombPath, _ := fs.tombPathForID(id)

	fs.mu.RLock()
	if _, err := os.Stat(tombPath); err == nil {
		fs.mu.RUnlock()
		_ = fs.l1.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	info, statErr := os.Stat(p)
	cachedMod := fs.modTimes[id]
	fs.mu.RUnlock()

	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			// File was removed on disk (possibly by another process); evict L1
			sh := fs.l1.shardFor(id)
			sh.mu.Lock()
			delete(sh.sessions, id)
			sh.mu.Unlock()
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, statErr)
	}

	if cachedMod != 0 && info.ModTime().UnixNano() == cachedMod {
		if d, err := fs.l1.Load(ctx, id); err == nil && d != nil {
			return d, nil
		}
	}

	fs.mu.RLock()
	raw, err := os.ReadFile(p)
	fs.mu.RUnlock()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	var d Data
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, ErrSessionNotFound
	}
	now := fs.l1.now()
	if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
		_ = fs.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	d.allowCreate = true
	sh := fs.l1.shardFor(id)
	sh.mu.Lock()
	sh.sessions[id] = *cloneData(&d)
	sh.mu.Unlock()
	if d.UserID != "" {
		fs.l1.userMu.Lock()
		set := fs.l1.userIndex[d.UserID]
		if set == nil {
			set = make(map[string]struct{})
			fs.l1.userIndex[d.UserID] = set
		}
		set[d.ID] = struct{}{}
		fs.l1.userMu.Unlock()
	}

	fs.mu.Lock()
	fs.modTimes[id] = info.ModTime().UnixNano()
	fs.fileInfo[id] = info
	fs.mu.Unlock()

	out := cloneData(&d)
	out.loadedVersion = d.Version
	return out, nil
}

// Save atomically writes the session data to disk using a unique temporary file
// and updates the L1 cache while enforcing revocation tombstones and concurrency policy.
func (fs *FileStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	p, err := fs.pathForID(data.ID)
	if err != nil {
		return err
	}
	tombPath, _ := fs.tombPathForID(data.ID)

	fs.mu.Lock()
	defer fs.mu.Unlock()

	now := fs.l1.now()
	// Check disk tombstone (cross-process revocation): Stat avoids ReadFile allocs in the common case.
	if _, tStatErr := os.Stat(tombPath); tStatErr == nil {
		if tombRaw, err := os.ReadFile(tombPath); err == nil {
			var tombExp time.Time
			if json.Unmarshal(tombRaw, &tombExp) == nil && now.Before(tombExp) {
				return ErrSessionRevoked
			}
			_ = os.Remove(tombPath)
		}
	}

	// Check on-disk existing state for cross-process version/revocation checks.
	// When os.SameFile + ModTime + Size match our cached FileInfo, no external process
	// has replaced or modified p since our last write, so L1 is already coherent!
	expectedVer := data.loadedVersion
	if expectedVer == 0 && data.Version > 0 && !data.allowCreate {
		expectedVer = data.Version
	}
	curInfo, statErr := os.Stat(p)
	if statErr == nil {
		cachedInfo := fs.fileInfo[data.ID]
		coherent := cachedInfo != nil &&
			os.SameFile(cachedInfo, curInfo) &&
			curInfo.Size() == cachedInfo.Size() &&
			curInfo.ModTime().Equal(cachedInfo.ModTime())
		if !coherent {
			if diskRaw, diskErr := os.ReadFile(p); diskErr == nil {
				var diskData Data
				if json.Unmarshal(diskRaw, &diskData) == nil && now.Before(diskData.ExpiresAt) {
					sh := fs.l1.shardFor(data.ID)
					sh.mu.Lock()
					sh.sessions[data.ID] = diskData
					sh.mu.Unlock()
				}
			}
		}
	} else if errors.Is(statErr, os.ErrNotExist) && expectedVer > 0 {
		// Session existed when request started but was deleted on disk
		return ErrSessionRevoked
	}

	if err := fs.l1.Save(ctx, data); err != nil {
		return err
	}

	// Fetch the merged/versioned record from L1 to write to disk
	sh := fs.l1.shardFor(data.ID)
	sh.mu.RLock()
	stored := sh.sessions[data.ID]
	sh.mu.RUnlock()

	encoded, err := json.Marshal(&stored)
	if err != nil {
		return err
	}
	var rnd32 [32]byte
	_ = readCSPRNG32(&rnd32)
	var hexSuffix [16]byte
	hex.Encode(hexSuffix[:], rnd32[:8])
	tmp := p + "." + string(hexSuffix[:]) + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if info, err := os.Stat(p); err == nil {
		fs.modTimes[data.ID] = info.ModTime().UnixNano()
		fs.fileInfo[data.ID] = info
	}
	return nil
}

// Delete removes the session from the L1 cache and disk and writes a tombstone
// so concurrent requests or other processes cannot resurrect the deleted session.
func (fs *FileStore) Delete(ctx context.Context, id string) error {
	p, err := fs.pathForID(id)
	if err != nil {
		return err
	}
	tombPath, _ := fs.tombPathForID(id)
	_ = fs.l1.Delete(ctx, id)

	fs.mu.Lock()
	defer fs.mu.Unlock()
	delete(fs.modTimes, id)
	delete(fs.fileInfo, id)

	tombExp := fs.l1.now().Add(defaultTombstoneTTL)
	if tombBytes, err := json.Marshal(tombExp); err == nil {
		_ = os.WriteFile(tombPath, tombBytes, 0o600)
	}

	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return nil
}

// CleanupExpired scans both L1 and the store directory and removes expired session
// files and expired revocation tombstones.
func (fs *FileStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	now = now.UTC()
	_, _ = fs.l1.CleanupExpired(ctx, now)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	entries, err := os.ReadDir(fs.dir)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		fullPath := filepath.Join(fs.dir, name)
		if strings.HasPrefix(name, "revoked_") && strings.HasSuffix(name, ".tomb") {
			raw, err := os.ReadFile(fullPath)
			if err != nil {
				_ = os.Remove(fullPath)
				continue
			}
			var tombExp time.Time
			if json.Unmarshal(raw, &tombExp) != nil || !now.Before(tombExp) {
				_ = os.Remove(fullPath)
			}
			continue
		}
		if !strings.HasPrefix(name, "sess_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var d Data
		if err := json.Unmarshal(raw, &d); err != nil || !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
			if os.Remove(fullPath) == nil {
				delete(fs.modTimes, d.ID)
				delete(fs.fileInfo, d.ID)
				removed++
			}
		}
	}
	return removed, nil
}

// ListByUser returns all non-expired sessions for userID across disk and L1.
func (fs *FileStore) ListByUser(ctx context.Context, userID string) ([]Data, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	now := fs.l1.now()
	fs.mu.RLock()
	entries, err := os.ReadDir(fs.dir)
	fs.mu.RUnlock()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	var out []Data
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "sess_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "sess_"), ".json")
		if !isValidHexSessionID(id) {
			continue
		}
		if d, err := fs.Load(ctx, id); err == nil && d != nil && d.UserID == userID && now.Before(d.ExpiresAt) {
			out = append(out, *d)
		}
	}
	slices.SortFunc(out, func(a, b Data) int {
		return b.LastActiveAt.Compare(a.LastActiveAt)
	})
	return out, nil
}

// DeleteByUser deletes all sessions belonging to userID except exceptID.
func (fs *FileStore) DeleteByUser(ctx context.Context, userID string, exceptID string) (int, error) {
	sessions, err := fs.ListByUser(ctx, userID)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, d := range sessions {
		if exceptID != "" && d.ID == exceptID {
			continue
		}
		if err := fs.Delete(ctx, d.ID); err == nil {
			deleted++
		}
	}
	return deleted, nil
}

// ============================================================================
// 3. Pluggable KVBackend / ContextKVBackend & Distributed KVStore
// ============================================================================

// KVBackend defines the minimal interface for backing sessions with an in-memory or
// networked KV store without introducing cross-primitive module dependencies.
type KVBackend interface {
	Get(key string) (string, bool)
	Set(key, val string, ttl time.Duration)
	Del(keys ...string) int
}

// ContextKVBackend extends KVBackend with context propagation and explicit error
// reporting so backend outages are distinguished from missing sessions.
type ContextKVBackend interface {
	GetContext(ctx context.Context, key string) (string, bool, error)
	SetContext(ctx context.Context, key, val string, ttl time.Duration) error
	DelContext(ctx context.Context, keys ...string) (int, error)
}

// KVStore adapts any KVBackend, ContextKVBackend, or AtomicKVBackend into a full session Store + UserSessionStore.
type KVStore struct {
	mu        sync.Mutex
	kv        KVBackend
	ctxKV     ContextKVBackend
	atomicKV  AtomicKVBackend
	prefix    string
	userMu    sync.RWMutex
	userIndex map[string]map[string]struct{}
	nowFn     func() time.Time
}

// NewKVStore creates a session Store backed by kv with key namespace prefix (default "rawgo:sess:").
// If kv also implements ContextKVBackend or AtomicKVBackend, context propagation and atomic CAS are used automatically.
func NewKVStore(kv KVBackend, prefix string) *KVStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "rawgo:sess:"
	}
	ctxKV, _ := kv.(ContextKVBackend)
	atomicKV, _ := kv.(AtomicKVBackend)
	return &KVStore{
		kv:        kv,
		ctxKV:     ctxKV,
		atomicKV:  atomicKV,
		prefix:    prefix,
		userIndex: make(map[string]map[string]struct{}),
		nowFn:     func() time.Time { return time.Now().UTC() },
	}
}

// NewContextKVStore creates a session Store backed by a ContextKVBackend (and AtomicKVBackend when implemented).
func NewContextKVStore(kv ContextKVBackend, prefix string) *KVStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "rawgo:sess:"
	}
	legacyKV, _ := kv.(KVBackend)
	atomicKV, _ := kv.(AtomicKVBackend)
	return &KVStore{
		kv:        legacyKV,
		ctxKV:     kv,
		atomicKV:  atomicKV,
		prefix:    prefix,
		userIndex: make(map[string]map[string]struct{}),
		nowFn:     func() time.Time { return time.Now().UTC() },
	}
}

func (s *KVStore) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (s *KVStore) kvGet(ctx context.Context, key string) (string, bool, error) {
	if s.ctxKV != nil {
		v, ok, err := s.ctxKV.GetContext(ctx, key)
		if err != nil {
			return "", false, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		return v, ok, nil
	}
	if s.kv == nil {
		return "", false, ErrStoreUnavailable
	}
	v, ok := s.kv.Get(key)
	return v, ok, nil
}

func (s *KVStore) kvSet(ctx context.Context, key, val string, ttl time.Duration) error {
	if s.ctxKV != nil {
		if err := s.ctxKV.SetContext(ctx, key, val, ttl); err != nil {
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		return nil
	}
	if s.kv == nil {
		return ErrStoreUnavailable
	}
	s.kv.Set(key, val, ttl)
	return nil
}

func (s *KVStore) kvDel(ctx context.Context, keys ...string) error {
	if s.ctxKV != nil {
		if _, err := s.ctxKV.DelContext(ctx, keys...); err != nil {
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		return nil
	}
	if s.kv == nil {
		return ErrStoreUnavailable
	}
	s.kv.Del(keys...)
	return nil
}

func (s *KVStore) revKey(id string) string {
	return s.prefix + "rev:" + id
}

func (s *KVStore) userKey(userID string) string {
	return s.prefix + "u:" + userID
}

// Load retrieves a session from the KV backend.
func (s *KVStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	if revRaw, ok, err := s.kvGet(ctx, s.revKey(id)); err != nil {
		return nil, err
	} else if ok && revRaw != "" {
		return nil, ErrSessionNotFound
	}

	raw, ok, err := s.kvGet(ctx, s.prefix+id)
	if err != nil {
		return nil, err
	}
	if !ok || raw == "" {
		return nil, ErrSessionNotFound
	}
	var d Data
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, ErrSessionNotFound
	}
	now := s.now()
	if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
		_ = s.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	d.loadedVersion = d.Version
	return &d, nil
}

// Save writes data into the KV backend with TTL derived from data.ExpiresAt,
// enforcing revocation tombstones and concurrency policy.
func (s *KVStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	if s.atomicKV != nil {
		return s.saveAtomic(ctx, data)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if revRaw, ok, err := s.kvGet(ctx, s.revKey(data.ID)); err != nil {
		return err
	} else if ok && revRaw != "" {
		return ErrSessionRevoked
	}

	expectedVer := data.loadedVersion
	if expectedVer == 0 && data.Version > 0 && !data.allowCreate {
		expectedVer = data.Version
	}

	existingRaw, hadPrev, err := s.kvGet(ctx, s.prefix+data.ID)
	if err != nil {
		return err
	}
	var prev Data
	if hadPrev && existingRaw != "" {
		if json.Unmarshal([]byte(existingRaw), &prev) != nil {
			hadPrev = false
		}
	}
	if expectedVer > 0 && !hadPrev {
		return ErrSessionRevoked
	}

	var toStore Data
	if hadPrev {
		if expectedVer > 0 && prev.Version != expectedVer {
			if data.policy == ConcurrencyStrictVersion {
				return ErrSessionConflict
			}
			toStore = rebaseData(&prev, data)
		} else {
			toStore = *cloneData(data)
		}
		toStore.Version = prev.Version + 1
	} else {
		toStore = *cloneData(data)
		if toStore.Version == 0 {
			toStore.Version = 1
		}
	}

	now := s.now()
	ttl := toStore.ExpiresAt.Sub(now)
	if ttl <= 0 {
		ttl = time.Second
	}
	raw, err := json.Marshal(&toStore)
	if err != nil {
		return err
	}
	if err := s.kvSet(ctx, s.prefix+data.ID, string(raw), ttl); err != nil {
		return err
	}
	syncCallerDataAfterSave(data, &toStore)

	if toStore.UserID != "" {
		s.userMu.Lock()
		set := s.userIndex[toStore.UserID]
		if set == nil {
			set = make(map[string]struct{})
			s.userIndex[toStore.UserID] = set
		}
		set[data.ID] = struct{}{}
		s.userMu.Unlock()

		// Also persist user session index inside KV backend for multi-instance visibility
		var remoteIDs []string
		if uRaw, ok, _ := s.kvGet(ctx, s.userKey(toStore.UserID)); ok && uRaw != "" {
			_ = json.Unmarshal([]byte(uRaw), &remoteIDs)
		}
		if !slices.Contains(remoteIDs, data.ID) {
			remoteIDs = append(remoteIDs, data.ID)
			if uBytes, err := json.Marshal(remoteIDs); err == nil {
				_ = s.kvSet(ctx, s.userKey(toStore.UserID), string(uBytes), 24*time.Hour)
			}
		}
	}
	return nil
}

// Delete removes id from the KV backend and records a revocation tombstone.
func (s *KVStore) Delete(ctx context.Context, id string) error {
	if !isValidHexSessionID(id) {
		return nil
	}
	if s.atomicKV != nil {
		return s.deleteAtomic(ctx, id)
	}
	if err := s.kvSet(ctx, s.revKey(id), "1", defaultTombstoneTTL); err != nil {
		return err
	}
	return s.kvDel(ctx, s.prefix+id)
}

// CleanupExpired is a no-op for TTL-managed KV stores.
func (s *KVStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	return 0, nil
}

// ListByUser returns all active sessions for userID in the KVStore across instances.
func (s *KVStore) ListByUser(ctx context.Context, userID string) ([]Data, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	if s.atomicKV != nil {
		return s.listByUserAtomic(ctx, userID)
	}
	idMap := make(map[string]struct{})
	s.userMu.RLock()
	for id := range s.userIndex[userID] {
		idMap[id] = struct{}{}
	}
	s.userMu.RUnlock()

	if uRaw, ok, err := s.kvGet(ctx, s.userKey(userID)); err != nil {
		return nil, err
	} else if ok && uRaw != "" {
		var remoteIDs []string
		if json.Unmarshal([]byte(uRaw), &remoteIDs) == nil {
			for _, id := range remoteIDs {
				idMap[id] = struct{}{}
			}
		}
	}

	var out []Data
	var activeIDs []string
	for id := range idMap {
		d, err := s.Load(ctx, id)
		if err != nil {
			if errors.Is(err, ErrStoreUnavailable) {
				return nil, err
			}
			continue
		}
		if d != nil && d.UserID == userID {
			out = append(out, *d)
			activeIDs = append(activeIDs, id)
		}
	}
	if uBytes, err := json.Marshal(activeIDs); err == nil {
		_ = s.kvSet(ctx, s.userKey(userID), string(uBytes), 24*time.Hour)
	}
	slices.SortFunc(out, func(a, b Data) int {
		return b.LastActiveAt.Compare(a.LastActiveAt)
	})
	return out, nil
}

// DeleteByUser deletes all sessions for userID except exceptID.
func (s *KVStore) DeleteByUser(ctx context.Context, userID string, exceptID string) (int, error) {
	list, err := s.ListByUser(ctx, userID)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, d := range list {
		if exceptID != "" && d.ID == exceptID {
			continue
		}
		if err := s.Delete(ctx, d.ID); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// ============================================================================
// 4. Stateless AES-256-GCM Encrypted Cookie Codec with HKDF-SHA256 & Rotation
// ============================================================================

// EncryptedCookieCodec seals and opens stateless AES-256-GCM encrypted session cookies
// with HKDF-SHA256 key derivation and fallback key rotation.
type EncryptedCookieCodec struct {
	primary   cipher.AEAD
	fallbacks []cipher.AEAD
	nowFn     func() time.Time
}

// NewEncryptedCookieCodec initializes an AES-256-GCM cookie cipher from primarySecret and optional previousSecrets.
func NewEncryptedCookieCodec(primarySecret []byte, previousSecrets ...[]byte) (*EncryptedCookieCodec, error) {
	primaryAEAD, err := deriveSessionAEAD(primarySecret)
	if err != nil {
		return nil, err
	}
	var fbs []cipher.AEAD
	for _, prev := range previousSecrets {
		if len(prev) == 0 {
			continue
		}
		fb, err := deriveSessionAEAD(prev)
		if err != nil {
			return nil, err
		}
		fbs = append(fbs, fb)
	}
	return &EncryptedCookieCodec{
		primary:   primaryAEAD,
		fallbacks: fbs,
		nowFn:     func() time.Time { return time.Now().UTC() },
	}, nil
}

func deriveSessionAEAD(secret []byte) (cipher.AEAD, error) {
	if len(secret) < 16 {
		return nil, errors.New("session: secret must be at least 16 bytes")
	}
	key, err := hkdf.Key(sha256.New, secret, nil, "rawgo-session-aes-256-gcm", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Encode encrypts and authenticates data with cookieName as AAD.
func (c *EncryptedCookieCodec) Encode(cookieName string, data *Data) (string, error) {
	if data == nil {
		return "", ErrInvalidSessionID
	}
	rawJSON, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, c.primary.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.primary.Seal(nonce, nonce, rawJSON, []byte(cookieName))
	encoded := base64.RawURLEncoding.EncodeToString(sealed)
	if len(encoded) > maxCookieBytes {
		return "", ErrCookieTooLarge
	}
	return encoded, nil
}

// Decode decrypts and verifies an encrypted cookie value with cookieName as AAD.
// Returns (data, matchedPrimary, error).
func (c *EncryptedCookieCodec) Decode(cookieName, cookieValue string) (*Data, bool, error) {
	if len(cookieValue) == 0 || len(cookieValue) > maxCookieBytes*2 {
		return nil, false, ErrInvalidSessionID
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookieValue)
	if err != nil {
		return nil, false, ErrInvalidSessionID
	}
	ns := c.primary.NonceSize()
	if len(raw) < ns+c.primary.Overhead() {
		return nil, false, ErrInvalidSessionID
	}
	nonce := raw[:ns]
	ciphertext := raw[ns:]
	aad := []byte(cookieName)

	var plain []byte
	matchedPrimary := false
	if p, err := c.primary.Open(nil, nonce, ciphertext, aad); err == nil {
		plain = p
		matchedPrimary = true
	} else {
		for _, fb := range c.fallbacks {
			if p, err := fb.Open(nil, nonce, ciphertext, aad); err == nil {
				plain = p
				break
			}
		}
	}
	if plain == nil {
		return nil, false, ErrInvalidSessionID
	}
	var d Data
	if err := json.Unmarshal(plain, &d); err != nil {
		return nil, false, ErrInvalidSessionID
	}
	if !isValidHexSessionID(d.ID) {
		return nil, false, ErrInvalidSessionID
	}
	now := time.Now().UTC()
	if c.nowFn != nil {
		now = c.nowFn().UTC()
	}
	if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
		return nil, false, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	return &d, matchedPrimary, nil
}
