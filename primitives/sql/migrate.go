package rawsql

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

// MigrationState records the durable execution state of a schema migration in `_rawgo_sql_migrations`.
type MigrationState string

const (
	MigrationStatePending         MigrationState = "pending"
	MigrationStateApplying        MigrationState = "applying"
	MigrationStateApplied         MigrationState = "applied"
	MigrationStateRollingBack     MigrationState = "rolling_back"
	MigrationStateFailedUncertain MigrationState = "failed_uncertain"
)

// Migration defines a versioned schema evolution unit.
type Migration struct {
	// Version is a deterministic sort key (for example "202611060100" or "0001").
	Version string

	// Name is a concise human-readable slug (for example "create_accounts_table").
	Name string

	// UpSQL contains one or more dialect-valid forward DDL/DML statements.
	UpSQL string

	// DownSQL contains optional reverse statements when the migration is reversible.
	DownSQL string

	// Irreversible explicitly marks a migration whose rollback is destructive or impossible,
	// causing DownSteps to refuse rollback unless AllowIrreversible is set.
	Irreversible bool

	// DisableTransaction opts out of wrapping UpSQL/DownSQL in a SQL transaction on dialects
	// that otherwise support transactional DDL (for example PostgreSQL CREATE INDEX CONCURRENTLY).
	// On MySQL and MariaDB, DDL causes an implicit server-side commit, so pre-intent dirty-state
	// tracking is ALWAYS used regardless of DisableTransaction.
	DisableTransaction bool
}

