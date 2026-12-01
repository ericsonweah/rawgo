package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDistributedLeaseRetentionTTL = 365 * 24 * time.Hour
	maxDistributedLeaseCASRetries       = 32
)

// ============================================================================
// 1. AtomicLeaseKV & KVLeaseCoordinator (Multi-Node Redis/KV Fenced Leases)
// ============================================================================

// AtomicLeaseKV is the minimal zero-dependency compare-and-swap KV contract required
// for linearizable distributed scheduler lease coordination across multiple hosts.
type AtomicLeaseKV interface {
	GetContext(ctx context.Context, key string) (string, bool, error)
	SetNXContext(ctx context.Context, key, val string, ttl time.Duration) (bool, error)
	CompareAndSwapContext(ctx context.Context, key, expectedVal, nextVal string, ttl time.Duration) (bool, error)
}

// KVLeaseOptions configures a distributed [KVLeaseCoordinator].
type KVLeaseOptions struct {
	// KeyPrefix namespaces lease keys in the KV store (defaults to "rawgo:sched:lease:").
	KeyPrefix string
	// OwnerID identifies this scheduler node (auto-generated if empty).
	OwnerID string
	// Clock supplies deterministic or real UTC time (defaults to RealClock{}).
	Clock Clock
	// RetentionTTL sets the underlying KV record TTL so monotonic FencingToken epochs
	// survive long past individual LeaseToken expirations (defaults to 365 days).
	RetentionTTL time.Duration
}

// KVLeaseCoordinator coordinates distributed [OnOneServer] schedules across multiple hosts
// over any [AtomicLeaseKV] backend (such as Redis WATCH/MULTI/EXEC) with strictly monotonic
// FencingToken epochs (1, 2, 3, ...).
type KVLeaseCoordinator struct {
	kv           AtomicLeaseKV
	prefix       string
	ownerID      string
	clock        Clock
	retentionTTL time.Duration
}

var _ LeaseCoordinator = (*KVLeaseCoordinator)(nil)

// NewKVLeaseCoordinator constructs a distributed [KVLeaseCoordinator] backed by kv.
func NewKVLeaseCoordinator(kv AtomicLeaseKV, opts ...KVLeaseOptions) *KVLeaseCoordinator {
	var cfg KVLeaseOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	prefix := strings.TrimSpace(cfg.KeyPrefix)
	if prefix == "" {
		prefix = "rawgo:sched:lease:"
	}
	owner := strings.TrimSpace(cfg.OwnerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = RealClock{}
	}
	ret := cfg.RetentionTTL
	if ret <= 0 {
		ret = defaultDistributedLeaseRetentionTTL
	}
	return &KVLeaseCoordinator{
		kv:           kv,
		prefix:       prefix,
		ownerID:      owner,
		clock:        clk,
		retentionTTL: ret,
	}
}

// WithOwner returns a peer [KVLeaseCoordinator] sharing the same KV backend and prefix under ownerID.
func (c *KVLeaseCoordinator) WithOwner(ownerID string) *KVLeaseCoordinator {
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	return &KVLeaseCoordinator{
		kv:           c.kv,
		prefix:       c.prefix,
		ownerID:      owner,
		clock:        c.clock,
		retentionTTL: c.retentionTTL,
	}
}

// OwnerID returns the coordinator's node owner identifier.
func (c *KVLeaseCoordinator) OwnerID() string { return c.ownerID }

func (c *KVLeaseCoordinator) keyFor(scheduleID string) string {
	return c.prefix + strings.TrimSpace(scheduleID)
}

