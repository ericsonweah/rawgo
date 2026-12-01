package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const maxDistributedCASRetries = 32

// AtomicKVBackend extends ContextKVBackend with atomic compare-and-swap, create-if-absent,
// monotonic integer increment, and set-membership operations so KVStore enforces true
// cross-node optimistic concurrency control (CAS), O(1) fleet security epoch increments,
// and race-free multi-device user session indexing across distributed app instances.
type AtomicKVBackend interface {
	ContextKVBackend
	SetNXContext(ctx context.Context, key, val string, ttl time.Duration) (bool, error)
	CompareAndSwapContext(ctx context.Context, key, expectedVal, nextVal string, ttl time.Duration) (bool, error)
	IncrContext(ctx context.Context, key string, ttl time.Duration) (uint64, error)
	SetAddContext(ctx context.Context, key string, members []string, ttl time.Duration) error
	SetRemContext(ctx context.Context, key string, members ...string) error
	SetMembersContext(ctx context.Context, key string) ([]string, error)
}

func (s *KVStore) userSetKey(userID string) string {
	return s.prefix + "uset:" + userID
}

func (s *KVStore) saveAtomic(ctx context.Context, data *Data) error {
	expectedVer := data.loadedVersion
	if expectedVer == 0 && data.Version > 0 && !data.allowCreate {
		expectedVer = data.Version
	}

	key := s.prefix + data.ID
	for attempt := 0; attempt < maxDistributedCASRetries; attempt++ {
		if revRaw, ok, err := s.kvGet(ctx, s.revKey(data.ID)); err != nil {
			return err
		} else if ok && revRaw != "" {
			return ErrSessionRevoked
		}

		existingRaw, hadPrev, err := s.kvGet(ctx, key)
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

		ttl := toStore.ExpiresAt.Sub(s.now())
		if ttl <= 0 {
			ttl = time.Second
		}
		rawBytes, err := json.Marshal(&toStore)
		if err != nil {
			return err
		}
		rawStr := string(rawBytes)

		var committed bool
		if !hadPrev {
			created, nxErr := s.atomicKV.SetNXContext(ctx, key, rawStr, ttl)
			if nxErr != nil {
				return fmt.Errorf("%w: %v", ErrStoreUnavailable, nxErr)
			}
			committed = created
		} else {
			swapped, casErr := s.atomicKV.CompareAndSwapContext(ctx, key, existingRaw, rawStr, ttl)
			if casErr != nil {
				return fmt.Errorf("%w: %v", ErrStoreUnavailable, casErr)
			}
			committed = swapped
		}

		if !committed {
			if revRaw, ok, revErr := s.kvGet(ctx, s.revKey(data.ID)); revErr != nil {
				return revErr
			} else if ok && revRaw != "" {
				return ErrSessionRevoked
			}
			if data.policy == ConcurrencyStrictVersion && expectedVer > 0 {
				return ErrSessionConflict
			}
			continue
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

			_ = s.atomicKV.SetAddContext(ctx, s.userSetKey(toStore.UserID), []string{data.ID}, 24*time.Hour)
		}
		return nil
	}
	if data.policy == ConcurrencyStrictVersion {
		return ErrSessionConflict
	}
	return fmt.Errorf("%w: exceeded %d atomic CAS retries for session", ErrStoreUnavailable, maxDistributedCASRetries)
}

func (s *KVStore) deleteAtomic(ctx context.Context, id string) error {
	var prevUserID string
	if existingRaw, ok, err := s.kvGet(ctx, s.prefix+id); err == nil && ok && existingRaw != "" {
		var prev Data
		if json.Unmarshal([]byte(existingRaw), &prev) == nil {
			prevUserID = prev.UserID
		}
	}
	if err := s.kvSet(ctx, s.revKey(id), "1", defaultTombstoneTTL); err != nil {
		return err
	}
	if err := s.kvDel(ctx, s.prefix+id); err != nil {
		return err
	}
	if prevUserID != "" {
		s.userMu.Lock()
		delete(s.userIndex[prevUserID], id)
		s.userMu.Unlock()
		_ = s.atomicKV.SetRemContext(ctx, s.userSetKey(prevUserID), id)
	}
	return nil
}

