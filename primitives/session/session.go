// Package session provides high-performance server-side and stateless encrypted-cookie
// HTTP session management (`rawgo-session`) with 32-shard in-memory storage, L1-cached
// atomic file persistence, pluggable KV/Redis backing, compile-time generic values,
// multi-device user session control, fingerprint binding, and step-up authentication
// using only the Go standard library.
package session

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrSessionNotFound indicates the session does not exist or has expired.
	ErrSessionNotFound = errors.New("session: not found or expired")
	// ErrInvalidSessionID indicates a malformed or tampered session identifier.
	ErrInvalidSessionID = errors.New("session: invalid session identifier")
	// ErrSessionFingerprintMismatch indicates the request User-Agent or IP prefix
	// did not match the fingerprint bound to the session.
	ErrSessionFingerprintMismatch = errors.New("session: client fingerprint mismatch")
	// ErrCookieTooLarge indicates an encrypted stateless session cookie exceeds the 4096-byte RFC 6265 budget.
	ErrCookieTooLarge = errors.New("session: encrypted cookie payload exceeds 4096 bytes")
	// ErrRecentAuthRequired indicates step-up re-authentication is required for a sensitive operation.
	ErrRecentAuthRequired = errors.New("session: recent authentication required")
)

const (
	numMemoryShards   = 32
	memoryShardMask   = numMemoryShards - 1
	maxCookieBytes    = 4096
)

// FlashMessage is a one-time notification message stored in the session across a redirect.
type FlashMessage struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Data represents the persisted state of a session.
type Data struct {
	ID           string            `json:"id"`
	UserID       string            `json:"user_id,omitempty"`
	Values       map[string]string `json:"values"`
	Flashes      []FlashMessage    `json:"flashes,omitempty"`
	FlashBag     map[string]string `json:"flash_bag,omitempty"`
	OldInput     map[string]string `json:"old_input,omitempty"`
	ClientIP     string            `json:"client_ip,omitempty"`
	UserAgent    string            `json:"user_agent,omitempty"`
	DeviceName   string            `json:"device_name,omitempty"`
	AuthAt       time.Time         `json:"auth_at,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	LastActiveAt time.Time         `json:"last_active_at"`
	ExpiresAt    time.Time         `json:"expires_at"`
}

// DeviceSession summarizes an active user session for multi-device security dashboards.
type DeviceSession struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	ClientIP     string    `json:"client_ip"`
	UserAgent    string    `json:"user_agent"`
	DeviceName   string    `json:"device_name"`
	CreatedAt    time.Time `json:"created_at"`
	LastActiveAt time.Time `json:"last_active_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Current      bool      `json:"current"`
}

// Store persists and retrieves server-side session data.
type Store interface {
	Load(ctx context.Context, id string) (*Data, error)
	Save(ctx context.Context, data *Data) error
	Delete(ctx context.Context, id string) error
	CleanupExpired(ctx context.Context, now time.Time) (int, error)
}

// UserSessionStore is an optional extension implemented by stores that index sessions by UserID
// for O(1) multi-device listing and bulk revocation.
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

func generateSessionID() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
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

// ============================================================================
// Pillar 1: 32-Shard MemoryStore, L1-Cached FileStore, KVStore & EncryptedCookieStore
// ============================================================================

type memoryShard struct {
	mu       sync.RWMutex
	sessions map[string]Data
}

// MemoryStore is a 32-shard concurrency-safe in-memory session Store with an inverted UserID index.
type MemoryStore struct {
	shards    [numMemoryShards]memoryShard
	userMu    sync.RWMutex
	userIndex map[string]map[string]struct{} // userID -> set of sessionIDs
}

// NewMemoryStore creates an empty 32-shard MemoryStore.
func NewMemoryStore() *MemoryStore {
	m := &MemoryStore{
		userIndex: make(map[string]map[string]struct{}),
	}
	for i := 0; i < numMemoryShards; i++ {
		m.shards[i].sessions = make(map[string]Data)
	}
	return m
}

func (m *MemoryStore) shardFor(id string) *memoryShard {
	return &m.shards[fnv32(id)&memoryShardMask]
}