// Checksum computes the canonical SHA-256 hex digest of m.UpSQL (normalizing CRLF -> LF).
func (m Migration) Checksum() string {
	normalized := strings.ReplaceAll(strings.TrimSpace(m.UpSQL), "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// MigratorOptions configures schema evolution locking, history table naming, and diagnostics.
type MigratorOptions struct {
	// TableName overrides the migration history table name (default "_rawgo_sql_migrations").
	TableName string

	// LockName overrides the advisory migration lock key (default "rawgo_sql_migrate_<table_name>").
	LockName string

	// LockTimeout bounds waiting for another concurrent migration runner to release the advisory lock.
	// Defaults to 15s.
	LockTimeout time.Duration

	// Observer receives MigrationEvent progress and failure notifications.
	Observer Observer

	// TestHookBeforeStatement is an optional white-box fault-injection hook invoked immediately
	// BEFORE statement idx (0-based) executes, allowing tests to simulate crashes/disconnects
	// before, during, and after DDL changes. Never set in production.
	TestHookBeforeStatement func(version string, stmtIndex int, stmt string) error

	// TestHookBeforeHistoryFinalize is an optional fault-injection hook invoked AFTER all DDL
	// statements of a migration succeed on non-transactional DDL backends (MySQL/MariaDB)
	// and immediately BEFORE the history row transitions from 'applying' to 'applied'.
	TestHookBeforeHistoryFinalize func(version string) error
}

// MigrationStatus describes the reconciled status of a registered or recorded migration.
type MigrationStatus struct {
	Version          string         `json:"version"`
	Name             string         `json:"name"`
	State            MigrationState `json:"state"`
	ExpectedChecksum string         `json:"expected_checksum,omitempty"`
	RecordedChecksum string         `json:"recorded_checksum,omitempty"`
	ChecksumDrift    bool           `json:"checksum_drift"`
	Irreversible     bool           `json:"irreversible"`
	StatementIndex   int            `json:"statement_index"`
	TotalStatements  int            `json:"total_statements"`
	AppliedAt        *time.Time     `json:"applied_at,omitempty"`
	ExecutionMS      int64          `json:"execution_ms"`
	ErrorSummary     string         `json:"error_summary,omitempty"`
	MissingSource    bool           `json:"missing_source,omitempty"`
}

// Migrator coordinates deterministic, session-locked, checksum-verified database schema
// evolution over *DB without depending on any CLI or MVC package.
type Migrator struct {
	db         *DB
	tableName  string
	lockName   string
	lockWait   time.Duration
	observer   Observer
	hookStmt   func(version string, stmtIndex int, stmt string) error
	hookFinal  func(version string) error
	migrations []Migration
}

// NewMigrator constructs a standalone *Migrator bound to db.
// Constructing a Migrator never opens connections or executes SQL.
func NewMigrator(db *DB, opts ...MigratorOptions) (*Migrator, error) {
	if db == nil {
		return nil, &Error{Kind: KindConfig, Operation: "new_migrator", Message: "DB must not be nil"}
	}
	var cfg MigratorOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	tbl := strings.TrimSpace(cfg.TableName)
	if tbl == "" {
		tbl = "_rawgo_sql_migrations"
	}
	if err := ValidateSimpleIdent(tbl); err != nil {
		return nil, &Error{Kind: KindConfig, Operation: "new_migrator", Message: "invalid history TableName", Sentinel: ErrInvalidIdentifier, Cause: err}
	}
	lockName := strings.TrimSpace(cfg.LockName)
	if lockName == "" {
		lockName = "rawgo_sql_migrate_" + tbl
	}
	if len(lockName) > 64 {
		// MySQL 8.4 GET_LOCK enforces a maximum lock name length of 64 characters!
		sum := sha256.Sum256([]byte(lockName))
		lockName = "rawgo_mig_" + hex.EncodeToString(sum[:16])
	}
	wait := cfg.LockTimeout
	if wait <= 0 {
		wait = 15 * time.Second
	}
	obs := cfg.Observer
	if obs == nil {
		obs = db.settings.observer
	}
	return &Migrator{
		db:        db,
		tableName: tbl,
		lockName:  lockName,
		lockWait:  wait,
		observer:  obs,
		hookStmt:  cfg.TestHookBeforeStatement,
		hookFinal: cfg.TestHookBeforeHistoryFinalize,
	}, nil
}

// Register validates and adds migrations, sorting deterministically by Version ascending
// and rejecting duplicate versions or empty UpSQL.
func (m *Migrator) Register(items ...Migration) error {
	existing := make(map[string]bool, len(m.migrations)+len(items))
	for _, cur := range m.migrations {
		existing[cur.Version] = true
	}
	for _, item := range items {
		v := strings.TrimSpace(item.Version)
		if v == "" || len(v) > 64 {
			return &Error{Kind: KindMigration, Message: fmt.Sprintf("invalid migration version %q", item.Version)}
		}
		if existing[v] {
			return &Error{Kind: KindMigration, Message: fmt.Sprintf("duplicate migration version %q", v)}
		}
		if strings.TrimSpace(item.UpSQL) == "" {
			return &Error{Kind: KindMigration, Message: fmt.Sprintf("migration %s (%s) has empty UpSQL", v, item.Name)}
		}
		item.Version = v
		item.Name = strings.TrimSpace(item.Name)
		if item.Name == "" {
			item.Name = "migration_" + v
		}
		existing[v] = true
		m.migrations = append(m.migrations, item)
	}
	sort.Slice(m.migrations, func(i, j int) bool {
		return m.migrations[i].Version < m.migrations[j].Version
	})
	return nil
}

// LoadMigrationsFS loads `<version>_<name>.up.sql` and optional `<version>_<name>.down.sql`
// files from fsys (compatible with both os.DirFS and embed.FS).
//
// Supported optional header comment directives in `.up.sql` / `.down.sql`:
//   - `-- rawgo:transaction=false` -> sets DisableTransaction = true
//   - `-- rawgo:irreversible=true` -> sets Irreversible = true
func LoadMigrationsFS(fsys fs.FS, dir string) ([]Migration, error) {
	if fsys == nil {
		return nil, &Error{Kind: KindConfig, Operation: "load_migrations_fs", Message: "fs.FS must not be nil"}
	}
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = "."
	}
	entries, err := fs.ReadDir(fsys, cleanDir)
	if err != nil {
		return nil, &Error{Kind: KindMigration, Operation: "load_migrations_fs", Cause: err}
	}

	byVersion := make(map[string]*Migration)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		fname := ent.Name()
		var isUp, isDown bool
		var stem string
		switch {
		case strings.HasSuffix(fname, ".up.sql"):
			isUp = true
			stem = strings.TrimSuffix(fname, ".up.sql")
		case strings.HasSuffix(fname, ".down.sql"):
			isDown = true
			stem = strings.TrimSuffix(fname, ".down.sql")
		default:
			continue
		}

		ver, name := splitVersionStem(stem)
		if ver == "" {
			return nil, &Error{Kind: KindMigration, Message: fmt.Sprintf("invalid migration filename %q (expected <version>_<name>.up.sql)", fname)}
		}
		rawBytes, err := fs.ReadFile(fsys, path.Join(cleanDir, fname))
		if err != nil {
			return nil, &Error{Kind: KindMigration, Cause: err}
		}
		content := string(rawBytes)

		mig, ok := byVersion[ver]
		if !ok {
			mig = &Migration{Version: ver, Name: name}
			byVersion[ver] = mig
		}
		if isUp {
			mig.UpSQL = content
			parseMigrationDirectives(content, mig)
		} else if isDown {
			mig.DownSQL = content
			parseMigrationDirectives(content, mig)
		}
	}

	out := make([]Migration, 0, len(byVersion))
	for _, mig := range byVersion {
		if strings.TrimSpace(mig.UpSQL) == "" {
			return nil, &Error{Kind: KindMigration, Message: fmt.Sprintf("migration %s (%s) is missing .up.sql", mig.Version, mig.Name)}
		}
		out = append(out, *mig)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

func splitVersionStem(stem string) (string, string) {
	idx := strings.IndexAny(stem, "_-")
	if idx <= 0 {
		return strings.TrimSpace(stem), "migration"
	}
	return strings.TrimSpace(stem[:idx]), strings.TrimSpace(stem[idx+1:])
}

func parseMigrationDirectives(sqlText string, mig *Migration) {
	for _, line := range strings.Split(sqlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "--") {
			if trimmed == "" {
				continue
			}
			break
		}
		directive := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "--")))
		switch directive {
		case "rawgo:transaction=false":
			mig.DisableTransaction = true
		case "rawgo:irreversible=true":
			mig.Irreversible = true
		}
	}
}

type historyRecord struct {
	Version         string       `db:"version"`
	Name            string       `db:"name"`
	ChecksumSHA256  string       `db:"checksum_sha256"`
	State           string       `db:"state"`
	StatementIndex  int          `db:"statement_index"`
	TotalStatements int          `db:"total_statements"`
	AppliedAtUnixMS int64        `db:"applied_at_ms"`
	ExecutionMS     int64        `db:"execution_ms"`
	ErrorSummary    Null[string] `db:"error_summary"`
}

// Status inspects the durable history table (creating it idempotently if absent) and
// returns the ordered reconciliation of applied, pending, checksum-drifted, and dirty migrations.
func (m *Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	conn, err := m.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	if err := m.ensureHistoryTable(ctx, conn); err != nil {
		return nil, err
	}
	records, err := m.loadHistoryRecords(ctx, conn)
	if err != nil {
		return nil, err
	}
	return m.reconcileStatus(records), nil
}

