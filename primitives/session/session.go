// Package session provides server-side HTTP session management with HMAC-signed
// cookies, durable file and memory stores, idle and absolute expiration, session
// fixation regeneration, revocation, and one-time flash messages using only the
// Go standard library.
package session

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	// ErrSessionNotFound indicates the session does not exist or has expired.
	ErrSessionNotFound = errors.New("session: not found or expired")
	// ErrInvalidSessionID indicates a malformed or tampered session identifier.
	ErrInvalidSessionID = errors.New("session: invalid session identifier")
)

// FlashMessage is a one-time notification message stored in the session across a redirect.
type FlashMessage struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Data represents the persisted server-side state of a session.
type Data struct {
	ID           string            `json:"id"`
	UserID       string            `json:"user_id,omitempty"`
	Values       map[string]string `json:"values"`
	Flashes      []FlashMessage    `json:"flashes,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	LastActiveAt time.Time         `json:"last_active_at"`
	ExpiresAt    time.Time         `json:"expires_at"`
}

// Store persists and retrieves server-side session data.
type Store interface {
	Load(ctx context.Context, id string) (*Data, error)
	Save(ctx context.Context, data *Data) error
	Delete(ctx context.Context, id string) error
	CleanupExpired(ctx context.Context, now time.Time) (int, error)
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

// MemoryStore is a concurrency-safe in-memory session Store.
type MemoryStore struct {
	mu       sync.RWMutex
	sessions map[string]Data
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		sessions: make(map[string]Data),
	}
}

// Load retrieves a session by id if present and not expired.
func (m *MemoryStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	m.mu.RLock()
	d, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrSessionNotFound
	}
	if !time.Now().UTC().Before(d.ExpiresAt) {
		_ = m.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	return cloneData(&d), nil
}

// Save stores a copy of data in memory.
func (m *MemoryStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[data.ID] = *cloneData(data)
	return nil
}

// Delete removes id from memory.
func (m *MemoryStore) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

// CleanupExpired purges all expired sessions and returns the count removed.
func (m *MemoryStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for id, d := range m.sessions {
		if !now.Before(d.ExpiresAt) {
			delete(m.sessions, id)
			removed++
		}
	}
	return removed, nil
}

func cloneData(d *Data) *Data {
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
	return &cp
}

// FileStore persists sessions as individual atomic JSON files inside a dedicated directory.
type FileStore struct {
	mu  sync.RWMutex
	dir string
}

// NewFileStore initializes a durable FileStore rooted at dir.
func NewFileStore(dir string) (*FileStore, error) {
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("session: create store dir: %w", err)
	}
	return &FileStore{dir: cleanDir}, nil
}

func (fs *FileStore) pathForID(id string) (string, error) {
	if !isValidHexSessionID(id) {
		return "", ErrInvalidSessionID
	}
	return filepath.Join(fs.dir, "sess_"+id+".json"), nil
}

// Load reads and validates a session file from disk.
func (fs *FileStore) Load(ctx context.Context, id string) (*Data, error) {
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
	return &d, nil
}

// Save atomically writes the session data to disk via a temporary file and rename.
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
	defer fs.mu.Unlock()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Delete removes the session file from disk.
func (fs *FileStore) Delete(ctx context.Context, id string) error {
	p, err := fs.pathForID(id)
	if err != nil {
		return err
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// CleanupExpired scans the store directory and removes expired session files.
func (fs *FileStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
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

// SetUserID binds a UserID to the session and marks it dirty.
func (s *Session) SetUserID(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.UserID = userID
	s.dirty = true
}

// Get retrieves a string value by key.
func (s *Session) Get(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Values[key]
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

// DeleteKey removes key from the session values.
func (s *Session) DeleteKey(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Values, key)
	s.dirty = true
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

// Regenerate rotates the session ID to prevent session fixation attacks (e.g. upon login),
// deleting the old session record from the backing Store immediately.
func (s *Session) Regenerate(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldID := s.data.ID
	if oldID != "" && !s.isNew {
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
	s.data.ExpiresAt = s.manager.computeExpiry(now, now)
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
	s.data.UserID = ""
	s.destroyed = true
	s.dirty = true
	if oldID != "" {
		return s.manager.store.Delete(ctx, oldID)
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

// Options configures a session Manager.
type Options struct {
	Store            Store
	Secret           []byte
	PreviousSecrets  [][]byte
	CookieName       string
	IdleTimeout      time.Duration
	AbsoluteLifetime time.Duration
	SecureCookie     bool
	SameSite         http.SameSite
}

// Manager coordinates session loading, cookie signing, expiration, and HTTP middleware.
type Manager struct {
	store            Store
	secret           []byte
	previousSecrets  [][]byte
	cookieName       string
	idleTimeout      time.Duration
	absoluteLifetime time.Duration
	secureCookie     bool
	sameSite         http.SameSite
}

// NewManager creates a session Manager.
func NewManager(opts Options) (*Manager, error) {
	if len(opts.Secret) < 16 {
		return nil, errors.New("session: secret must be at least 16 bytes")
	}
	store := opts.Store
	if store == nil {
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
	return &Manager{
		store:            store,
		secret:           key,
		previousSecrets:  prevKeys,
		cookieName:       cookieName,
		idleTimeout:      idle,
		absoluteLifetime: abs,
		secureCookie:     opts.SecureCookie,
		sameSite:         sameSite,
	}, nil
}

// Store returns the underlying session Store.
func (m *Manager) Store() Store {
	return m.store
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
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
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

func (m *Manager) newBlankSession() (*Session, error) {
	id, err := generateSessionID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &Session{
		manager: m,
		isNew:   true,
		data: &Data{
			ID:           id,
			Values:       make(map[string]string),
			CreatedAt:    now,
			LastActiveAt: now,
			ExpiresAt:    m.computeExpiry(now, now),
		},
	}, nil
}

// LoadRequest loads an existing valid session from r or initializes a fresh session.
func (m *Manager) LoadRequest(r *http.Request) (*Session, error) {
	if ck, err := r.Cookie(m.cookieName); err == nil {
		if id, matchedPrimary, ok := m.verifyCookieValue(ck.Value); ok {
			if data, err := m.store.Load(r.Context(), id); err == nil {
				now := time.Now().UTC()
				absDeadline := data.CreatedAt.Add(m.absoluteLifetime)
				if now.Before(absDeadline) {
					data.LastActiveAt = now
					data.ExpiresAt = m.computeExpiry(data.CreatedAt, now)
					return &Session{
						manager: m,
						data:    data,
						dirty:   !matchedPrimary,
						isNew:   false,
					}, nil
				}
				_ = m.store.Delete(r.Context(), id)
			}
		}
	}
	return m.newBlankSession()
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

	now := time.Now().UTC()
	s.data.LastActiveAt = now
	s.data.ExpiresAt = m.computeExpiry(s.data.CreatedAt, now)
	if err := m.store.Save(ctx, s.data); err != nil {
		return err
	}
	maxAge := int(time.Until(s.data.ExpiresAt).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName,
		Value:    m.signCookieValue(s.data.ID),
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