// Load retrieves a session by id if present and not expired.
func (m *MemoryStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	sh := m.shardFor(id)
	sh.mu.RLock()
	d, ok := sh.sessions[id]
	sh.mu.RUnlock()
	if !ok {
		return nil, ErrSessionNotFound
	}
	if !time.Now().UTC().Before(d.ExpiresAt) {
		_ = m.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	return cloneData(&d), nil
}

// Save stores a copy of data in its shard and updates the UserID index.
func (m *MemoryStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	cloned := *cloneData(data)
	sh := m.shardFor(data.ID)

	sh.mu.Lock()
	prev, hadPrev := sh.sessions[data.ID]
	sh.sessions[data.ID] = cloned
	sh.mu.Unlock()

	if (hadPrev && prev.UserID != cloned.UserID) || cloned.UserID != "" {
		m.userMu.Lock()
		if hadPrev && prev.UserID != "" && prev.UserID != cloned.UserID {
			if set := m.userIndex[prev.UserID]; set != nil {
				delete(set, data.ID)
				if len(set) == 0 {
					delete(m.userIndex, prev.UserID)
				}
			}
		}
		if cloned.UserID != "" {
			set := m.userIndex[cloned.UserID]
			if set == nil {
				set = make(map[string]struct{})
				m.userIndex[cloned.UserID] = set
			}
			set[data.ID] = struct{}{}
		}
		m.userMu.Unlock()
	}
	return nil
}

// Delete removes id from its shard and cleans up the UserID index.
func (m *MemoryStore) Delete(ctx context.Context, id string) error {
	if !isValidHexSessionID(id) {
		return nil
	}
	sh := m.shardFor(id)
	sh.mu.Lock()
	prev, ok := sh.sessions[id]
	if ok {
		delete(sh.sessions, id)
	}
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

// CleanupExpired purges all expired sessions across all 32 shards and returns the count removed.
func (m *MemoryStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	removed := 0
	var expiredUsers [][2]string
	for i := 0; i < numMemoryShards; i++ {
		sh := &m.shards[i]
		sh.mu.Lock()
		for id, d := range sh.sessions {
			if !now.Before(d.ExpiresAt) {
				delete(sh.sessions, id)
				removed++
				if d.UserID != "" {
					expiredUsers = append(expiredUsers, [2]string{d.UserID, id})
				}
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

	now := time.Now().UTC()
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

// FileStore persists sessions as atomic JSON files inside a dedicated directory,
// accelerated by an in-memory 32-shard write-through L1 cache.
type FileStore struct {
	mu  sync.RWMutex
	dir string
	l1  *MemoryStore
}

// NewFileStore initializes a durable FileStore rooted at dir and preloads active sessions into its L1 cache.
func NewFileStore(dir string) (*FileStore, error) {
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("session: create store dir: %w", err)
	}
	fs := &FileStore{
		dir: cleanDir,
		l1:  NewMemoryStore(),
	}
	// Warm L1 cache from existing session files on startup so ListByUser works immediately after restart
	now := time.Now().UTC()
	if entries, err := os.ReadDir(cleanDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasPrefix(entry.Name(), "sess_") || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(cleanDir, entry.Name()))
			if err != nil {
				continue
			}
			var d Data
			if err := json.Unmarshal(raw, &d); err == nil && isValidHexSessionID(d.ID) && now.Before(d.ExpiresAt) {
				if d.Values == nil {
					d.Values = make(map[string]string)
				}
				_ = fs.l1.Save(context.Background(), &d)
			}
		}
	}
	return fs, nil
}

func (fs *FileStore) pathForID(id string) (string, error) {
	if !isValidHexSessionID(id) {
		return "", ErrInvalidSessionID
	}
	return filepath.Join(fs.dir, "sess_"+id+".json"), nil
}

// Load reads and validates a session from the L1 cache or falls back to disk.
func (fs *FileStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	if d, err := fs.l1.Load(ctx, id); err == nil && d != nil {
		return d, nil
	}
	p, err := fs.pathForID(id)
	if err != nil {
		return nil, err
	}
	fs.mu.RLock()
	raw, err := os.ReadFile(p)
	fs.mu.RUnlock()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	var d Data
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, ErrSessionNotFound
	}
	if !time.Now().UTC().Before(d.ExpiresAt) {
		_ = fs.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	_ = fs.l1.Save(ctx, &d)
	return cloneData(&d), nil
}

// Save atomically writes the session data to disk and updates the L1 cache.
func (fs *FileStore) Save(ctx context.Context, data *Data) error {
	if data == nil {
		return ErrInvalidSessionID
	}
	p, err := fs.pathForID(data.ID)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	fs.mu.Lock()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		fs.mu.Unlock()
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		fs.mu.Unlock()
		return err
	}
	fs.mu.Unlock()

	return fs.l1.Save(ctx, data)
}

// Delete removes the session from the L1 cache and disk.
func (fs *FileStore) Delete(ctx context.Context, id string) error {
	p, err := fs.pathForID(id)
	if err != nil {
		return err
	}
	_ = fs.l1.Delete(ctx, id)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// CleanupExpired scans both L1 and the store directory and removes expired session files.
func (fs *FileStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	_, _ = fs.l1.CleanupExpired(ctx, now)
	fs.mu.Lock()
	defer fs.mu.Unlock()
	entries, err := os.ReadDir(fs.dir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "sess_") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		fullPath := filepath.Join(fs.dir, entry.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var d Data
		if err := json.Unmarshal(raw, &d); err != nil || !now.Before(d.ExpiresAt) {
			if os.Remove(fullPath) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// ListByUser returns all non-expired sessions for userID.
func (fs *FileStore) ListByUser(ctx context.Context, userID string) ([]Data, error) {
	return fs.l1.ListByUser(ctx, userID)
}

// DeleteByUser deletes all sessions belonging to userID except exceptID.
func (fs *FileStore) DeleteByUser(ctx context.Context, userID string, exceptID string) (int, error) {
	sessions, err := fs.l1.ListByUser(ctx, userID)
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

// KVBackend defines the minimal interface for backing sessions with an in-memory or networked KV store
// (such as rawgo-redis or rawgo-cache) without introducing cross-primitive module dependencies.
type KVBackend interface {
	Get(key string) (string, bool)
	Set(key, val string, ttl time.Duration)
	Del(keys ...string) int
}

// KVStore adapts any KVBackend into a full session Store + UserSessionStore.
type KVStore struct {
	kv        KVBackend
	prefix    string
	userMu    sync.RWMutex
	userIndex map[string]map[string]struct{}
}

// NewKVStore creates a session Store backed by kv with key namespace prefix (default "rawgo:sess:").
func NewKVStore(kv KVBackend, prefix string) *KVStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "rawgo:sess:"
	}
	return &KVStore{
		kv:        kv,
		prefix:    prefix,
		userIndex: make(map[string]map[string]struct{}),
	}
}

// Load retrieves a session from the KVBackend.
func (s *KVStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	raw, ok := s.kv.Get(s.prefix + id)
	if !ok || raw == "" {
		return nil, ErrSessionNotFound
	}
	var d Data
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, ErrSessionNotFound
	}
	if !time.Now().UTC().Before(d.ExpiresAt) {
		_ = s.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	return &d, nil
}

// Save writes data into the KVBackend with TTL derived from data.ExpiresAt.
func (s *KVStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	ttl := time.Until(data.ExpiresAt)
	if ttl <= 0 {
		ttl = time.Second
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	s.kv.Set(s.prefix+data.ID, string(raw), ttl)
	if data.UserID != "" {
		s.userMu.Lock()
		set := s.userIndex[data.UserID]
		if set == nil {
			set = make(map[string]struct{})
			s.userIndex[data.UserID] = set
		}
		set[data.ID] = struct{}{}
		s.userMu.Unlock()
	}
	return nil
}

// Delete removes id from the KVBackend.
func (s *KVStore) Delete(ctx context.Context, id string) error {
	if !isValidHexSessionID(id) {
		return nil
	}
	s.kv.Del(s.prefix + id)
	return nil
}

// CleanupExpired is a no-op for TTL-managed KV stores, pruning only stale userIndex references.
func (s *KVStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	return 0, nil
}

// ListByUser returns all active sessions for userID in the KVStore.
func (s *KVStore) ListByUser(ctx context.Context, userID string) ([]Data, error) {
	s.userMu.RLock()
	set := s.userIndex[userID]
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	s.userMu.RUnlock()

	var out []Data
	for _, id := range ids {
		if d, err := s.Load(ctx, id); err == nil && d != nil && d.UserID == userID {
			out = append(out, *d)
		}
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
		_ = s.Delete(ctx, d.ID)
		deleted++
	}
	return deleted, nil
}

// EncryptedCookieCodec seals and opens stateless AES-256-GCM encrypted session cookies
// with HKDF-SHA256 key derivation and fallback key rotation.
type EncryptedCookieCodec struct {
	primary   cipher.AEAD
	fallbacks []cipher.AEAD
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
	return &EncryptedCookieCodec{primary: primaryAEAD, fallbacks: fbs}, nil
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
	if !time.Now().UTC().Before(d.ExpiresAt) {
		return nil, false, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	return &d, matchedPrimary, nil
}

// ============================================================================
// Pillar 2: Session State, Compile-Time Generics, Typed Helpers & Flash Bags
// ============================================================================

// Session represents the active request's session state.
type Session struct {
	mu        sync.Mutex
	manager   *Manager
	data      *Data
	dirty     bool
	destroyed bool
	isNew     bool
}

// ID returns the session ID.
func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.ID
}

// UserID returns the authenticated UserID bound to the session, or "".
func (s *Session) UserID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.UserID
}

// SetUserID binds a UserID to the session, stamps AuthAt if empty, and marks the session dirty.
func (s *Session) SetUserID(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.UserID = userID
	if userID != "" && s.data.AuthAt.IsZero() {
		s.data.AuthAt = time.Now().UTC()
	}
	s.dirty = true
}

// Get retrieves a string value by key.
func (s *Session) Get(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Values[key]
}

// Has reports whether key exists in the session values.
func (s *Session) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data.Values[key]
	return ok
}

// Keys returns all keys currently stored in the session.
func (s *Session) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.data.Values))
	for k := range s.data.Values {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Set writes a key/value pair into the session.
func (s *Session) Set(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Values == nil {
		s.data.Values = make(map[string]string)
	}
	s.data.Values[key] = value
	s.dirty = true
}

// Pull retrieves a string value by key and deletes it from the session in one atomic step.
func (s *Session) Pull(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	val, ok := s.data.Values[key]
	if ok {
		delete(s.data.Values, key)
		s.dirty = true
	}
	return val
}

// DeleteKey removes key from the session values.
func (s *Session) DeleteKey(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Values, key)
	s.dirty = true
}

// GetInt retrieves an integer value by key, or returns def if missing/invalid.
func (s *Session) GetInt(key string, def int) int {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

// SetInt stores an integer value under key.
func (s *Session) SetInt(key string, val int) {
	s.Set(key, strconv.Itoa(val))
}

// GetBool retrieves a boolean value by key, or returns def if missing/invalid.
func (s *Session) GetBool(key string, def bool) bool {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return def
	}
	return b
}

// SetBool stores a boolean value under key.
func (s *Session) SetBool(key string, val bool) {
	s.Set(key, strconv.FormatBool(val))
}

// GetFloat64 retrieves a float64 value by key, or returns def if missing/invalid.
func (s *Session) GetFloat64(key string, def float64) float64 {
	raw := s.Get(key)
	if raw == "" {
		return def
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return def
	}
	return f
}

// SetFloat64 stores a float64 value under key.
func (s *Session) SetFloat64(key string, val float64) {
	s.Set(key, strconv.FormatFloat(val, 'g', -1, 64))
}

// Increment atomically adds delta to an integer counter stored at key and returns the new value.
func (s *Session) Increment(key string, delta int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Values == nil {
		s.data.Values = make(map[string]string)
	}
	cur, _ := strconv.ParseInt(s.data.Values[key], 10, 64)
	next := cur + delta
	s.data.Values[key] = strconv.FormatInt(next, 10)
	s.dirty = true
	return next
}

// Decrement atomically subtracts delta from an integer counter stored at key and returns the new value.
func (s *Session) Decrement(key string, delta int64) int64 {
	return s.Increment(key, -delta)
}

// GetTyped retrieves and JSON-decodes a strongly-typed value T from the session.
func GetTyped[T any](s *Session, key string) (T, bool) {
	var zero T
	if s == nil {
		return zero, false
	}
	raw := s.Get(key)
	if raw == "" {
		return zero, false
	}
	var out T
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return zero, false
	}
	return out, true
}

// SetTyped JSON-encodes and stores a strongly-typed value T in the session.
func SetTyped[T any](s *Session, key string, val T) error {
	if s == nil {
		return errors.New("session: nil Session")
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	s.Set(key, string(raw))
	return nil
}

// PullTyped retrieves, JSON-decodes, and deletes a strongly-typed value T from the session in one atomic step.
func PullTyped[T any](s *Session, key string) (T, bool) {
	var zero T
	if s == nil {
		return zero, false
	}
	raw := s.Pull(key)
	if raw == "" {
		return zero, false
	}
	var out T
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return zero, false
	}
	return out, true
}

// RememberTyped returns the existing typed value at key or computes and stores it via fn.
func RememberTyped[T any](s *Session, key string, fn func() (T, error)) (T, error) {
	if existing, ok := GetTyped[T](s, key); ok {
		return existing, nil
	}
	val, err := fn()
	if err != nil {
		var zero T
		return zero, err
	}
	if err := SetTyped(s, key, val); err != nil {
		var zero T
		return zero, err
	}
	return val, nil
}

// AddFlash appends a one-time FlashMessage to the session.
func (s *Session) AddFlash(kind, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Flashes = append(s.data.Flashes, FlashMessage{Kind: kind, Message: message})
	s.dirty = true
}

// PopFlashes returns and clears all queued flash messages.
func (s *Session) PopFlashes() []FlashMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.Flashes) == 0 {
		return nil
	}
	out := make([]FlashMessage, len(s.data.Flashes))
	copy(out, s.data.Flashes)
	s.data.Flashes = nil
	s.dirty = true
	return out
}