// Up acquires the session-pinned migration lock, verifies zero dirty states and zero
// checksum drift on applied migrations, and applies all pending migrations (or up to
// maxSteps when maxSteps > 0). Returns the newly applied MigrationStatus entries.
func (m *Migrator) Up(ctx context.Context, maxSteps ...int) ([]MigrationStatus, error) {
	limit := 0
	if len(maxSteps) > 0 && maxSteps[0] > 0 {
		limit = maxSteps[0]
	}

	var appliedNow []MigrationStatus
	err := m.withSessionMigrationLock(ctx, func(conn *Conn) error {
		if err := m.ensureHistoryTable(ctx, conn); err != nil {
			return err
		}
		records, err := m.loadHistoryRecords(ctx, conn)
		if err != nil {
			return err
		}
		if err := m.verifyCleanPreconditions(records); err != nil {
			return err
		}

		appliedMap := make(map[string]historyRecord, len(records))
		for _, r := range records {
			appliedMap[r.Version] = r
		}

		stepsRun := 0
		for _, mig := range m.migrations {
			if _, already := appliedMap[mig.Version]; already {
				continue
			}
			if limit > 0 && stepsRun >= limit {
				break
			}
			st, err := m.applySingleUp(ctx, conn, mig)
			if err != nil {
				return err
			}
			appliedNow = append(appliedNow, st)
			stepsRun++
		}
		return nil
	})
	if err != nil {
		return appliedNow, err
	}
	return appliedNow, nil
}

// DownOptions configures downward rollback safeguards.
type DownOptions struct {
	// Steps specifies how many most-recently-applied migrations to revert (must be >= 1).
	Steps int

	// AllowIrreversible overrides ErrIrreversibleMigration ONLY when DownSQL is provided
	// alongside Irreversible: true. Missing DownSQL can never be rolled back automatically.
	AllowIrreversible bool
}

// Down acquires the session-pinned migration lock, verifies clean history preconditions,
// and reverts the most recent opts.Steps applied migrations in reverse order.
func (m *Migrator) Down(ctx context.Context, opts DownOptions) ([]MigrationStatus, error) {
	if opts.Steps < 1 {
		return nil, &Error{Kind: KindConfig, Operation: "migrate_down", Message: "DownOptions.Steps must be >= 1"}
	}

	var reverted []MigrationStatus
	err := m.withSessionMigrationLock(ctx, func(conn *Conn) error {
		if err := m.ensureHistoryTable(ctx, conn); err != nil {
			return err
		}
		records, err := m.loadHistoryRecords(ctx, conn)
		if err != nil {
			return err
		}
		if err := m.verifyCleanPreconditions(records); err != nil {
			return err
		}

		byVer := make(map[string]Migration, len(m.migrations))
		for _, mig := range m.migrations {
			byVer[mig.Version] = mig
		}

		// Reverse chronological / version descending order
		sort.Slice(records, func(i, j int) bool { return records[i].Version > records[j].Version })
		count := min(opts.Steps, len(records))

		for i := 0; i < count; i++ {
			rec := records[i]
			mig, ok := byVer[rec.Version]
			if !ok {
				return &Error{
					Kind:    KindMigration,
					Message: fmt.Sprintf("cannot roll back applied migration %s: source definition is missing", rec.Version),
				}
			}
			if strings.TrimSpace(mig.DownSQL) == "" {
				return &Error{
					Kind:     KindMigration,
					Message:  fmt.Sprintf("migration %s (%s) has no DownSQL and cannot be rolled back", mig.Version, mig.Name),
					Sentinel: ErrIrreversibleMigration,
				}
			}
			if mig.Irreversible && !opts.AllowIrreversible {
				return &Error{
					Kind:     KindMigration,
					Message:  fmt.Sprintf("migration %s (%s) is marked Irreversible; set AllowIrreversible after operator review", mig.Version, mig.Name),
					Sentinel: ErrIrreversibleMigration,
				}
			}
			st, err := m.applySingleDown(ctx, conn, mig)
			if err != nil {
				return err
			}
			reverted = append(reverted, st)
		}
		return nil
	})
	return reverted, err
}

// DirtyResolution specifies how an operator resolves an inspected interrupted/uncertain migration.
type DirtyResolution struct {
	Version string
	// MarkAsApplied records that the operator verified all DDL effects of Version are in place.
	// MarkAsRolledBack removes the dirty history entry after the operator cleaned up partial DDL.
	MarkAsApplied    bool
	MarkAsRolledBack bool
	OperatorNote     string
	Confirm          bool // Must be true
}

// ResolveDirty explicitly transitions a dirty (`applying`, `rolling_back`, or `failed_uncertain`)
// migration after manual schema inspection. Never blindly re-executes non-idempotent DDL.
func (m *Migrator) ResolveDirty(ctx context.Context, res DirtyResolution) error {
	if !res.Confirm {
		return &Error{Kind: KindConfig, Operation: "resolve_dirty", Message: "DirtyResolution.Confirm must be true"}
	}
	if res.MarkAsApplied == res.MarkAsRolledBack {
		return &Error{Kind: KindConfig, Operation: "resolve_dirty", Message: "choose exactly one of MarkAsApplied or MarkAsRolledBack"}
	}

	return m.withSessionMigrationLock(ctx, func(conn *Conn) error {
		if err := m.ensureHistoryTable(ctx, conn); err != nil {
			return err
		}
		records, err := m.loadHistoryRecords(ctx, conn)
		if err != nil {
			return err
		}
		var target *historyRecord
		for i := range records {
			if records[i].Version == res.Version {
				target = &records[i]
				break
			}
		}
		if target == nil {
			return &Error{Kind: KindNotFound, Operation: "resolve_dirty", Message: fmt.Sprintf("migration %s not found in history", res.Version), Sentinel: ErrNoRows}
		}
		if target.State == string(MigrationStateApplied) {
			return &Error{Kind: KindMigration, Operation: "resolve_dirty", Message: fmt.Sprintf("migration %s is already in applied state", res.Version)}
		}

		qTbl, _ := conn.Dialect().QuoteIdent(m.tableName)
		if res.MarkAsRolledBack {
			_, err := conn.Exec(ctx, "DELETE FROM "+qTbl+" WHERE version = ?", res.Version)
			return err
		}

		// Find expected checksum if registered
		checksum := target.ChecksumSHA256
		for _, mig := range m.migrations {
			if mig.Version == res.Version {
				checksum = mig.Checksum()
				break
			}
		}
		note := strings.TrimSpace(res.OperatorNote)
		var noteArg any
		if note != "" {
			noteArg = "resolved_by_operator: " + note
		}
		_, err = conn.Exec(ctx,
			"UPDATE "+qTbl+" SET state = ?, checksum_sha256 = ?, applied_at_ms = ?, error_summary = ? WHERE version = ?",
			string(MigrationStateApplied), checksum, time.Now().UTC().UnixMilli(), noteArg, res.Version,
		)
		return err
	})
}