func (s *KVStore) listByUserAtomic(ctx context.Context, userID string) ([]Data, error) {
	idMap := make(map[string]struct{})
	s.userMu.RLock()
	for id := range s.userIndex[userID] {
		idMap[id] = struct{}{}
	}
	s.userMu.RUnlock()

	members, err := s.atomicKV.SetMembersContext(ctx, s.userSetKey(userID))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	for _, id := range members {
		if isValidHexSessionID(id) {
			idMap[id] = struct{}{}
		}
	}
	// Also inspect legacy JSON array key if populated during rolling upgrades.
	if uRaw, ok, gErr := s.kvGet(ctx, s.userKey(userID)); gErr == nil && ok && uRaw != "" {
		var legacyIDs []string
		if json.Unmarshal([]byte(uRaw), &legacyIDs) == nil {
			for _, id := range legacyIDs {
				if isValidHexSessionID(id) {
					idMap[id] = struct{}{}
				}
			}
		}
	}

	var out []Data
	var staleIDs []string
	for id := range idMap {
		d, lErr := s.Load(ctx, id)
		if lErr != nil {
			if errors.Is(lErr, ErrStoreUnavailable) {
				return nil, lErr
			}
			staleIDs = append(staleIDs, id)
			continue
		}
		if d != nil && d.UserID == userID {
			out = append(out, *d)
		} else {
			staleIDs = append(staleIDs, id)
		}
	}
	if len(staleIDs) > 0 {
		_ = s.atomicKV.SetRemContext(ctx, s.userSetKey(userID), staleIDs...)
	}
	slices.SortFunc(out, func(a, b Data) int {
		return b.LastActiveAt.Compare(a.LastActiveAt)
	})
	return out, nil
}

func (s *KVStore) bumpUserSecurityEpochAtomic(ctx context.Context, uid string) (uint64, error) {
	next, err := s.atomicKV.IncrContext(ctx, s.epochKey(uid), defaultSecurityEpochKVTTL)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	return next, nil
}

// ============================================================================
// 5. Relational SQLStore (*database/sql.DB) with Cross-Node Optimistic CAS
// ============================================================================

// SQLDialect specifies the parameter placeholder syntax for SQLStore queries.
type SQLDialect string

const (
	// SQLDialectQuestion uses "?" positional parameter placeholders (SQLite, MySQL, MariaDB).
	SQLDialectQuestion SQLDialect = "?"
	// SQLDialectDollar uses "$1, $2, ..." numbered parameter placeholders (PostgreSQL).
	SQLDialectDollar SQLDialect = "$"
)

// SQLStoreOptions configures SQLStore table naming, placeholder dialect, and clock injection.
type SQLStoreOptions struct {
	// TablePrefix prepends table names (<prefix>sessions, <prefix>session_revocations, <prefix>session_epochs).
	// Defaults to "rawgo_". Must match ^[a-zA-Z_][a-zA-Z0-9_]*$ (max 64 characters).
	TablePrefix string
	// Dialect selects "?" (default) or "$1" parameter placeholders.
	Dialect SQLDialect
	// SkipSchemaInit skips automatic CREATE TABLE IF NOT EXISTS / CREATE INDEX IF NOT EXISTS DDL.
	SkipSchemaInit bool
	// TombstoneTTL controls how long deleted/regenerated session IDs remain tombstoned (default 24h).
	TombstoneTTL time.Duration
	// Now overrides UTC wall clock for deterministic testing.
	Now func() time.Time
}

// SQLStore persists sessions in any standard library *sql.DB (pure-Go SQLite, PostgreSQL, MySQL)
// using vendor-neutral parameterized SQL and database-level optimistic version CAS
// (UPDATE ... WHERE id = ? AND version = ?) for multi-process and multi-node deployments.
type SQLStore struct {
	db              *sql.DB
	dialect         SQLDialect
	sessionsTable   string
	revocationsTbl  string
	epochsTable     string
	tombstoneTTL    time.Duration
	nowFnVal        atomic.Value // holds func() time.Time
}

var (
	_ Store              = (*SQLStore)(nil)
	_ UserSessionStore   = (*SQLStore)(nil)
	_ SecurityEpochStore = (*SQLStore)(nil)
)