// FlashValue stores a named one-time flash key/value pair across the next redirect.
func (s *Session) FlashValue(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.FlashBag == nil {
		s.data.FlashBag = make(map[string]string)
	}
	s.data.FlashBag[key] = value
	s.dirty = true
}

// PopFlashValue retrieves and deletes a named one-time flash value by key.
func (s *Session) PopFlashValue(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.FlashBag) == 0 {
		return "", false
	}
	val, ok := s.data.FlashBag[key]
	if ok {
		delete(s.data.FlashBag, key)
		s.dirty = true
	}
	return val, ok
}

// FlashInput stores sanitized form input values across a redirect (PRG pattern).
func (s *Session) FlashInput(input map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.OldInput = make(map[string]string, len(input))
	for k, v := range input {
		s.data.OldInput[k] = v
	}
	s.dirty = true
}

// PopOldInput retrieves and clears flashed form input values.
func (s *Session) PopOldInput() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.OldInput) == 0 {
		return nil
	}
	out := make(map[string]string, len(s.data.OldInput))
	for k, v := range s.data.OldInput {
		out[k] = v
	}
	s.data.OldInput = nil
	s.dirty = true
	return out
}

// SetDeviceName sets a human-readable device label (e.g. "MacBook Pro · Chrome") on the session.
func (s *Session) SetDeviceName(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.DeviceName = strings.TrimSpace(name)
	s.dirty = true
}