// Acquire attempts to acquire a fenced distributed lease for scheduleID for duration ttl.
func (c *KVLeaseCoordinator) Acquire(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, false, err
	}
	if c.kv == nil {
		return LeaseToken{}, false, errors.New("scheduler: nil AtomicLeaseKV backend")
	}
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, false, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	key := c.keyFor(scheduleID)

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		raw, exists, err := c.kv.GetContext(ctx, key)
		if err != nil {
			return LeaseToken{}, false, err
		}
		now := c.clock.Now().UTC()

		var next leaseStateEntry
		if exists && strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &next); err != nil {
				return LeaseToken{}, false, fmt.Errorf("%w: decode KV lease %q: %v", ErrCorruptState, scheduleID, err)
			}
			if next.Held && now.Before(next.Token.ExpiresAt) {
				return LeaseToken{}, false, nil
			}
		} else {
			exists = false
		}

		next.Epoch++
		tok := LeaseToken{
			OwnerID:      c.ownerID,
			ScheduleID:   scheduleID,
			OccurrenceID: occurrenceID,
			FenceToken:   next.Epoch,
			FencingToken: next.Epoch,
			ExpiresAt:    now.Add(ttl),
		}
		next.Held = true
		next.Token = tok

		encoded, err := json.Marshal(&next)
		if err != nil {
			return LeaseToken{}, false, err
		}
		if !exists {
			ok, nxErr := c.kv.SetNXContext(ctx, key, string(encoded), c.retentionTTL)
			if nxErr != nil {
				return LeaseToken{}, false, nxErr
			}
			if ok {
				return tok, true, nil
			}
			continue
		}
		swapped, casErr := c.kv.CompareAndSwapContext(ctx, key, raw, string(encoded), c.retentionTTL)
		if casErr != nil {
			return LeaseToken{}, false, casErr
		}
		if swapped {
			return tok, true, nil
		}
	}
	return LeaseToken{}, false, nil
}

// Renew extends an active distributed lease ONLY if token's FencingToken and OwnerID still hold it.
func (c *KVLeaseCoordinator) Renew(ctx context.Context, token LeaseToken, ttl time.Duration) (LeaseToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, err
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	ft := effectiveFencingToken(token)
	key := c.keyFor(token.ScheduleID)

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		raw, exists, err := c.kv.GetContext(ctx, key)
		if err != nil {
			return LeaseToken{}, err
		}
		if !exists || strings.TrimSpace(raw) == "" {
			return LeaseToken{}, fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
		}
		var rec leaseStateEntry
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return LeaseToken{}, fmt.Errorf("%w: %v", ErrCorruptState, err)
		}
		now := c.clock.Now().UTC()
		if !rec.Held || rec.Epoch != ft || rec.Token.OwnerID != token.OwnerID || !now.Before(rec.Token.ExpiresAt) {
			return LeaseToken{}, fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
		}
		rec.Token.ExpiresAt = now.Add(ttl)
		encoded, err := json.Marshal(&rec)
		if err != nil {
			return LeaseToken{}, err
		}
		swapped, casErr := c.kv.CompareAndSwapContext(ctx, key, raw, string(encoded), c.retentionTTL)
		if casErr != nil {
			return LeaseToken{}, casErr
		}
		if swapped {
			return rec.Token, nil
		}
	}
	return LeaseToken{}, fmt.Errorf("%w: exceeded KV lease renew CAS retries", ErrLeaseNotAcquired)
}

// Release relinquishes an active lease ONLY if token's FencingToken and OwnerID match the active epoch.
func (c *KVLeaseCoordinator) Release(ctx context.Context, token LeaseToken) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ft := effectiveFencingToken(token)
	key := c.keyFor(token.ScheduleID)

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		raw, exists, err := c.kv.GetContext(ctx, key)
		if err != nil {
			return err
		}
		if !exists || strings.TrimSpace(raw) == "" {
			return nil
		}
		var rec leaseStateEntry
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return fmt.Errorf("%w: %v", ErrCorruptState, err)
		}
		if !rec.Held {
			return nil
		}
		if rec.Epoch != ft || (token.OwnerID != "" && rec.Token.OwnerID != token.OwnerID) {
			return fmt.Errorf("%w: token=%d current_epoch=%d", ErrStaleFencingToken, ft, rec.Epoch)
		}
		rec.Held = false
		encoded, err := json.Marshal(&rec)
		if err != nil {
			return err
		}
		swapped, casErr := c.kv.CompareAndSwapContext(ctx, key, raw, string(encoded), c.retentionTTL)
		if casErr != nil {
			return casErr
		}
		if swapped {
			return nil
		}
	}
	return fmt.Errorf("%w: exceeded KV lease release CAS retries", ErrStaleFencingToken)
}