// Baseline marks registered migrations up to and including throughVersion as already applied
// on an existing brownfield schema without executing their UpSQL. Requires confirm == true.
func (m *Migrator) Baseline(ctx context.Context, throughVersion string, confirm bool) (int, error) {
	if !confirm {
		return 0, &Error{Kind: KindConfig, Operation: "baseline", Message: "Baseline requires confirm == true"}
	}
	if strings.TrimSpace(throughVersion) == "" {
		return 0, &Error{Kind: KindConfig, Operation: "baseline", Message: "throughVersion is required"}
	}

	recorded := 0
	err := m.withSessionMigrationLock(ctx, func(conn *Conn) error {
		if err := m.ensureHistoryTable(ctx, conn); err != nil {
			return err
		}
		records, err := m.loadHistoryRecords(ctx, conn)
		if err != nil {
			return err
		}
		existing := make(map[string]bool, len(records))
		for _, r := range records {
			existing[r.Version] = true
		}

		qTbl, _ := conn.Dialect().QuoteIdent(m.tableName)
		nowMS := time.Now().UTC().UnixMilli()
		foundTarget := false
		for _, mig := range m.migrations {
			if mig.Version > throughVersion {
				break
			}
			if mig.Version == throughVersion {
				foundTarget = true
			}
			if existing[mig.Version] {
				continue
			}
			stmts, splitErr := SplitStatements(conn.Dialect(), mig.UpSQL)
			if splitErr != nil {
				return splitErr
			}
			_, err := conn.Exec(ctx,
				"INSERT INTO "+qTbl+" (version, name, checksum_sha256, state, statement_index, total_statements, applied_at_ms, execution_ms, error_summary) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
				mig.Version, mig.Name, mig.Checksum(), string(MigrationStateApplied), len(stmts), len(stmts), nowMS, 0, "baselined",
			)
			if err != nil {
				return err
			}
			recorded++
		}
		if !foundTarget {
			return &Error{Kind: KindNotFound, Operation: "baseline", Message: fmt.Sprintf("version %q is not registered in Migrator", throughVersion), Sentinel: ErrNoRows}
		}
		return nil
	})
	return recorded, err
}

// RepairChecksum updates the stored SHA-256 checksum for an already-applied migration
// (for example after fixing a comment typo in an applied migration file). Requires confirm == true.
func (m *Migrator) RepairChecksum(ctx context.Context, version string, confirm bool) error {
	if !confirm {
		return &Error{Kind: KindConfig, Operation: "repair_checksum", Message: "RepairChecksum requires confirm == true"}
	}
	var target *Migration
	for i := range m.migrations {
		if m.migrations[i].Version == version {
			target = &m.migrations[i]
			break
		}
	}
	if target == nil {
		return &Error{Kind: KindNotFound, Operation: "repair_checksum", Message: fmt.Sprintf("migration %q is not registered", version), Sentinel: ErrNoRows}
	}

	return m.withSessionMigrationLock(ctx, func(conn *Conn) error {
		if err := m.ensureHistoryTable(ctx, conn); err != nil {
			return err
		}
		qTbl, _ := conn.Dialect().QuoteIdent(m.tableName)
		res, err := conn.Exec(ctx,
			"UPDATE "+qTbl+" SET checksum_sha256 = ? WHERE version = ? AND state = ?",
			target.Checksum(), version, string(MigrationStateApplied),
		)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return &Error{Kind: KindNotFound, Operation: "repair_checksum", Message: fmt.Sprintf("applied migration %q not found in history table", version), Sentinel: ErrNoRows}
		}
		return nil
	})
}

func (m *Migrator) ensureHistoryTable(ctx context.Context, conn *Conn) error {
	qTbl, err := conn.Dialect().QuoteIdent(m.tableName)
	if err != nil {
		return err
	}
	var ddl string
	if conn.Dialect().Name() == "postgres" || conn.Dialect().Name() == "sqlite" {
		ddl = fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			version VARCHAR(64) PRIMARY KEY,
			name VARCHAR(255) NOT NULL,
			checksum_sha256 VARCHAR(64) NOT NULL,
			state VARCHAR(32) NOT NULL,
			statement_index INTEGER NOT NULL DEFAULT 0,
			total_statements INTEGER NOT NULL DEFAULT 0,
			applied_at_ms BIGINT NOT NULL,
			execution_ms BIGINT NOT NULL DEFAULT 0,
			error_summary TEXT NULL
		)`, qTbl)
	} else {
		ddl = fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			version VARCHAR(64) NOT NULL PRIMARY KEY,
			name VARCHAR(255) NOT NULL,
			checksum_sha256 VARCHAR(64) NOT NULL,
			state VARCHAR(32) NOT NULL,
			statement_index INT NOT NULL DEFAULT 0,
			total_statements INT NOT NULL DEFAULT 0,
			applied_at_ms BIGINT NOT NULL,
			execution_ms BIGINT NOT NULL DEFAULT 0,
			error_summary TEXT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`, qTbl)
	}
	_, execErr := conn.Exec(ctx, ddl)
	return execErr
}