// DeviceInfo returns the session's current DeviceSession metadata snapshot.
func (s *Session) DeviceInfo() DeviceSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return DeviceSession{
		ID:           s.data.ID,
		UserID:       s.data.UserID,
		ClientIP:     s.data.ClientIP,
		UserAgent:    s.data.UserAgent,
		DeviceName:   s.data.DeviceName,
		CreatedAt:    s.data.CreatedAt,
		LastActiveAt: s.data.LastActiveAt,
		ExpiresAt:    s.data.ExpiresAt,
		Current:      true,
	}
}

// MarkAuthenticatedNow stamps the current UTC time as the session's step-up authentication time.
func (s *Session) MarkAuthenticatedNow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.AuthAt = time.Now().UTC()
	s.dirty = true
}

// AuthTime returns the timestamp when primary/step-up authentication was last verified.
func (s *Session) AuthTime() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.AuthAt
}

// IsRecentlyAuthenticated reports whether the session was authenticated within maxAge.
func (s *Session) IsRecentlyAuthenticated(maxAge time.Duration) bool {
	s.mu.Lock()
	authAt := s.data.AuthAt
	s.mu.Unlock()
	if authAt.IsZero() || maxAge <= 0 {
		return false
	}
	return time.Since(authAt) <= maxAge
}