// ForcePreempt forcefully revokes any active lease on scheduleID and issues a new lease with an incremented FencingToken.
func (c *KVLeaseCoordinator) ForcePreempt(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, err
	}
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	key := c.keyFor(scheduleID)

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		raw, exists, err := c.kv.GetContext(ctx, key)
		if err != nil {
			return LeaseToken{}, err
		}
		now := c.clock.Now().UTC()
		var next leaseStateEntry
		if exists && strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &next); err != nil {
				return LeaseToken{}, fmt.Errorf("%w: %v", ErrCorruptState, err)
			}
		} else {
			exists = false
		}
		next.Epoch++
		tok := LeaseToken{
			OwnerID:      c.ownerID,
			ScheduleID:   scheduleID,
			OccurrenceID: occurrenceID,
			FenceToken:   next.Epoch,
			FencingToken: next.Epoch,
			ExpiresAt:    now.Add(ttl),
		}
		next.Held = true
		next.Token = tok
		encoded, err := json.Marshal(&next)
		if err != nil {
			return LeaseToken{}, err
		}
		if !exists {
			ok, nxErr := c.kv.SetNXContext(ctx, key, string(encoded), c.retentionTTL)
			if nxErr != nil {
				return LeaseToken{}, nxErr
			}
			if ok {
				return tok, nil
			}
			continue
		}
		swapped, casErr := c.kv.CompareAndSwapContext(ctx, key, raw, string(encoded), c.retentionTTL)
		if casErr != nil {
			return LeaseToken{}, casErr
		}
		if swapped {
			return tok, nil
		}
	}
	return LeaseToken{}, errors.New("scheduler: exceeded ForcePreempt KV CAS retries")
}

// CurrentEpoch returns the highest FencingToken ever issued for scheduleID in the KV store (0 if never acquired).
func (c *KVLeaseCoordinator) CurrentEpoch(ctx context.Context, scheduleID string) (uint64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, exists, err := c.kv.GetContext(ctx, c.keyFor(scheduleID))
	if err != nil || !exists || strings.TrimSpace(raw) == "" {
		return 0, err
	}
	var rec leaseStateEntry
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrCorruptState, err)
	}
	return rec.Epoch, nil
}

// ValidateFencingToken verifies across processes that fencingToken >= the current epoch stored in KV for scheduleID.
func (c *KVLeaseCoordinator) ValidateFencingToken(ctx context.Context, scheduleID string, fencingToken uint64) error {
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if fencingToken == 0 {
		return fmt.Errorf("%w: zero fencing token", ErrStaleFencingToken)
	}
	cur, err := c.CurrentEpoch(ctx, scheduleID)
	if err != nil {
		return err
	}
	if fencingToken < cur {
		return fmt.Errorf("%w: token=%d < current_epoch=%d", ErrStaleFencingToken, fencingToken, cur)
	}
	return nil
}

// ============================================================================
// 2. SQLLeaseCoordinator (*database/sql.DB Multi-Node Fenced Leases)
// ============================================================================

// SQLDialect selects SQL parameter placeholder syntax for [SQLLeaseCoordinator].
type SQLDialect string

const (
	// SQLDialectQuestion uses "?" positional parameter placeholders (SQLite, MySQL, MariaDB).
	SQLDialectQuestion SQLDialect = "?"
	// SQLDialectDollar uses "$1, $2, ..." numbered parameter placeholders (PostgreSQL).
	SQLDialectDollar SQLDialect = "$"
)

// SQLLeaseOptions configures a relational [SQLLeaseCoordinator].
type SQLLeaseOptions struct {
	// TablePrefix prepends "<prefix>scheduler_leases" (default "rawgo_").
	// Must match ^[a-zA-Z_][a-zA-Z0-9_]*$ (max 64 chars).
	TablePrefix string
	// Dialect selects "?" (default) or "$1" parameter placeholders.
	Dialect SQLDialect
	// OwnerID identifies this scheduler node (auto-generated if empty).
	OwnerID string
	// Clock supplies deterministic or real UTC time (defaults to RealClock{}).
	Clock Clock
	// SkipSchemaInit skips automatic CREATE TABLE IF NOT EXISTS DDL.
	SkipSchemaInit bool
}

// SQLLeaseCoordinator coordinates distributed [OnOneServer] schedules across multiple hosts
// over any standard library *sql.DB using vendor-neutral parameterized SQL and database-level
// optimistic epoch CAS (`UPDATE ... WHERE schedule_id = ? AND epoch = ?`).
type SQLLeaseCoordinator struct {
	db      *sql.DB
	dialect SQLDialect
	table   string
	ownerID string
	clock   Clock
}

var _ LeaseCoordinator = (*SQLLeaseCoordinator)(nil)