type sqlNowWrapper struct {
	fn func() time.Time
}

// NewSQLStore initializes a relational session Store backed by db.
// The caller retains ownership of db and is responsible for closing it on shutdown.
func NewSQLStore(ctx context.Context, db *sql.DB, opts ...SQLStoreOptions) (*SQLStore, error) {
	if db == nil {
		return nil, errors.New("session: sql.DB must not be nil")
	}
	var cfg SQLStoreOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	prefix := strings.TrimSpace(cfg.TablePrefix)
	if prefix == "" {
		prefix = "rawgo_"
	}
	if !isValidSQLTablePrefix(prefix) {
		return nil, fmt.Errorf("session: invalid SQL table prefix %q (must match ^[a-zA-Z_][a-zA-Z0-9_]*$)", prefix)
	}
	dialect := cfg.Dialect
	if dialect == "" {
		dialect = SQLDialectQuestion
	}
	if dialect != SQLDialectQuestion && dialect != SQLDialectDollar {
		return nil, fmt.Errorf("session: unsupported SQLDialect %q", dialect)
	}
	tombTTL := cfg.TombstoneTTL
	if tombTTL <= 0 {
		tombTTL = defaultTombstoneTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	st := &SQLStore{
		db:             db,
		dialect:        dialect,
		sessionsTable:  prefix + "sessions",
		revocationsTbl: prefix + "session_revocations",
		epochsTable:    prefix + "session_epochs",
		tombstoneTTL:   tombTTL,
	}
	st.nowFnVal.Store(sqlNowWrapper{fn: nowFn})

	if !cfg.SkipSchemaInit {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := st.InitSchema(ctx); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func isValidSQLTablePrefix(prefix string) bool {
	if len(prefix) == 0 || len(prefix) > 64 {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}

func (s *SQLStore) setNowFunc(fn func() time.Time) {
	if fn != nil {
		s.nowFnVal.Store(sqlNowWrapper{fn: fn})
	}
}

func (s *SQLStore) now() time.Time {
	if v, ok := s.nowFnVal.Load().(sqlNowWrapper); ok && v.fn != nil {
		return v.fn().UTC()
	}
	return time.Now().UTC()
}

func (s *SQLStore) bind(q string) string {
	if s.dialect != SQLDialectDollar {
		return q
	}
	var b strings.Builder
	b.Grow(len(q) + 16)
	idx := 1
	for i := 0; i < len(q); i++ {
		if q[i] == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(idx))
			idx++
		} else {
			b.WriteByte(q[i])
		}
	}
	return b.String()
}

func isTransientSQLBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "busy") ||
		strings.Contains(msg, "deadlock") ||
		strings.Contains(msg, "could not serialize")
}