// DestroyOtherSessions revokes all other active sessions belonging to the same UserID while keeping s alive.
func (s *Session) DestroyOtherSessions(ctx context.Context) (int, error) {
	s.mu.Lock()
	uid := s.data.UserID
	sid := s.data.ID
	mgr := s.manager
	s.mu.Unlock()
	if uid == "" || mgr == nil {
		return 0, nil
	}
	return mgr.DestroyOtherUserSessions(ctx, uid, sid)
}

// Regenerate rotates the session ID to prevent session fixation attacks (e.g. upon login),
// deleting the old session record from the backing Store immediately.
func (s *Session) Regenerate(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldID := s.data.ID
	if oldID != "" && !s.isNew && s.manager != nil && s.manager.store != nil {
		_ = s.manager.store.Delete(ctx, oldID)
	}
	newID, err := generateSessionID()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	s.data.ID = newID
	s.data.CreatedAt = now
	s.data.LastActiveAt = now
	s.data.AuthAt = now
	if s.manager != nil {
		s.data.ExpiresAt = s.manager.computeExpiry(now, now)
		s.manager.regeneratedTotal.Add(1)
	}
	s.dirty = true
	s.destroyed = false
	s.isNew = true
	return nil
}

// Destroy invalidates the session, deletes it from the backing Store, and marks the cookie for removal.
func (s *Session) Destroy(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldID := s.data.ID
	s.data.Values = make(map[string]string)
	s.data.Flashes = nil
	s.data.FlashBag = nil
	s.data.OldInput = nil
	s.data.UserID = ""
	s.destroyed = true
	s.dirty = true
	if s.manager != nil {
		s.manager.destroyedTotal.Add(1)
		if oldID != "" && s.manager.store != nil {
			return s.manager.store.Delete(ctx, oldID)
		}
	}
	return nil
}

type ctxKey int

const sessionCtxKey ctxKey = 1

// FromContext retrieves the active *Session from ctx, or returns nil.
func FromContext(ctx context.Context) *Session {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(sessionCtxKey).(*Session)
	return s
}

// WithSession attaches s to ctx.
func WithSession(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey, s)
}

// ============================================================================
// Pillar 3 & Pillar 4: Manager, Multi-Device Control, Fingerprint Guard & Stats
// ============================================================================

// Options configures a session Manager.
type Options struct {
	Store              Store
	Secret             []byte
	PreviousSecrets    [][]byte
	CookieName         string
	IdleTimeout        time.Duration
	AbsoluteLifetime   time.Duration
	TouchInterval      time.Duration // Optional minimum interval before rewriting unmodified active sessions
	SecureCookie       bool
	SameSite           http.SameSite
	StatelessCookie    bool // If true, stores encrypted session state directly inside an AES-256-GCM cookie
	BindUserAgent      bool // If true, binds session to client User-Agent header
	BindIPPrefix       bool // If true, binds session to client /24 (IPv4) or /48 (IPv6) network prefix
	MaxSessionsPerUser int  // If > 0, evicts oldest session(s) when a user exceeds this concurrent device count
}

// SessionStats reports live operational telemetry from the session Manager.
type SessionStats struct {
	CreatedTotal        uint64
	RegeneratedTotal    uint64
	DestroyedTotal      uint64
	ExpiredCleanedTotal uint64
	FingerprintRejects  uint64
}

// Manager coordinates session loading, cookie signing/encryption, multi-device limits,
// client fingerprint verification, expiration, and HTTP middleware.
type Manager struct {
	store              Store
	secret             []byte
	previousSecrets    [][]byte
	cookieCodec        *EncryptedCookieCodec
	statelessCookie    bool
	cookieName         string
	idleTimeout        time.Duration
	absoluteLifetime   time.Duration
	touchInterval      time.Duration
	secureCookie       bool
	sameSite           http.SameSite
	bindUserAgent      bool
	bindIPPrefix       bool
	maxSessionsPerUser int

	createdTotal        atomic.Uint64
	regeneratedTotal    atomic.Uint64
	destroyedTotal      atomic.Uint64
	expiredCleanedTotal atomic.Uint64
	fingerprintRejects  atomic.Uint64
}