// NewSQLLeaseCoordinator initializes a relational [SQLLeaseCoordinator] backed by db.
// The caller retains ownership of db and closes it on shutdown.
func NewSQLLeaseCoordinator(ctx context.Context, db *sql.DB, opts ...SQLLeaseOptions) (*SQLLeaseCoordinator, error) {
	if db == nil {
		return nil, errors.New("scheduler: sql.DB must not be nil")
	}
	var cfg SQLLeaseOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	prefix := strings.TrimSpace(cfg.TablePrefix)
	if prefix == "" {
		prefix = "rawgo_"
	}
	if !isValidSQLLeaseIdentifierPrefix(prefix) {
		return nil, fmt.Errorf("%w: invalid SQL table prefix %q", ErrInvalidDefinition, prefix)
	}
	dialect := cfg.Dialect
	if dialect == "" {
		dialect = SQLDialectQuestion
	}
	if dialect != SQLDialectQuestion && dialect != SQLDialectDollar {
		return nil, fmt.Errorf("%w: unsupported SQLDialect %q", ErrInvalidDefinition, dialect)
	}
	owner := strings.TrimSpace(cfg.OwnerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = RealClock{}
	}

	coord := &SQLLeaseCoordinator{
		db:      db,
		dialect: dialect,
		table:   prefix + "scheduler_leases",
		ownerID: owner,
		clock:   clk,
	}
	if !cfg.SkipSchemaInit {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := coord.InitSchema(ctx); err != nil {
			return nil, err
		}
	}
	return coord, nil
}

func isValidSQLLeaseIdentifierPrefix(prefix string) bool {
	if len(prefix) == 0 || len(prefix) > 64 {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		alpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		digit := c >= '0' && c <= '9'
		if i == 0 && !alpha {
			return false
		}
		if !alpha && !digit {
			return false
		}
	}
	return true
}

// WithOwner returns a peer [SQLLeaseCoordinator] sharing the same *sql.DB and table under ownerID.
func (c *SQLLeaseCoordinator) WithOwner(ownerID string) *SQLLeaseCoordinator {
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = randomOwnerHex()
	}
	return &SQLLeaseCoordinator{
		db:      c.db,
		dialect: c.dialect,
		table:   c.table,
		ownerID: owner,
		clock:   c.clock,
	}
}

// OwnerID returns the coordinator's node owner identifier.
func (c *SQLLeaseCoordinator) OwnerID() string { return c.ownerID }