// InitSchema creates the sessions, revocations, and security-epoch tables and indexes if absent.
func (s *SQLStore) InitSchema(ctx context.Context) error {
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			version BIGINT NOT NULL,
			payload TEXT NOT NULL,
			last_active_unix_ns BIGINT NOT NULL,
			expires_unix_ns BIGINT NOT NULL,
			abs_expires_unix_ns BIGINT NOT NULL
		)`, s.sessionsTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_user_id ON %s (user_id)`, s.sessionsTable, s.sessionsTable),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS idx_%s_expires ON %s (expires_unix_ns)`, s.sessionsTable, s.sessionsTable),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id TEXT PRIMARY KEY,
			expires_unix_ns BIGINT NOT NULL
		)`, s.revocationsTbl),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			user_id TEXT PRIMARY KEY,
			epoch BIGINT NOT NULL
		)`, s.epochsTable),
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%w: schema init failed: %v", ErrStoreUnavailable, err)
		}
	}
	return nil
}

func (s *SQLStore) checkRevoked(ctx context.Context, id string, nowNs int64) (bool, error) {
	q := s.bind(fmt.Sprintf(`SELECT expires_unix_ns FROM %s WHERE id = ?`, s.revocationsTbl))
	var expNs int64
	err := s.db.QueryRowContext(ctx, q, id).Scan(&expNs)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if nowNs < expNs {
		return true, nil
	}
	delQ := s.bind(fmt.Sprintf(`DELETE FROM %s WHERE id = ? AND expires_unix_ns <= ?`, s.revocationsTbl))
	_, _ = s.db.ExecContext(ctx, delQ, id, nowNs)
	return false, nil
}

// Load retrieves a session by ID from SQLStore, enforcing revocation tombstones and TTL deadlines.
func (s *SQLStore) Load(ctx context.Context, id string) (*Data, error) {
	if !isValidHexSessionID(id) {
		return nil, ErrInvalidSessionID
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := s.now()
	revoked, err := s.checkRevoked(ctx, id, now.UnixNano())
	if err != nil {
		return nil, err
	}
	if revoked {
		return nil, ErrSessionNotFound
	}

	q := s.bind(fmt.Sprintf(`SELECT version, payload FROM %s WHERE id = ?`, s.sessionsTable))
	var ver uint64
	var raw string
	if err := s.db.QueryRowContext(ctx, q, id).Scan(&ver, &raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	var d Data
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, ErrSessionNotFound
	}
	if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
		_ = s.Delete(ctx, id)
		return nil, ErrSessionNotFound
	}
	if d.Values == nil {
		d.Values = make(map[string]string)
	}
	d.Version = ver
	d.loadedVersion = ver
	return &d, nil
}

// Save writes data to SQLStore using database-level optimistic version CAS
// (INSERT or UPDATE ... WHERE id = ? AND version = ?) so concurrent app instances
// either merge deltas cleanly (ConcurrencyLastWriteWins) or reject stale writes (ConcurrencyStrictVersion).
func (s *SQLStore) Save(ctx context.Context, data *Data) error {
	if data == nil || !isValidHexSessionID(data.ID) {
		return ErrInvalidSessionID
	}
	if ctx == nil {
		ctx = context.Background()
	}

	expectedVer := data.loadedVersion
	if expectedVer == 0 && data.Version > 0 && !data.allowCreate {
		expectedVer = data.Version
	}

	selQ := s.bind(fmt.Sprintf(`SELECT version, payload FROM %s WHERE id = ?`, s.sessionsTable))
	insQ := s.bind(fmt.Sprintf(`INSERT INTO %s (id, user_id, version, payload, last_active_unix_ns, expires_unix_ns, abs_expires_unix_ns) VALUES (?, ?, ?, ?, ?, ?, ?)`, s.sessionsTable))
	updQ := s.bind(fmt.Sprintf(`UPDATE %s SET user_id = ?, version = ?, payload = ?, last_active_unix_ns = ?, expires_unix_ns = ?, abs_expires_unix_ns = ? WHERE id = ? AND version = ?`, s.sessionsTable))

	for attempt := 0; attempt < maxDistributedCASRetries; attempt++ {
		now := s.now()
		revoked, err := s.checkRevoked(ctx, data.ID, now.UnixNano())
		if err != nil {
			if isTransientSQLBusyError(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return err
		}
		if revoked {
			return ErrSessionRevoked
		}

		var prevVer uint64
		var existingRaw string
		hadPrev := false
		qErr := s.db.QueryRowContext(ctx, selQ, data.ID).Scan(&prevVer, &existingRaw)
		if qErr == nil {
			hadPrev = true
		} else if !errors.Is(qErr, sql.ErrNoRows) {
			if isTransientSQLBusyError(qErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, qErr)
		}

		var prev Data
		if hadPrev {
			if json.Unmarshal([]byte(existingRaw), &prev) != nil {
				hadPrev = false
			} else {
				prev.Version = prevVer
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

		rawBytes, mErr := json.Marshal(&toStore)
		if mErr != nil {
			return mErr
		}
		absNs := int64(0)
		if !toStore.AbsoluteExpiresAt.IsZero() {
			absNs = toStore.AbsoluteExpiresAt.UTC().UnixNano()
		}
		lastActiveNs := toStore.LastActiveAt.UTC().UnixNano()
		expNs := toStore.ExpiresAt.UTC().UnixNano()

		if !hadPrev {
			_, iErr := s.db.ExecContext(ctx, insQ,
				toStore.ID,
				toStore.UserID,
				int64(toStore.Version),
				string(rawBytes),
				lastActiveNs,
				expNs,
				absNs,
			)
			if iErr == nil {
				syncCallerDataAfterSave(data, &toStore)
				return nil
			}
			if isTransientSQLBusyError(iErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			// Another node may have inserted the same ID concurrently; re-check existence/tombstone.
			if revAfter, _ := s.checkRevoked(ctx, data.ID, s.now().UnixNano()); revAfter {
				return ErrSessionRevoked
			}
			var checkVer uint64
			if cErr := s.db.QueryRowContext(ctx, s.bind(fmt.Sprintf(`SELECT version FROM %s WHERE id = ?`, s.sessionsTable)), data.ID).Scan(&checkVer); cErr == nil {
				if data.policy == ConcurrencyStrictVersion {
					return ErrSessionConflict
				}
				continue
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, iErr)
		}

		res, uErr := s.db.ExecContext(ctx, updQ,
			toStore.UserID,
			int64(toStore.Version),
			string(rawBytes),
			lastActiveNs,
			expNs,
			absNs,
			toStore.ID,
			int64(prev.Version),
		)
		if uErr != nil {
			if isTransientSQLBusyError(uErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, uErr)
		}
		affected, rErr := res.RowsAffected()
		if rErr != nil {
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, rErr)
		}
		if affected == 1 {
			syncCallerDataAfterSave(data, &toStore)
			return nil
		}

		// CAS missed: either concurrent update bumped version or concurrent Delete tombstoned it.
		if revAfter, _ := s.checkRevoked(ctx, data.ID, s.now().UnixNano()); revAfter {
			return ErrSessionRevoked
		}
		if data.policy == ConcurrencyStrictVersion && expectedVer > 0 {
			return ErrSessionConflict
		}
	}

	if data.policy == ConcurrencyStrictVersion {
		return ErrSessionConflict
	}
	return fmt.Errorf("%w: exceeded %d SQL optimistic CAS retries", ErrStoreUnavailable, maxDistributedCASRetries)
}

// Delete removes id from SQLStore and records a durable revocation tombstone.
func (s *SQLStore) Delete(ctx context.Context, id string) error {
	if !isValidHexSessionID(id) {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	expNs := s.now().Add(s.tombstoneTTL).UnixNano()
	updTombQ := s.bind(fmt.Sprintf(`UPDATE %s SET expires_unix_ns = ? WHERE id = ?`, s.revocationsTbl))
	insTombQ := s.bind(fmt.Sprintf(`INSERT INTO %s (id, expires_unix_ns) VALUES (?, ?)`, s.revocationsTbl))
	delSessQ := s.bind(fmt.Sprintf(`DELETE FROM %s WHERE id = ?`, s.sessionsTable))

	for attempt := 0; attempt < 8; attempt++ {
		res, err := s.db.ExecContext(ctx, updTombQ, expNs, id)
		if err != nil {
			if isTransientSQLBusyError(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			if _, iErr := s.db.ExecContext(ctx, insTombQ, id, expNs); iErr != nil {
				if isTransientSQLBusyError(iErr) {
					time.Sleep(time.Duration(attempt+1) * time.Millisecond)
					continue
				}
				// Concurrent Delete may have inserted tombstone row first; update once more.
				_, _ = s.db.ExecContext(ctx, updTombQ, expNs, id)
			}
		}
		if _, dErr := s.db.ExecContext(ctx, delSessQ, id); dErr != nil {
			if isTransientSQLBusyError(dErr) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, dErr)
		}
		return nil
	}
	return fmt.Errorf("%w: failed to delete session after retries", ErrStoreUnavailable)
}

// CleanupExpired reaps expired session rows and expired revocation tombstones.
func (s *SQLStore) CleanupExpired(ctx context.Context, now time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = s.now()
	}
	nowNs := now.UTC().UnixNano()
	delSessQ := s.bind(fmt.Sprintf(`DELETE FROM %s WHERE expires_unix_ns <= ? OR (abs_expires_unix_ns > 0 AND abs_expires_unix_ns <= ?)`, s.sessionsTable))
	res, err := s.db.ExecContext(ctx, delSessQ, nowNs, nowNs)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	reaped, _ := res.RowsAffected()

	delTombQ := s.bind(fmt.Sprintf(`DELETE FROM %s WHERE expires_unix_ns <= ?`, s.revocationsTbl))
	_, _ = s.db.ExecContext(ctx, delTombQ, nowNs)
	return int(reaped), nil
}

// ListByUser returns all active sessions belonging to userID ordered newest-active first.
func (s *SQLStore) ListByUser(ctx context.Context, userID string) ([]Data, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	q := s.bind(fmt.Sprintf(`SELECT id, version, payload FROM %s WHERE user_id = ? ORDER BY last_active_unix_ns DESC`, s.sessionsTable))
	rows, err := s.db.QueryContext(ctx, q, uid)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	type rawRow struct {
		id      string
		version uint64
		payload string
	}
	var fetched []rawRow
	for rows.Next() {
		var r rawRow
		if err := rows.Scan(&r.id, &r.version, &r.payload); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		fetched = append(fetched, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	_ = rows.Close()

	now := s.now()
	nowNs := now.UnixNano()
	var out []Data
	for _, r := range fetched {
		revoked, revErr := s.checkRevoked(ctx, r.id, nowNs)
		if revErr != nil {
			return nil, revErr
		}
		if revoked {
			continue
		}
		var d Data
		if json.Unmarshal([]byte(r.payload), &d) != nil {
			continue
		}
		if !now.Before(d.ExpiresAt) || (!d.AbsoluteExpiresAt.IsZero() && !now.Before(d.AbsoluteExpiresAt)) {
			_ = s.Delete(ctx, r.id)
			continue
		}
		if d.UserID != uid {
			continue
		}
		if d.Values == nil {
			d.Values = make(map[string]string)
		}
		d.Version = r.version
		d.loadedVersion = r.version
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Data) int {
		return b.LastActiveAt.Compare(a.LastActiveAt)
	})
	return out, nil
}

// DeleteByUser deletes and tombstones all active sessions for userID except exceptID.
func (s *SQLStore) DeleteByUser(ctx context.Context, userID string, exceptID string) (int, error) {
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

// GetUserSecurityEpoch reads the current monotonic SecurityEpoch for userID from SQLStore (0 if unset).
func (s *SQLStore) GetUserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	q := s.bind(fmt.Sprintf(`SELECT epoch FROM %s WHERE user_id = ?`, s.epochsTable))
	var ep int64
	err := s.db.QueryRowContext(ctx, q, uid).Scan(&ep)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if ep < 0 {
		return 0, nil
	}
	return uint64(ep), nil
}

// BumpUserSecurityEpoch atomically increments and persists the monotonic SecurityEpoch for userID
// across concurrent database writers using optimistic version CAS on the epoch row.
func (s *SQLStore) BumpUserSecurityEpoch(ctx context.Context, userID string) (uint64, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return 0, errors.New("session: userID must not be empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	selQ := s.bind(fmt.Sprintf(`SELECT epoch FROM %s WHERE user_id = ?`, s.epochsTable))
	insQ := s.bind(fmt.Sprintf(`INSERT INTO %s (user_id, epoch) VALUES (?, ?)`, s.epochsTable))
	updQ := s.bind(fmt.Sprintf(`UPDATE %s SET epoch = ? WHERE user_id = ? AND epoch = ?`, s.epochsTable))

	for attempt := 0; attempt < maxDistributedCASRetries*2; attempt++ {
		var cur int64
		err := s.db.QueryRowContext(ctx, selQ, uid).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			if _, iErr := s.db.ExecContext(ctx, insQ, uid, int64(1)); iErr == nil {
				return 1, nil
			} else if isTransientSQLBusyError(iErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
			}
			continue
		}
		if err != nil {
			if isTransientSQLBusyError(err) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}

		next := cur + 1
		res, uErr := s.db.ExecContext(ctx, updQ, next, uid, cur)
		if uErr != nil {
			if isTransientSQLBusyError(uErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return 0, fmt.Errorf("%w: %v", ErrStoreUnavailable, uErr)
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return uint64(next), nil
		}
	}
	return 0, fmt.Errorf("%w: exceeded SQL security epoch CAS retries", ErrStoreUnavailable)
}