// NewManager creates a session Manager.
func NewManager(opts Options) (*Manager, error) {
	if len(opts.Secret) < 16 {
		return nil, errors.New("session: secret must be at least 16 bytes")
	}
	store := opts.Store
	if store == nil && !opts.StatelessCookie {
		store = NewMemoryStore()
	}
	cookieName := opts.CookieName
	if cookieName == "" {
		cookieName = "rawgo_sid"
	}
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = 2 * time.Hour
	}
	abs := opts.AbsoluteLifetime
	if abs <= 0 {
		abs = 24 * time.Hour
	}
	sameSite := opts.SameSite
	if sameSite == 0 {
		sameSite = http.SameSiteLaxMode
	}
	key := make([]byte, len(opts.Secret))
	copy(key, opts.Secret)
	var prevKeys [][]byte
	for _, prev := range opts.PreviousSecrets {
		if len(prev) == 0 {
			continue
		}
		if len(prev) < 16 {
			return nil, errors.New("session: previous secret must be at least 16 bytes")
		}
		cp := make([]byte, len(prev))
		copy(cp, prev)
		prevKeys = append(prevKeys, cp)
	}

	var codec *EncryptedCookieCodec
	if opts.StatelessCookie {
		var err error
		codec, err = NewEncryptedCookieCodec(key, prevKeys...)
		if err != nil {
			return nil, err
		}
	}

	return &Manager{
		store:              store,
		secret:             key,
		previousSecrets:    prevKeys,
		cookieCodec:        codec,
		statelessCookie:    opts.StatelessCookie,
		cookieName:         cookieName,
		idleTimeout:        idle,
		absoluteLifetime:   abs,
		touchInterval:      opts.TouchInterval,
		secureCookie:       opts.SecureCookie,
		sameSite:           sameSite,
		bindUserAgent:      opts.BindUserAgent,
		bindIPPrefix:       opts.BindIPPrefix,
		maxSessionsPerUser: opts.MaxSessionsPerUser,
	}, nil
}

// Store returns the underlying session Store.
func (m *Manager) Store() Store {
	return m.store
}

// Stats returns a live snapshot of session lifecycle counters.
func (m *Manager) Stats() SessionStats {
	return SessionStats{
		CreatedTotal:        m.createdTotal.Load(),
		RegeneratedTotal:    m.regeneratedTotal.Load(),
		DestroyedTotal:      m.destroyedTotal.Load(),
		ExpiredCleanedTotal: m.expiredCleanedTotal.Load(),
		FingerprintRejects:  m.fingerprintRejects.Load(),
	}
}

// StartGC starts a background garbage-collection goroutine that periodically purges expired sessions
// from the backing Store until ctx is cancelled.
func (m *Manager) StartGC(ctx context.Context, interval time.Duration) {
	if m.store == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if removed, err := m.store.CleanupExpired(ctx, now.UTC()); err == nil && removed > 0 {
					m.expiredCleanedTotal.Add(uint64(removed))
				}
			}
		}
	}()
}

// ListUserSessions lists all active sessions belonging to userID (requires a Store implementing UserSessionStore).
func (m *Manager) ListUserSessions(ctx context.Context, userID string, currentSessionID ...string) ([]DeviceSession, error) {
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return nil, nil
	}
	curID := ""
	if len(currentSessionID) > 0 {
		curID = currentSessionID[0]
	}
	rawList, err := ust.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceSession, len(rawList))
	for i, d := range rawList {
		out[i] = DeviceSession{
			ID:           d.ID,
			UserID:       d.UserID,
			ClientIP:     d.ClientIP,
			UserAgent:    d.UserAgent,
			DeviceName:   d.DeviceName,
			CreatedAt:    d.CreatedAt,
			LastActiveAt: d.LastActiveAt,
			ExpiresAt:    d.ExpiresAt,
			Current:      curID != "" && d.ID == curID,
		}
	}
	return out, nil
}

// DestroyUserSessions revokes all active sessions for userID across all devices.
func (m *Manager) DestroyUserSessions(ctx context.Context, userID string) (int, error) {
	return m.DestroyOtherUserSessions(ctx, userID, "")
}

// DestroyOtherUserSessions revokes all active sessions for userID except keepSessionID.
func (m *Manager) DestroyOtherUserSessions(ctx context.Context, userID, keepSessionID string) (int, error) {
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return 0, nil
	}
	n, err := ust.DeleteByUser(ctx, userID, keepSessionID)
	if n > 0 {
		m.destroyedTotal.Add(uint64(n))
	}
	return n, err
}