func (c *SQLLeaseCoordinator) bind(q string) string {
	if c.dialect != SQLDialectDollar {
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

func isTransientSQLLeaseBusy(err error) bool {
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

// InitSchema creates the scheduler_leases table if it does not already exist.
func (c *SQLLeaseCoordinator) InitSchema(ctx context.Context) error {
	stmt := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		schedule_id TEXT PRIMARY KEY,
		epoch BIGINT NOT NULL,
		held INTEGER NOT NULL,
		owner_id TEXT NOT NULL,
		occurrence_id TEXT NOT NULL,
		expires_unix_ns BIGINT NOT NULL
	)`, c.table)
	_, err := c.db.ExecContext(ctx, stmt)
	return err
}

// Acquire attempts to acquire a fenced lease in SQL for scheduleID for duration ttl.
func (c *SQLLeaseCoordinator) Acquire(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, false, err
	}
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, false, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	selQ := c.bind(fmt.Sprintf(`SELECT epoch, held, owner_id, occurrence_id, expires_unix_ns FROM %s WHERE schedule_id = ?`, c.table))
	insQ := c.bind(fmt.Sprintf(`INSERT INTO %s (schedule_id, epoch, held, owner_id, occurrence_id, expires_unix_ns) VALUES (?, ?, ?, ?, ?, ?)`, c.table))
	updQ := c.bind(fmt.Sprintf(`UPDATE %s SET epoch = ?, held = ?, owner_id = ?, occurrence_id = ?, expires_unix_ns = ? WHERE schedule_id = ? AND epoch = ?`, c.table))

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		var curEpoch int64
		var heldInt int
		var curOwner, curOcc string
		var expNs int64
		err := c.db.QueryRowContext(ctx, selQ, scheduleID).Scan(&curEpoch, &heldInt, &curOwner, &curOcc, &expNs)
		now := c.clock.Now().UTC()
		expTime := now.Add(ttl)

		if errors.Is(err, sql.ErrNoRows) {
			tok := LeaseToken{
				OwnerID:      c.ownerID,
				ScheduleID:   scheduleID,
				OccurrenceID: occurrenceID,
				FenceToken:   1,
				FencingToken: 1,
				ExpiresAt:    expTime,
			}
			_, iErr := c.db.ExecContext(ctx, insQ, scheduleID, int64(1), 1, c.ownerID, occurrenceID, expTime.UnixNano())
			if iErr == nil {
				return tok, true, nil
			}
			if isTransientSQLLeaseBusy(iErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
			}
			continue
		}
		if err != nil {
			if isTransientSQLLeaseBusy(err) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return LeaseToken{}, false, err
		}

		if heldInt != 0 && now.UnixNano() < expNs {
			return LeaseToken{}, false, nil
		}

		nextEpoch := curEpoch + 1
		tok := LeaseToken{
			OwnerID:      c.ownerID,
			ScheduleID:   scheduleID,
			OccurrenceID: occurrenceID,
			FenceToken:   uint64(nextEpoch),
			FencingToken: uint64(nextEpoch),
			ExpiresAt:    expTime,
		}
		res, uErr := c.db.ExecContext(ctx, updQ, nextEpoch, 1, c.ownerID, occurrenceID, expTime.UnixNano(), scheduleID, curEpoch)
		if uErr != nil {
			if isTransientSQLLeaseBusy(uErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return LeaseToken{}, false, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return tok, true, nil
		}
	}
	return LeaseToken{}, false, nil
}

// Renew extends an active SQL lease ONLY if token's FencingToken and OwnerID still hold it.
func (c *SQLLeaseCoordinator) Renew(ctx context.Context, token LeaseToken, ttl time.Duration) (LeaseToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, err
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	ft := effectiveFencingToken(token)
	if ft == 0 {
		return LeaseToken{}, fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
	}

	updQ := c.bind(fmt.Sprintf(`UPDATE %s SET expires_unix_ns = ? WHERE schedule_id = ? AND epoch = ? AND held = 1 AND owner_id = ? AND expires_unix_ns > ?`, c.table))
	for attempt := 0; attempt < 8; attempt++ {
		now := c.clock.Now().UTC()
		nextExp := now.Add(ttl)
		res, err := c.db.ExecContext(ctx, updQ, nextExp.UnixNano(), token.ScheduleID, int64(ft), token.OwnerID, now.UnixNano())
		if err != nil {
			if isTransientSQLLeaseBusy(err) {
				time.Sleep(time.Duration(attempt+1) * time.Millisecond)
				continue
			}
			return LeaseToken{}, err
		}
		n, _ := res.RowsAffected()
		if n == 1 {
			updated := token
			updated.ExpiresAt = nextExp
			return updated, nil
		}
		return LeaseToken{}, fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
	}
	return LeaseToken{}, fmt.Errorf("%w: %w", ErrLeaseNotAcquired, ErrStaleFencingToken)
}

// Release relinquishes an active SQL lease ONLY if token's FencingToken and OwnerID match the active epoch.
func (c *SQLLeaseCoordinator) Release(ctx context.Context, token LeaseToken) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ft := effectiveFencingToken(token)
	selQ := c.bind(fmt.Sprintf(`SELECT epoch, held, owner_id FROM %s WHERE schedule_id = ?`, c.table))
	updQ := c.bind(fmt.Sprintf(`UPDATE %s SET held = 0 WHERE schedule_id = ? AND epoch = ?`, c.table))

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		var curEpoch int64
		var heldInt int
		var curOwner string
		err := c.db.QueryRowContext(ctx, selQ, token.ScheduleID).Scan(&curEpoch, &heldInt, &curOwner)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			if isTransientSQLLeaseBusy(err) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return err
		}
		if heldInt == 0 {
			return nil
		}
		if uint64(curEpoch) != ft || (token.OwnerID != "" && curOwner != token.OwnerID) {
			return fmt.Errorf("%w: token=%d current_epoch=%d", ErrStaleFencingToken, ft, curEpoch)
		}
		res, uErr := c.db.ExecContext(ctx, updQ, token.ScheduleID, curEpoch)
		if uErr != nil {
			if isTransientSQLLeaseBusy(uErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return nil
		}
	}
	return fmt.Errorf("%w: exceeded SQL lease release retries", ErrStaleFencingToken)
}

// ForcePreempt forcefully revokes any active SQL lease on scheduleID and issues a new lease with an incremented FencingToken.
func (c *SQLLeaseCoordinator) ForcePreempt(ctx context.Context, scheduleID, occurrenceID string, ttl time.Duration) (LeaseToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LeaseToken{}, err
	}
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return LeaseToken{}, fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	selQ := c.bind(fmt.Sprintf(`SELECT epoch FROM %s WHERE schedule_id = ?`, c.table))
	insQ := c.bind(fmt.Sprintf(`INSERT INTO %s (schedule_id, epoch, held, owner_id, occurrence_id, expires_unix_ns) VALUES (?, ?, ?, ?, ?, ?)`, c.table))
	updQ := c.bind(fmt.Sprintf(`UPDATE %s SET epoch = ?, held = 1, owner_id = ?, occurrence_id = ?, expires_unix_ns = ? WHERE schedule_id = ? AND epoch = ?`, c.table))

	for attempt := 0; attempt < maxDistributedLeaseCASRetries; attempt++ {
		var curEpoch int64
		err := c.db.QueryRowContext(ctx, selQ, scheduleID).Scan(&curEpoch)
		now := c.clock.Now().UTC()
		expTime := now.Add(ttl)
		if errors.Is(err, sql.ErrNoRows) {
			tok := LeaseToken{
				OwnerID:      c.ownerID,
				ScheduleID:   scheduleID,
				OccurrenceID: occurrenceID,
				FenceToken:   1,
				FencingToken: 1,
				ExpiresAt:    expTime,
			}
			if _, iErr := c.db.ExecContext(ctx, insQ, scheduleID, int64(1), 1, c.ownerID, occurrenceID, expTime.UnixNano()); iErr == nil {
				return tok, nil
			}
			continue
		}
		if err != nil {
			if isTransientSQLLeaseBusy(err) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return LeaseToken{}, err
		}
		nextEpoch := curEpoch + 1
		tok := LeaseToken{
			OwnerID:      c.ownerID,
			ScheduleID:   scheduleID,
			OccurrenceID: occurrenceID,
			FenceToken:   uint64(nextEpoch),
			FencingToken: uint64(nextEpoch),
			ExpiresAt:    expTime,
		}
		res, uErr := c.db.ExecContext(ctx, updQ, nextEpoch, c.ownerID, occurrenceID, expTime.UnixNano(), scheduleID, curEpoch)
		if uErr != nil {
			if isTransientSQLLeaseBusy(uErr) {
				time.Sleep(time.Duration(attempt%4+1) * time.Millisecond)
				continue
			}
			return LeaseToken{}, uErr
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return tok, nil
		}
	}
	return LeaseToken{}, errors.New("scheduler: exceeded SQL ForcePreempt retries")
}

// CurrentEpoch returns the highest FencingToken ever issued for scheduleID in SQL (0 if never acquired).
func (c *SQLLeaseCoordinator) CurrentEpoch(ctx context.Context, scheduleID string) (uint64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	selQ := c.bind(fmt.Sprintf(`SELECT epoch FROM %s WHERE schedule_id = ?`, c.table))
	var ep int64
	err := c.db.QueryRowContext(ctx, selQ, strings.TrimSpace(scheduleID)).Scan(&ep)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if ep < 0 {
		return 0, nil
	}
	return uint64(ep), nil
}

// ValidateFencingToken verifies across processes that fencingToken >= the current epoch stored in SQL for scheduleID.
func (c *SQLLeaseCoordinator) ValidateFencingToken(ctx context.Context, scheduleID string, fencingToken uint64) error {
	scheduleID = strings.TrimSpace(scheduleID)
	if scheduleID == "" {
		return fmt.Errorf("%w: empty scheduleID", ErrInvalidDefinition)
	}
	if fencingToken == 0 {
		return fmt.Errorf("%w: zero fencing token", ErrStaleFencingToken)
	}
	cur, err := c.CurrentEpoch(ctx, scheduleID)
	if err != nil {
		return err
	}
	if fencingToken < cur {
		return fmt.Errorf("%w: token=%d < current_epoch=%d", ErrStaleFencingToken, fencingToken, cur)
	}
	return nil
}