func (m *Migrator) loadHistoryRecords(ctx context.Context, conn *Conn) ([]historyRecord, error) {
	qTbl, _ := conn.Dialect().QuoteIdent(m.tableName)
	query := "SELECT version, name, checksum_sha256, state, statement_index, total_statements, applied_at_ms, execution_ms, error_summary FROM " + qTbl + " ORDER BY version ASC"
	return SelectAll[historyRecord](ctx, conn, query)
}

func (m *Migrator) reconcileStatus(records []historyRecord) []MigrationStatus {
	recByVer := make(map[string]historyRecord, len(records))
	for _, r := range records {
		recByVer[r.Version] = r
	}

	seen := make(map[string]bool, len(m.migrations))
	out := make([]MigrationStatus, 0, len(m.migrations)+len(records))

	for _, mig := range m.migrations {
		seen[mig.Version] = true
		expected := mig.Checksum()
		rec, exists := recByVer[mig.Version]
		if !exists {
			stmts, _ := SplitStatements(m.db.Dialect(), mig.UpSQL)
			out = append(out, MigrationStatus{
				Version:          mig.Version,
				Name:             mig.Name,
				State:            MigrationStatePending,
				ExpectedChecksum: expected,
				Irreversible:     mig.Irreversible || strings.TrimSpace(mig.DownSQL) == "",
				TotalStatements:  len(stmts),
			})
			continue
		}
		ts := time.UnixMilli(rec.AppliedAtUnixMS).UTC()
		out = append(out, MigrationStatus{
			Version:          mig.Version,
			Name:             mig.Name,
			State:            MigrationState(rec.State),
			ExpectedChecksum: expected,
			RecordedChecksum: rec.ChecksumSHA256,
			ChecksumDrift:    rec.State == string(MigrationStateApplied) && rec.ChecksumSHA256 != expected,
			Irreversible:     mig.Irreversible || strings.TrimSpace(mig.DownSQL) == "",
			StatementIndex:   rec.StatementIndex,
			TotalStatements:  rec.TotalStatements,
			AppliedAt:        &ts,
			ExecutionMS:      rec.ExecutionMS,
			ErrorSummary:     rec.ErrorSummary.ValueOr(""),
		})
	}

	// Include any applied database migrations whose source was deleted from disk/code
	for _, rec := range records {
		if seen[rec.Version] {
			continue
		}
		ts := time.UnixMilli(rec.AppliedAtUnixMS).UTC()
		out = append(out, MigrationStatus{
			Version:          rec.Version,
			Name:             rec.Name,
			State:            MigrationState(rec.State),
			RecordedChecksum: rec.ChecksumSHA256,
			StatementIndex:   rec.StatementIndex,
			TotalStatements:  rec.TotalStatements,
			AppliedAt:        &ts,
			ExecutionMS:      rec.ExecutionMS,
			ErrorSummary:     rec.ErrorSummary.ValueOr(""),
			MissingSource:    true,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out
}

func (m *Migrator) verifyCleanPreconditions(records []historyRecord) error {
	expectedByVer := make(map[string]Migration, len(m.migrations))
	for _, mig := range m.migrations {
		expectedByVer[mig.Version] = mig
	}

	for _, rec := range records {
		if rec.State != string(MigrationStateApplied) {
			return &Error{
				Kind:      KindDirtyMigration,
				Operation: "migrate_precheck",
				Dialect:   m.db.Dialect().Name(),
				Message: fmt.Sprintf(
					"migration %s (%s) is in dirty state %q at statement %d/%d (%s); inspect schema and call ResolveDirty before continuing",
					rec.Version, rec.Name, rec.State, rec.StatementIndex, rec.TotalStatements, rec.ErrorSummary.ValueOr("interrupted"),
				),
				Sentinel: ErrMigrationDirty,
			}
		}
		if mig, ok := expectedByVer[rec.Version]; ok {
			exp := mig.Checksum()
			if rec.ChecksumSHA256 != exp {
				return &Error{
					Kind:      KindChecksumDrift,
					Operation: "migrate_precheck",
					Dialect:   m.db.Dialect().Name(),
					Message:   fmt.Sprintf("applied migration %s (%s) checksum mismatch: recorded=%s source=%s", rec.Version, rec.Name, rec.ChecksumSHA256, exp),
					Sentinel:  ErrChecksumMismatch,
				}
			}
		}
	}
	return nil
}

func (m *Migrator) applySingleUp(ctx context.Context, conn *Conn, mig Migration) (MigrationStatus, error) {
	stmts, err := SplitStatements(conn.Dialect(), mig.UpSQL)
	if err != nil {
		return MigrationStatus{}, err
	}
	if len(stmts) == 0 {
		return MigrationStatus{}, &Error{Kind: KindMigration, Message: fmt.Sprintf("migration %s (%s) contains zero executable SQL statements", mig.Version, mig.Name)}
	}

	start := time.Now()
	checksum := mig.Checksum()
	qTbl, _ := conn.Dialect().QuoteIdent(m.tableName)
	safeEmitMigration(m.observer, MigrationEvent{
		Action: "apply_start", Version: mig.Version, Name: mig.Name, TotalStmts: len(stmts),
	})

	useTxDDL := conn.Dialect().Capabilities().SupportsTransactionalDDL && !mig.DisableTransaction
	if useTxDDL {
		err := WithTx(ctx, conn, TxOptions{}, func(tx *Tx) error {
			for idx, stmt := range stmts {
				if m.hookStmt != nil {
					if hookErr := m.hookStmt(mig.Version, idx, stmt); hookErr != nil {
						return hookErr
					}
				}
				if _, execErr := tx.Exec(ctx, stmt); execErr != nil {
					return fmt.Errorf("migration %s statement %d/%d failed: %w", mig.Version, idx+1, len(stmts), execErr)
				}
				safeEmitMigration(m.observer, MigrationEvent{
					Action: "statement_applied", Version: mig.Version, Name: mig.Name, StatementIndex: idx + 1, TotalStmts: len(stmts),
				})
			}
			if m.hookFinal != nil {
				if hookErr := m.hookFinal(mig.Version); hookErr != nil {
					return hookErr
				}
			}
			durMS := time.Since(start).Milliseconds()
			_, insErr := tx.Exec(ctx,
				"INSERT INTO "+qTbl+" (version, name, checksum_sha256, state, statement_index, total_statements, applied_at_ms, execution_ms, error_summary) VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)",
				mig.Version, mig.Name, checksum, string(MigrationStateApplied), len(stmts), len(stmts), time.Now().UTC().UnixMilli(), durMS,
			)
			return insErr
		})
		if err != nil {
			safeEmitMigration(m.observer, MigrationEvent{
				Action: "failed", Version: mig.Version, Name: mig.Name, TotalStmts: len(stmts), Duration: time.Since(start), Err: err,
			})
			return MigrationStatus{}, err
		}
	} else {
		// Non-transactional DDL strategy (MySQL 8.4, MariaDB 12.3, or DisableTransaction):
		// 1. Durably persist 'applying' intent BEFORE running any DDL statement!
		nowMS := time.Now().UTC().UnixMilli()
		if _, err := conn.Exec(ctx,
			"INSERT INTO "+qTbl+" (version, name, checksum_sha256, state, statement_index, total_statements, applied_at_ms, execution_ms, error_summary) VALUES (?, ?, ?, ?, 0, ?, ?, 0, NULL)",
			mig.Version, mig.Name, checksum, string(MigrationStateApplying), len(stmts), nowMS,
		); err != nil {
			return MigrationStatus{}, err
		}

		// 2. Execute each dialect-parsed DDL/DML statement sequentially, updating statement_index progress.
		for idx, stmt := range stmts {
			if m.hookStmt != nil {
				if hookErr := m.hookStmt(mig.Version, idx, stmt); hookErr != nil {
					m.recordFailureState(conn, qTbl, mig.Version, idx, hookErr)
					safeEmitMigration(m.observer, MigrationEvent{
						Action: "failed", Version: mig.Version, Name: mig.Name, StatementIndex: idx, TotalStmts: len(stmts), Duration: time.Since(start), Err: hookErr,
					})
					return MigrationStatus{}, &Error{
						Kind:      KindDirtyMigration,
						Operation: "migrate_up",
						Dialect:   conn.Dialect().Name(),
						Uncertain: true,
						Message:   fmt.Sprintf("migration %s interrupted before statement %d/%d; recorded dirty state", mig.Version, idx+1, len(stmts)),
						Sentinel:  ErrMigrationDirty,
						Cause:     hookErr,
					}
				}
			}

			if _, execErr := conn.Exec(ctx, stmt); execErr != nil {
				m.recordFailureState(conn, qTbl, mig.Version, idx, execErr)
				safeEmitMigration(m.observer, MigrationEvent{
					Action: "failed", Version: mig.Version, Name: mig.Name, StatementIndex: idx, TotalStmts: len(stmts), Duration: time.Since(start), Err: execErr,
				})
				return MigrationStatus{}, &Error{
					Kind:      KindDirtyMigration,
					Operation: "migrate_up",
					Dialect:   conn.Dialect().Name(),
					Uncertain: true,
					Message:   fmt.Sprintf("non-transactional migration %s failed at statement %d/%d; left in dirty state for explicit recovery", mig.Version, idx+1, len(stmts)),
					Sentinel:  ErrMigrationDirty,
					Cause:     execErr,
				}
			}

			// Best-effort checkpoint of completed statement index
			_, _ = conn.Exec(ctx, "UPDATE "+qTbl+" SET statement_index = ? WHERE version = ?", idx+1, mig.Version)
			safeEmitMigration(m.observer, MigrationEvent{
				Action: "statement_applied", Version: mig.Version, Name: mig.Name, StatementIndex: idx + 1, TotalStmts: len(stmts),
			})
		}

		if m.hookFinal != nil {
			if hookErr := m.hookFinal(mig.Version); hookErr != nil {
				m.recordFailureState(conn, qTbl, mig.Version, len(stmts), hookErr)
				return MigrationStatus{}, &Error{
					Kind:      KindDirtyMigration,
					Operation: "migrate_up",
					Dialect:   conn.Dialect().Name(),
					Uncertain: true,
					Message:   fmt.Sprintf("migration %s DDL completed (%d/%d) but history finalization was interrupted; inspect and ResolveDirty", mig.Version, len(stmts), len(stmts)),
					Sentinel:  ErrMigrationDirty,
					Cause:     hookErr,
				}
			}
		}

		durMS := time.Since(start).Milliseconds()
		if _, err := conn.Exec(ctx,
			"UPDATE "+qTbl+" SET state = ?, statement_index = ?, applied_at_ms = ?, execution_ms = ?, error_summary = NULL WHERE version = ?",
			string(MigrationStateApplied), len(stmts), time.Now().UTC().UnixMilli(), durMS, mig.Version,
		); err != nil {
			return MigrationStatus{}, &Error{
				Kind:      KindDirtyMigration,
				Operation: "migrate_up",
				Dialect:   conn.Dialect().Name(),
				Uncertain: true,
				Message:   fmt.Sprintf("migration %s executed all %d statements but failed updating history state to applied", mig.Version, len(stmts)),
				Sentinel:  ErrMigrationDirty,
				Cause:     err,
			}
		}
	}

	now := time.Now().UTC()
	dur := time.Since(start)
	safeEmitMigration(m.observer, MigrationEvent{
		Action: "apply_done", Version: mig.Version, Name: mig.Name, StatementIndex: len(stmts), TotalStmts: len(stmts), Duration: dur,
	})
	return MigrationStatus{
		Version:          mig.Version,
		Name:             mig.Name,
		State:            MigrationStateApplied,
		ExpectedChecksum: checksum,
		RecordedChecksum: checksum,
		Irreversible:     mig.Irreversible || strings.TrimSpace(mig.DownSQL) == "",
		StatementIndex:   len(stmts),
		TotalStatements:  len(stmts),
		AppliedAt:        &now,
		ExecutionMS:      dur.Milliseconds(),
	}, nil
}

func (m *Migrator) applySingleDown(ctx context.Context, conn *Conn, mig Migration) (MigrationStatus, error) {
	stmts, err := SplitStatements(conn.Dialect(), mig.DownSQL)
	if err != nil {
		return MigrationStatus{}, err
	}
	if len(stmts) == 0 {
		return MigrationStatus{}, &Error{Kind: KindMigration, Message: fmt.Sprintf("migration %s DownSQL contains zero executable statements", mig.Version)}
	}

	start := time.Now()
	qTbl, _ := conn.Dialect().QuoteIdent(m.tableName)
	useTxDDL := conn.Dialect().Capabilities().SupportsTransactionalDDL && !mig.DisableTransaction

	if useTxDDL {
		err := WithTx(ctx, conn, TxOptions{}, func(tx *Tx) error {
			for idx, stmt := range stmts {
				if _, execErr := tx.Exec(ctx, stmt); execErr != nil {
					return fmt.Errorf("rollback %s statement %d/%d failed: %w", mig.Version, idx+1, len(stmts), execErr)
				}
			}
			_, delErr := tx.Exec(ctx, "DELETE FROM "+qTbl+" WHERE version = ?", mig.Version)
			return delErr
		})
		if err != nil {
			return MigrationStatus{}, err
		}
	} else {
		if _, err := conn.Exec(ctx,
			"UPDATE "+qTbl+" SET state = ?, statement_index = 0, total_statements = ?, error_summary = NULL WHERE version = ?",
			string(MigrationStateRollingBack), len(stmts), mig.Version,
		); err != nil {
			return MigrationStatus{}, err
		}
		for idx, stmt := range stmts {
			if _, execErr := conn.Exec(ctx, stmt); execErr != nil {
				m.recordFailureState(conn, qTbl, mig.Version, idx, execErr)
				return MigrationStatus{}, &Error{
					Kind:      KindDirtyMigration,
					Operation: "migrate_down",
					Dialect:   conn.Dialect().Name(),
					Uncertain: true,
					Message:   fmt.Sprintf("non-transactional rollback %s failed at statement %d/%d; left in dirty state", mig.Version, idx+1, len(stmts)),
					Sentinel:  ErrMigrationDirty,
					Cause:     execErr,
				}
			}
			_, _ = conn.Exec(ctx, "UPDATE "+qTbl+" SET statement_index = ? WHERE version = ?", idx+1, mig.Version)
		}
		if _, err := conn.Exec(ctx, "DELETE FROM "+qTbl+" WHERE version = ?", mig.Version); err != nil {
			return MigrationStatus{}, &Error{
				Kind:      KindDirtyMigration,
				Operation: "migrate_down",
				Dialect:   conn.Dialect().Name(),
				Uncertain: true,
				Sentinel:  ErrMigrationDirty,
				Cause:     err,
			}
		}
	}

	dur := time.Since(start)
	safeEmitMigration(m.observer, MigrationEvent{
		Action: "rollback_done", Version: mig.Version, Name: mig.Name, StatementIndex: len(stmts), TotalStmts: len(stmts), Duration: dur,
	})
	return MigrationStatus{
		Version:          mig.Version,
		Name:             mig.Name,
		State:            MigrationStatePending,
		ExpectedChecksum: mig.Checksum(),
		TotalStatements:  len(stmts),
		ExecutionMS:      dur.Milliseconds(),
	}, nil
}

func (m *Migrator) recordFailureState(conn *Conn, qTbl, version string, stmtIdx int, cause error) {
	// Use a bounded independent cleanup context on a healthy connection (falling back to m.db if conn was poisoned!)
	recCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	summary := SanitizeText(cause.Error())
	if len(summary) > 1000 {
		summary = summary[:1000]
	}
	updateSQL := "UPDATE " + qTbl + " SET state = ?, statement_index = ?, error_summary = ? WHERE version = ?"
	if _, err := conn.Exec(recCtx, updateSQL, string(MigrationStateFailedUncertain), stmtIdx, summary, version); err != nil {
		_, _ = m.db.Exec(recCtx, updateSQL, string(MigrationStateFailedUncertain), stmtIdx, summary, version)
	}
}

// withSessionMigrationLock acquires a database-native session-level advisory lock on a
// dedicated *Conn AND executes fn on that same *Conn so session lock ownership is preserved
// throughout DDL execution, releasing the lock in defer on a bounded cleanup context.
func (m *Migrator) withSessionMigrationLock(ctx context.Context, fn func(conn *Conn) error) error {
	lockCtx, cancel := context.WithTimeout(ctx, m.lockWait)
	defer cancel()

	conn, err := m.db.Conn(lockCtx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if err := m.acquireAdvisoryLock(lockCtx, ctx, conn); err != nil {
		return err
	}
	safeEmitMigration(m.observer, MigrationEvent{Action: "lock_acquired"})

	defer func() {
		relCtx, relCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = m.releaseAdvisoryLock(relCtx, conn)
		relCancel()
	}()

	return fn(conn)
}

func (m *Migrator) acquireAdvisoryLock(lockCtx, callerCtx context.Context, conn *Conn) error {
	switch conn.Dialect().Name() {
	case "mysql", "mariadb":
		// Poll with 1-second GET_LOCK intervals so sub-second LockTimeout and ctx cancellation respond promptly!
		deadline := time.Now().Add(m.lockWait)
		if dl, ok := lockCtx.Deadline(); ok && dl.Before(deadline) {
			deadline = dl
		}
		for {
			if err := callerCtx.Err(); err != nil {
				return WrapError("migration_lock", conn.Dialect().Name(), m.db.RedactedTarget(), err)
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				return &Error{
					Kind:      KindLockTimeout,
					Operation: "migration_lock",
					Dialect:   conn.Dialect().Name(),
					Message:   fmt.Sprintf("could not acquire advisory lock %q within %s", m.lockName, m.lockWait),
					Sentinel:  ErrMigrationLockTimeout,
				}
			}
			waitSec := 0
			if rem >= 1200*time.Millisecond {
				waitSec = 1
			}
			got, err := SelectScalar[Null[int64]](lockCtx, conn, "SELECT GET_LOCK(?, ?)", m.lockName, waitSec)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) && callerCtx.Err() == nil {
					return &Error{
						Kind:      KindLockTimeout,
						Operation: "migration_lock",
						Dialect:   conn.Dialect().Name(),
						Message:   fmt.Sprintf("timed out acquiring advisory lock %q within %s", m.lockName, m.lockWait),
						Sentinel:  ErrMigrationLockTimeout,
						Cause:     err,
					}
				}
				return err
			}
			if got.Valid && got.V == 1 {
				return nil
			}
			timer := time.NewTimer(min(rem, 50*time.Millisecond))
			select {
			case <-callerCtx.Done():
				timer.Stop()
				return WrapError("migration_lock", conn.Dialect().Name(), m.db.RedactedTarget(), callerCtx.Err())
			case <-lockCtx.Done():
				timer.Stop()
				return &Error{
					Kind:      KindLockTimeout,
					Operation: "migration_lock",
					Dialect:   conn.Dialect().Name(),
					Message:   fmt.Sprintf("could not acquire advisory lock %q within %s", m.lockName, m.lockWait),
					Sentinel:  ErrMigrationLockTimeout,
				}
			case <-timer.C:
			}
		}

	case "postgres":
		key := pgAdvisoryKey(m.lockName)
		deadline := time.Now().Add(m.lockWait)
		for {
			if err := callerCtx.Err(); err != nil {
				return WrapError("migration_lock", conn.Dialect().Name(), m.db.RedactedTarget(), err)
			}
			got, err := SelectScalar[bool](lockCtx, conn, "SELECT pg_try_advisory_lock(?)", key)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) && callerCtx.Err() == nil {
					return &Error{
						Kind:      KindLockTimeout,
						Operation: "migration_lock",
						Dialect:   conn.Dialect().Name(),
						Message:   fmt.Sprintf("timed out acquiring pg_advisory_lock(%d) within %s", key, m.lockWait),
						Sentinel:  ErrMigrationLockTimeout,
						Cause:     err,
					}
				}
				return err
			}
			if got {
				return nil
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				return &Error{
					Kind:      KindLockTimeout,
					Operation: "migration_lock",
					Dialect:   conn.Dialect().Name(),
					Message:   fmt.Sprintf("could not acquire pg_advisory_lock(%d) within %s", key, m.lockWait),
					Sentinel:  ErrMigrationLockTimeout,
				}
			}
			timer := time.NewTimer(min(rem, 50*time.Millisecond))
			select {
			case <-callerCtx.Done():
				timer.Stop()
				return WrapError("migration_lock", conn.Dialect().Name(), m.db.RedactedTarget(), callerCtx.Err())
			case <-lockCtx.Done():
				timer.Stop()
				return &Error{
					Kind:      KindLockTimeout,
					Operation: "migration_lock",
					Dialect:   conn.Dialect().Name(),
					Message:   fmt.Sprintf("could not acquire pg_advisory_lock(%d) within %s", key, m.lockWait),
					Sentinel:  ErrMigrationLockTimeout,
				}
			case <-timer.C:
			}
		}

	case "sqlite":
		if err := callerCtx.Err(); err != nil {
			return WrapError("migration_lock", conn.Dialect().Name(), m.db.RedactedTarget(), err)
		}
		if m.db.settings.sqliteMigSem == nil {
			return nil
		}
		select {
		case m.db.settings.sqliteMigSem <- struct{}{}:
			return nil
		case <-callerCtx.Done():
			return WrapError("migration_lock", conn.Dialect().Name(), m.db.RedactedTarget(), callerCtx.Err())
		case <-lockCtx.Done():
			return &Error{
				Kind:      KindLockTimeout,
				Operation: "migration_lock",
				Dialect:   conn.Dialect().Name(),
				Message:   fmt.Sprintf("could not acquire sqlite migration lock %q within %s", m.lockName, m.lockWait),
				Sentinel:  ErrMigrationLockTimeout,
			}
		}

	default:
		return &Error{Kind: KindUnsupported, Dialect: conn.Dialect().Name(), Message: "migration locking not implemented for dialect", Sentinel: ErrUnsupportedFeature}
	}
}

func (m *Migrator) releaseAdvisoryLock(ctx context.Context, conn *Conn) error {
	switch conn.Dialect().Name() {
	case "mysql", "mariadb":
		_, err := SelectScalar[Null[int64]](ctx, conn, "SELECT RELEASE_LOCK(?)", m.lockName)
		return err
	case "postgres":
		_, err := SelectScalar[bool](ctx, conn, "SELECT pg_advisory_unlock(?)", pgAdvisoryKey(m.lockName))
		return err
	case "sqlite":
		if m.db.settings.sqliteMigSem != nil {
			select {
			case <-m.db.settings.sqliteMigSem:
			default:
			}
		}
		return nil
	default:
		return nil
	}
}

func pgAdvisoryKey(name string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return int64(h.Sum64() & 0x7fffffffffffffff)
}