func (m *Manager) enforceMaxSessionsPerUser(ctx context.Context, userID, currentID string) {
	if m.maxSessionsPerUser <= 0 || userID == "" {
		return
	}
	ust, ok := m.store.(UserSessionStore)
	if !ok || ust == nil {
		return
	}
	sessions, err := ust.ListByUser(ctx, userID)
	if err != nil || len(sessions) <= m.maxSessionsPerUser {
		return
	}
	// sessions are sorted newest LastActiveAt first; evict oldest beyond maxSessionsPerUser
	for i := m.maxSessionsPerUser; i < len(sessions); i++ {
		if sessions[i].ID == currentID {
			continue
		}
		if err := m.store.Delete(ctx, sessions[i].ID); err == nil {
			m.destroyedTotal.Add(1)
		}
	}
}

func (m *Manager) computeExpiry(createdAt, now time.Time) time.Time {
	idleExp := now.Add(m.idleTimeout)
	absExp := createdAt.Add(m.absoluteLifetime)
	if absExp.Before(idleExp) {
		return absExp
	}
	return idleExp
}

func signCookieValueWithKey(key []byte, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	var sum [32]byte
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(sum[:0]))
	return id + "." + sig
}

func (m *Manager) signCookieValue(id string) string {
	return signCookieValueWithKey(m.secret, id)
}

func (m *Manager) verifyCookieValue(cookieVal string) (string, bool, bool) {
	dot := strings.IndexByte(cookieVal, '.')
	if dot <= 0 || dot == len(cookieVal)-1 {
		return "", false, false
	}
	id := cookieVal[:dot]
	if !isValidHexSessionID(id) {
		return "", false, false
	}
	expected := m.signCookieValue(id)
	if subtle.ConstantTimeCompare([]byte(cookieVal), []byte(expected)) == 1 {
		return id, true, true
	}
	for _, prevKey := range m.previousSecrets {
		prevExpected := signCookieValueWithKey(prevKey, id)
		if subtle.ConstantTimeCompare([]byte(cookieVal), []byte(prevExpected)) == 1 {
			return id, false, true
		}
	}
	return "", false, false
}

func extractClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func ipSubnetPrefix(rawIP string) string {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return rawIP
	}
	if v4 := ip.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	v6 := ip.To16()
	if v6 != nil {
		return hex.EncodeToString(v6[:6]) + "::/48"
	}
	return rawIP
}

func inferDeviceName(ua string) string {
	uaLower := strings.ToLower(ua)
	var osName string
	switch {
	case strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad"):
		osName = "iOS"
	case strings.Contains(uaLower, "mac os") || strings.Contains(uaLower, "macintosh"):
		osName = "macOS"
	case strings.Contains(uaLower, "android"):
		osName = "Android"
	case strings.Contains(uaLower, "windows"):
		osName = "Windows"
	case strings.Contains(uaLower, "linux"):
		osName = "Linux"
	default:
		osName = "Device"
	}
	var browser string
	switch {
	case strings.Contains(uaLower, "edg/"):
		browser = "Edge"
	case strings.Contains(uaLower, "chrome/") || strings.Contains(uaLower, "crios/"):
		browser = "Chrome"
	case strings.Contains(uaLower, "firefox/"):
		browser = "Firefox"
	case strings.Contains(uaLower, "safari/"):
		browser = "Safari"
	default:
		browser = "Client"
	}
	return osName + " · " + browser
}

func (m *Manager) verifyFingerprint(data *Data, r *http.Request) bool {
	if r == nil || data == nil {
		return true
	}
	if m.bindUserAgent && data.UserAgent != "" {
		reqUA := strings.TrimSpace(r.UserAgent())
		if subtle.ConstantTimeCompare([]byte(data.UserAgent), []byte(reqUA)) != 1 {
			return false
		}
	}
	if m.bindIPPrefix && data.ClientIP != "" {
		expectedPrefix := ipSubnetPrefix(data.ClientIP)
		actualPrefix := ipSubnetPrefix(extractClientIP(r))
		if subtle.ConstantTimeCompare([]byte(expectedPrefix), []byte(actualPrefix)) != 1 {
			return false
		}
	}
	return true
}

func (m *Manager) newBlankSession(r *http.Request) (*Session, error) {
	id, err := generateSessionID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var clientIP, ua, devName string
	if r != nil {
		clientIP = extractClientIP(r)
		ua = strings.TrimSpace(r.UserAgent())
		if ua != "" {
			devName = inferDeviceName(ua)
		}
	}
	m.createdTotal.Add(1)
	return &Session{
		manager: m,
		isNew:   true,
		data: &Data{
			ID:           id,
			Values:       make(map[string]string),
			ClientIP:     clientIP,
			UserAgent:    ua,
			DeviceName:   devName,
			CreatedAt:    now,
			LastActiveAt: now,
			ExpiresAt:    m.computeExpiry(now, now),
		},
	}, nil
}

// LoadRequest loads an existing valid session from r or initializes a fresh session.
func (m *Manager) LoadRequest(r *http.Request) (*Session, error) {
	if ck, err := r.Cookie(m.cookieName); err == nil && ck.Value != "" {
		if m.statelessCookie && m.cookieCodec != nil {
			if data, matchedPrimary, err := m.cookieCodec.Decode(m.cookieName, ck.Value); err == nil {
				now := time.Now().UTC()
				if now.Before(data.CreatedAt.Add(m.absoluteLifetime)) {
					if !m.verifyFingerprint(data, r) {
						m.fingerprintRejects.Add(1)
						return m.newBlankSession(r)
					}
					data.LastActiveAt = now
					data.ExpiresAt = m.computeExpiry(data.CreatedAt, now)
					return &Session{
						manager: m,
						data:    data,
						dirty:   !matchedPrimary,
						isNew:   false,
					}, nil
				}
			}
			return m.newBlankSession(r)
		}

		if id, matchedPrimary, ok := m.verifyCookieValue(ck.Value); ok && m.store != nil {
			if data, err := m.store.Load(r.Context(), id); err == nil {
				now := time.Now().UTC()
				absDeadline := data.CreatedAt.Add(m.absoluteLifetime)
				if now.Before(absDeadline) {
					if !m.verifyFingerprint(data, r) {
						m.fingerprintRejects.Add(1)
						_ = m.store.Delete(r.Context(), id)
						return m.newBlankSession(r)
					}
					prevActive := data.LastActiveAt
					data.LastActiveAt = now
					data.ExpiresAt = m.computeExpiry(data.CreatedAt, now)
					needTouchSave := !matchedPrimary
					if m.touchInterval > 0 && now.Sub(prevActive) >= m.touchInterval {
						needTouchSave = true
					} else if m.touchInterval == 0 {
						// Preserve legacy touch-on-load persistence when TouchInterval is 0
						_ = m.store.Save(r.Context(), data)
					}
					return &Session{
						manager: m,
						data:    data,
						dirty:   needTouchSave,
						isNew:   false,
					}, nil
				}
				_ = m.store.Delete(r.Context(), id)
			}
		}
	}
	return m.newBlankSession(r)
}

// Commit saves any session changes to the store and writes the Set-Cookie header to w.
func (m *Manager) Commit(ctx context.Context, w http.ResponseWriter, s *Session) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.destroyed {
		http.SetCookie(w, &http.Cookie{
			Name:     m.cookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   m.secureCookie,
			SameSite: m.sameSite,
		})
		s.dirty = false
		return nil
	}

	if !s.dirty && s.isNew {
		// Avoid creating empty session files/cookies for anonymous untouched requests
		return nil
	}

	if !s.dirty && !s.isNew {
		return nil
	}

	now := time.Now().UTC()
	s.data.LastActiveAt = now
	s.data.ExpiresAt = m.computeExpiry(s.data.CreatedAt, now)

	var cookieValue string
	if m.statelessCookie && m.cookieCodec != nil {
		encVal, err := m.cookieCodec.Encode(m.cookieName, s.data)
		if err != nil {
			return err
		}
		cookieValue = encVal
	} else {
		if err := m.store.Save(ctx, s.data); err != nil {
			return err
		}
		if s.data.UserID != "" && m.maxSessionsPerUser > 0 {
			m.enforceMaxSessionsPerUser(ctx, s.data.UserID, s.data.ID)
		}
		cookieValue = m.signCookieValue(s.data.ID)
	}

	maxAge := int(time.Until(s.data.ExpiresAt).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    cookieValue,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   m.secureCookie,
		SameSite: m.sameSite,
	})
	s.dirty = false
	s.isNew = false
	return nil
}

type commitWriter struct {
	http.ResponseWriter
	ctx       context.Context
	manager   *Manager
	session   *Session
	committed bool
}

func (cw *commitWriter) commitOnce() {
	if !cw.committed {
		cw.committed = true
		_ = cw.manager.Commit(cw.ctx, cw.ResponseWriter, cw.session)
	}
}

func (cw *commitWriter) WriteHeader(code int) {
	cw.commitOnce()
	cw.ResponseWriter.WriteHeader(code)
}

func (cw *commitWriter) Write(b []byte) (int, error) {
	cw.commitOnce()
	return cw.ResponseWriter.Write(b)
}

func (cw *commitWriter) Flush() {
	cw.commitOnce()
	if f, ok := cw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (cw *commitWriter) Unwrap() http.ResponseWriter {
	return cw.ResponseWriter
}

// Middleware loads the session for each request and automatically commits any changes
// before response headers are sent.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, err := m.LoadRequest(r)
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		ctx := WithSession(r.Context(), sess)
		cw := &commitWriter{
			ResponseWriter: w,
			ctx:            ctx,
			manager:        m,
			session:        sess,
		}
		next.ServeHTTP(cw, r.WithContext(ctx))
		cw.commitOnce()
	})
}

// RequireRecentAuthMiddleware enforces that the current session has been authenticated within maxAge
// (Step-Up / Sudo mode). If not, it invokes onStepUpRequired (or returns 403 Forbidden if nil).
func (m *Manager) RequireRecentAuthMiddleware(maxAge time.Duration, onStepUpRequired http.HandlerFunc) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess := FromContext(r.Context())
			if sess == nil || sess.UserID() == "" {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if !sess.IsRecentlyAuthenticated(maxAge) {
				if onStepUpRequired != nil {
					onStepUpRequired(w, r)
					return
				}
				http.Error(w, "Forbidden: recent authentication required", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
