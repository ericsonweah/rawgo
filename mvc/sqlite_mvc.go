package mvc

import (
	"context"
	"database/sql"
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
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// SQLiteDialect aliases RawGo's canonical pure-Go SQLite dialect from primitives/sql
// so standalone consumers and MVC share the exact same implementation without forks.
var SQLiteDialect rawsql.Dialect = rawsql.SQLite

// SQLiteManager composes github.com/ericsonweah/rawgo/primitives/sqlite into mvc.App with explicit handle lifecycle.
type SQLiteManager struct {
	app *App

	mu            sync.Mutex
	dbs           map[string]*sql.DB
	paths         map[string]string
	engines       map[string]*sqlite.Engine
	backupCancels []context.CancelFunc
	backupSeq     atomic.Uint64
	closed        bool
}

func (app *App) configureSQLiteIntegration() error {
	mgr := &SQLiteManager{
		app:     app,
		dbs:     make(map[string]*sql.DB),
		paths:   make(map[string]string),
		engines: make(map[string]*sqlite.Engine),
	}
	app.SQLite = mgr
	mgr.registerRoutes()
	return nil
}

func (m *SQLiteManager) resolvePath(nameOrDSN string) string {
	trimmed := strings.TrimSpace(nameOrDSN)
	if trimmed == "" {
		trimmed = "app.sqlite"
	}
	if trimmed == ":memory:" || filepath.IsAbs(trimmed) {
		return trimmed
	}
	if !strings.Contains(trimmed, ".") {
		trimmed += ".sqlite"
	}
	return filepath.Join(m.app.DataDir, "sqlite", trimmed)
}

// Open opens (or returns a cached) *sql.DB backed by RawGo's zero-CGo "rawgo-sqlite" driver.
func (m *SQLiteManager) Open(nameOrDSN string) (*sql.DB, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("mvc/sqlite: manager is closed")
	}
	dsn := m.resolvePath(nameOrDSN)
	if existing, ok := m.dbs[dsn]; ok {
		return existing, nil
	}
	if dsn != ":memory:" && !strings.HasPrefix(dsn, "file::memory:") {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sqlite.Open(dsn)
	if err != nil {
		return nil, err
	}
	m.dbs[dsn] = db
	m.paths[nameOrDSN] = dsn
	return db, nil
}

// OpenRawSQL opens a full rawgo-sql *rawsql.DB query builder & ORM handle over RawGo's pure-Go SQLite3 engine.
func (m *SQLiteManager) OpenRawSQL(_ context.Context, nameOrDSN string) (*rawsql.DB, error) {
	dsn := m.resolvePath(nameOrDSN)
	maxOpen, maxIdle := 8, 4
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		maxOpen, maxIdle = 1, 1
	} else {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, err
		}
	}
	return rawsql.Open(rawsql.Config{
		DriverName:   sqlite.DriverName,
		DSN:          dsn,
		Dialect:      SQLiteDialect,
		MaxOpenConns: maxOpen,
		MaxIdleConns: maxIdle,
	})
}

// Inspect inspects an on-disk managed SQLite3 database file and verifies B-Tree integrity.
func (m *SQLiteManager) Inspect(nameOrPath string) (*sqlite.FileReport, error) {
	dsn := m.resolvePath(nameOrPath)
	return sqlite.InspectFile(dsn)
}

// OpenEngine opens (or returns a cached) *sqlite.Engine handle managed by m.
func (m *SQLiteManager) OpenEngine(nameOrDSN string) (*sqlite.Engine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("mvc/sqlite: manager is closed")
	}
	dsn := m.resolvePath(nameOrDSN)
	if existing, ok := m.engines[dsn]; ok {
		return existing, nil
	}
	if dsn != ":memory:" && !strings.HasPrefix(dsn, "file::memory:") {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, err
		}
	}
	eng, err := sqlite.OpenEngine(dsn)
	if err != nil {
		return nil, err
	}
	m.engines[dsn] = eng
	return eng, nil
}

// OpenEncryptedEngine opens (or returns a cached) AES-256-GCM + HKDF-SHA-256 encrypted *sqlite.Engine
// handle managed by m, binding every B-Tree page and WAL frame with page-number AAD.
func (m *SQLiteManager) OpenEncryptedEngine(nameOrDSN string, key []byte) (*sqlite.Engine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("mvc/sqlite: manager is closed")
	}
	dsn := m.resolvePath(nameOrDSN)
	if existing, ok := m.engines[dsn]; ok {
		return existing, nil
	}
	if dsn != ":memory:" && !strings.HasPrefix(dsn, "file::memory:") {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, err
		}
	}
	eng, err := sqlite.OpenEncrypted(dsn, key)
	if err != nil {
		return nil, err
	}
	m.engines[dsn] = eng
	return eng, nil
}

// StartSession attaches a deterministic binary changeset/patchset replication session to nameOrDSN.
func (m *SQLiteManager) StartSession(nameOrDSN string, tables ...string) (*sqlite.Session, error) {
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	return eng.StartSession(tables...)
}

// ApplyChangeset atomically applies a binary RGC1 changeset or RGP1 patchset to nameOrDSN under
// conflictPolicy ("omit", "replace", or "abort").
func (m *SQLiteManager) ApplyChangeset(ctx context.Context, nameOrDSN string, data []byte, conflictPolicy string) (sqlite.ChangesetApplyStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return sqlite.ChangesetApplyStats{}, err
	}
	var action sqlite.ConflictAction
	switch strings.ToLower(strings.TrimSpace(conflictPolicy)) {
	case "omit":
		action = sqlite.ConflictOmit
	case "replace":
		action = sqlite.ConflictReplace
	case "", "abort":
		action = sqlite.ConflictAbort
	default:
		return sqlite.ChangesetApplyStats{}, fmt.Errorf("mvc/sqlite: unsupported conflict_policy %q (expected omit, replace, or abort)", conflictPolicy)
	}
	return eng.ApplyChangeset(ctx, data, func(_ sqlite.ConflictInfo) sqlite.ConflictAction {
		return action
	})
}

// CipherStatus queries PRAGMA cipher_status on nameOrDSN and returns its encryption telemetry.
func (m *SQLiteManager) CipherStatus(ctx context.Context, nameOrDSN string) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	qr, err := eng.Query(ctx, "PRAGMA cipher_status")
	if err != nil {
		return nil, err
	}
	if len(qr.Rows) == 0 || len(qr.Rows[0]) < 4 {
		return nil, errors.New("mvc/sqlite: empty PRAGMA cipher_status response")
	}
	row := qr.Rows[0]
	return map[string]any{
		"encrypted":    row[0].Int64(),
		"cipher":       row[1].Text(),
		"kdf_salt_hex": row[2].Text(),
		"page_size":    row[3].Int64(),
	}, nil
}

// Rekey rotates or toggles online at-rest page encryption on nameOrDSN (`newHexKey == ""` decrypts back to standard SQLite3 format).
func (m *SQLiteManager) Rekey(ctx context.Context, nameOrDSN string, newHexKey string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanHex := strings.TrimSpace(newHexKey)
	if cleanHex != "" {
		raw, err := hex.DecodeString(cleanHex)
		if err != nil || len(raw) != sqlite.CipherKeySize {
			return sqlite.ErrInvalidCipherKey
		}
		cleanHex = hex.EncodeToString(raw)
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return err
	}
	_, err = eng.Exec(ctx, fmt.Sprintf("PRAGMA rekey = '%s'", cleanHex))
	return err
}

// ReplicationPosition returns the current physical WAL replication watermark for nameOrDSN.
func (m *SQLiteManager) ReplicationPosition(nameOrDSN string) (sqlite.WALReplicationPosition, error) {
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return sqlite.WALReplicationPosition{}, err
	}
	return eng.ReplicationPosition(), nil
}

// SnapshotWithPosition creates an online compacted snapshot of nameOrDSN at dstPath and returns
// the exact WALReplicationPosition from which incremental physical WAL streaming resumes.
func (m *SQLiteManager) SnapshotWithPosition(ctx context.Context, nameOrDSN, dstPath string) (string, sqlite.WALReplicationPosition, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return "", sqlite.WALReplicationPosition{}, err
	}
	resolvedDst := strings.TrimSpace(dstPath)
	if resolvedDst == "" {
		return "", sqlite.WALReplicationPosition{}, errors.New("mvc/sqlite: snapshot destination path is required")
	}
	if !filepath.IsAbs(resolvedDst) && strings.TrimSpace(m.app.DataDir) != "" {
		resolvedDst = filepath.Join(m.app.DataDir, "sqlite-backups", resolvedDst)
	}
	if err := os.MkdirAll(filepath.Dir(resolvedDst), 0o755); err != nil {
		return "", sqlite.WALReplicationPosition{}, err
	}
	pos, err := eng.SnapshotWithPosition(ctx, resolvedDst)
	if err != nil {
		return "", sqlite.WALReplicationPosition{}, err
	}
	return resolvedDst, pos, nil
}

// ExportWALFramesSince exports an RGW1 CRC32C-verified physical WAL frame batch for commits > afterCommitSeq.
func (m *SQLiteManager) ExportWALFramesSince(nameOrDSN string, afterCommitSeq uint64) ([]byte, sqlite.WALReplicationPosition, error) {
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, sqlite.WALReplicationPosition{}, err
	}
	return eng.ExportWALFramesSince(afterCommitSeq)
}

// ApplyWALStreamBatch applies an RGW1 physical WAL frame batch atomically onto replica nameOrDSN.
func (m *SQLiteManager) ApplyWALStreamBatch(ctx context.Context, nameOrDSN string, rawBatch []byte) (sqlite.WALReplicationPosition, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return sqlite.WALReplicationPosition{}, err
	}
	return eng.ApplyWALStreamBatch(ctx, rawBatch)
}

// QueryRTreeKNN runs a best-first priority-queue k-nearest-neighbor search on R*-Tree virtual table.
func (m *SQLiteManager) QueryRTreeKNN(ctx context.Context, nameOrDSN, table string, point []float64, k int) ([]sqlite.RTreeKNNHit, sqlite.RTreeScanStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, sqlite.RTreeScanStats{}, err
	}
	hits, err := eng.QueryRTreeKNN(ctx, table, point, k)
	if err != nil {
		return nil, sqlite.RTreeScanStats{}, err
	}
	return hits, eng.LastRTreeScanStats(), nil
}

// PlanJoinOrderDP runs SQLite v0.14.0 Moerkotte-Neumann DPccp bitmask dynamic programming
// over k in [1, 10] relations to compute the minimum-cost physical join tree.
func (m *SQLiteManager) PlanJoinOrderDP(relations []sqlite.JoinRelationStats, edges []sqlite.JoinEdgeSpec) (*sqlite.JoinPlanNode, error) {
	return sqlite.PlanJoinOrderDP(relations, edges)
}

// ExecuteVectorizedBloomHashJoin executes SQLite v0.14.0 cache-line Split-Block RuntimeBloomFilter
// vectorized hash join between buildBatches and probeBatches.
func (m *SQLiteManager) ExecuteVectorizedBloomHashJoin(
	buildBatches []*sqlite.VectorizedBatch,
	buildKeyCol int,
	probeBatches []*sqlite.VectorizedBatch,
	probeKeyCol int,
	projectBuildCols []int,
	projectProbeCols []int,
	batchSize int,
) ([]*sqlite.VectorizedBatch, sqlite.BloomJoinStats, error) {
	return sqlite.ExecuteVectorizedBloomHashJoin(
		buildBatches,
		buildKeyCol,
		probeBatches,
		probeKeyCol,
		projectBuildCols,
		projectProbeCols,
		batchSize,
	)
}

// ExecuteVectorizedAsofJoin executes SQLite v0.14.0 columnar point-in-time ASOF join
// aligning each left row on equality key with the latest right row satisfying leftTs >= rightTs.
func (m *SQLiteManager) ExecuteVectorizedAsofJoin(
	leftBatches, rightBatches []*sqlite.VectorizedBatch,
	leftKeyCol, leftTsCol, rightKeyCol, rightTsCol int,
	leftJoin bool,
) (*sqlite.VectorizedBatch, error) {
	return sqlite.ExecuteVectorizedAsofJoin(leftBatches, rightBatches, leftKeyCol, leftTsCol, rightKeyCol, rightTsCol, leftJoin)
}

// QueryAsofJoin executes a SQL ASOF JOIN / LEFT ASOF JOIN query directly on the managed *sqlite.Engine.
func (m *SQLiteManager) QueryAsofJoin(ctx context.Context, nameOrDSN, sqlQuery string) (*sqlite.QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	return eng.Query(ctx, sqlQuery)
}

// LastBloomJoinStats returns the BloomJoinStats recorded by the most recent vectorized Bloom hash join on nameOrDSN.
func (m *SQLiteManager) LastBloomJoinStats(nameOrDSN string) (sqlite.BloomJoinStats, error) {
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return sqlite.BloomJoinStats{}, err
	}
	return eng.LastBloomJoinStats(), nil
}

// RegisterRTreeGeometry registers a custom spatial geometry callback usable via `MATCH <geomName>(...)`.
func (m *SQLiteManager) RegisterRTreeGeometry(nameOrDSN, geomName string, cb sqlite.RTreeGeometryCallback) error {
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return err
	}
	return eng.RegisterRTreeGeometry(geomName, cb)
}

// ExecMergeInto executes a SQLite v0.15.0 SQL:2016 `MERGE INTO ... USING ... ON ... WHEN MATCHED ... WHEN NOT MATCHED ... [RETURNING ...]`
// statement atomically on the managed *sqlite.Engine, returning *sqlite.QueryResult (including Affected and any RETURNING rows).
func (m *SQLiteManager) ExecMergeInto(ctx context.Context, nameOrDSN, mergeSQL string, args ...any) (*sqlite.QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	return eng.Query(ctx, mergeSQL, args...)
}

// MorselParallelScanAgg executes SQLite v0.15.0 adaptive morsel-driven work-stealing parallel scan & hash aggregation
// on nameOrDSN, verifying parity against SQL GROUP BY (unless cfg.SkipParityCheck is true).
func (m *SQLiteManager) MorselParallelScanAgg(
	ctx context.Context,
	nameOrDSN string,
	cfg sqlite.MorselParallelConfig,
	aggs []sqlite.MorselAggSpec,
) (*sqlite.MorselAggResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	return sqlite.ExecuteMorselParallelScanAgg(ctx, eng, cfg, aggs)
}

// GraphPathMatch executes a SQLite v0.15.0 SQL/PGQ-inspired bounded-hop `(src)-[e*MinHops..MaxHops]->(dst)`
// simple-path query over SQLite vertex and directed edge tables on nameOrDSN.
func (m *SQLiteManager) GraphPathMatch(
	ctx context.Context,
	nameOrDSN string,
	spec sqlite.GraphEdgeSpec,
	query sqlite.GraphPathQuery,
) (*sqlite.GraphPathReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	return sqlite.ExecuteGraphPathMatch(ctx, eng, spec, query)
}

func isValidSQLiteAnalyzeTarget(target string) bool {
	for i := 0; i < len(target); i++ {
		c := target[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// Analyze runs SQLite v0.5.0 ANALYZE [target] on nameOrDSN to populate/refresh sqlite_stat1
// cost-based index selection statistics, returning the resulting sqlite_stat1 entries.
func (m *SQLiteManager) Analyze(ctx context.Context, nameOrDSN, target string) ([]sqlite.Stat1Entry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	db, err := m.Open(nameOrDSN)
	if err != nil {
		return nil, err
	}
	stmt := "ANALYZE"
	trimmed := strings.TrimSpace(target)
	if trimmed != "" {
		if !isValidSQLiteAnalyzeTarget(trimmed) {
			return nil, errors.New("mvc/sqlite: invalid ANALYZE target identifier")
		}
		stmt = "ANALYZE " + trimmed
	}
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT tbl, COALESCE(idx, ''), stat FROM sqlite_stat1 ORDER BY tbl, idx`)
	if err != nil {
		// Empty schemas legitimately do not create sqlite_stat1.
		return nil, nil
	}
	defer rows.Close()
	var out []sqlite.Stat1Entry
	for rows.Next() {
		var r sqlite.Stat1Entry
		if err := rows.Scan(&r.Table, &r.Index, &r.Stat); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Stat4Count returns the number of multi-column histogram sample rows stored in sqlite_stat4
// on nameOrDSN (0 when ANALYZE has not yet populated sqlite_stat4).
func (m *SQLiteManager) Stat4Count(ctx context.Context, nameOrDSN string) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	db, err := m.Open(nameOrDSN)
	if err != nil {
		return 0, err
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_stat4`).Scan(&count); err != nil {
		// sqlite_stat4 does not exist on databases without analyzed indexes.
		return 0, nil
	}
	return count, nil
}

// VerifyPageChecksums computes Castagnoli CRC32C digests and a domain-separated SHA-256 Merkle root
// across all pages of nameOrDSN while verifying B-Tree, freelist, and pointer-map invariants.
func (m *SQLiteManager) VerifyPageChecksums(ctx context.Context, nameOrDSN string) (*sqlite.PageChecksumReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	return eng.VerifyPageChecksums(ctx)
}

// IncrementalVacuum runs PRAGMA incremental_vacuum[(maxPages)] on nameOrDSN (checkpointing WAL when active)
// to relocate tail pages and reclaim freelist space back to the operating system, returning the updated FileReport.
func (m *SQLiteManager) IncrementalVacuum(ctx context.Context, nameOrDSN string, maxPages int) (*sqlite.FileReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return nil, err
	}
	stmt := "PRAGMA incremental_vacuum"
	if maxPages > 0 {
		stmt = fmt.Sprintf("PRAGMA incremental_vacuum(%d)", maxPages)
	}
	if _, err := eng.Exec(ctx, stmt); err != nil {
		return nil, err
	}
	dsn := m.resolvePath(nameOrDSN)
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		return &sqlite.FileReport{Path: dsn, IntegrityOK: true}, nil
	}
	return sqlite.InspectFile(dsn)
}

// Backup performs an online consistent zero-freelist SQLite3 hot snapshot of nameOrDSN into dstPath
// via Engine.BackupTo (creating parent directories when needed).
func (m *SQLiteManager) Backup(ctx context.Context, nameOrDSN, dstPath string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	eng, err := m.OpenEngine(nameOrDSN)
	if err != nil {
		return "", err
	}
	resolvedDst := strings.TrimSpace(dstPath)
	if resolvedDst == "" {
		return "", errors.New("mvc/sqlite: backup destination path is required")
	}
	if !filepath.IsAbs(resolvedDst) && strings.TrimSpace(m.app.DataDir) != "" {
		resolvedDst = filepath.Join(m.app.DataDir, "sqlite-backups", resolvedDst)
	}
	if err := os.MkdirAll(filepath.Dir(resolvedDst), 0o755); err != nil {
		return "", err
	}
	if err := eng.BackupTo(ctx, resolvedDst); err != nil {
		return "", err
	}
	return resolvedDst, nil
}

// BackupAndPrune performs an online consistent SQLite3 hot snapshot into backupDir and deterministically
// prunes older *.sqlite snapshots retaining the newest keepLast files.
func (m *SQLiteManager) BackupAndPrune(ctx context.Context, nameOrDSN, backupDir string, keepLast int) (string, deploy.SnapshotPruneResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if keepLast < 1 {
		keepLast = 7
	}
	cleanDir := strings.TrimSpace(backupDir)
	if cleanDir == "" {
		if strings.TrimSpace(m.app.DataDir) != "" {
			cleanDir = filepath.Join(m.app.DataDir, "sqlite-backups")
		} else {
			return "", deploy.SnapshotPruneResult{}, errors.New("mvc/sqlite: backupDir is required")
		}
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return "", deploy.SnapshotPruneResult{}, err
	}
	base := filepath.Base(m.resolvePath(nameOrDSN))
	base = strings.TrimSuffix(base, ".sqlite")
	if base == "" || base == ":memory:" {
		base = "memory"
	}
	seq := m.backupSeq.Add(1)
	fileName := fmt.Sprintf("%s-%s-%06d.sqlite", base, time.Now().UTC().Format("20060102T150405.000000000Z"), seq)
	dst := filepath.Join(cleanDir, fileName)
	snapPath, err := m.Backup(ctx, nameOrDSN, dst)
	if err != nil {
		return "", deploy.SnapshotPruneResult{}, err
	}
	pruneRes, err := deploy.PruneSnapshotFiles(cleanDir, ".sqlite", keepLast)
	if err != nil {
		return snapPath, deploy.SnapshotPruneResult{}, err
	}
	return snapPath, pruneRes, nil
}

// StartScheduledHotBackup starts an explicit periodic online SQLite3 hot-backup and retention-pruning loop
// bounded by ctx and automatically stopped when m.Close() (or the returned stop func) is called.
func (m *SQLiteManager) StartScheduledHotBackup(ctx context.Context, nameOrDSN, backupDir string, interval time.Duration, keepLast int) (func(), error) {
	if interval <= 0 {
		return nil, errors.New("mvc/sqlite: backup interval must be > 0")
	}
	if keepLast < 1 {
		return nil, errors.New("mvc/sqlite: keepLast must be >= 1")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Perform an immediate initial backup + prune check so configuration errors fail synchronously.
	if _, _, err := m.BackupAndPrune(ctx, nameOrDSN, backupDir, keepLast); err != nil {
		return nil, err
	}

	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		return nil, errors.New("mvc/sqlite: manager is closed")
	}
	m.backupCancels = append(m.backupCancels, cancel)
	m.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				_, _, _ = m.BackupAndPrune(loopCtx, nameOrDSN, backupDir, keepLast)
			}
		}
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			<-done
		})
	}
	return stop, nil
}

// Close closes all managed SQLite database handles and engines.
func (m *SQLiteManager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	cancels := append([]context.CancelFunc(nil), m.backupCancels...)
	m.backupCancels = nil
	engines := m.engines
	dbs := m.dbs
	m.engines = nil
	m.dbs = nil
	m.mu.Unlock()

	for _, c := range cancels {
		if c != nil {
			c()
		}
	}
	var errs []error
	for _, eng := range engines {
		if err := eng.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, db := range dbs {
		if err := db.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *SQLiteManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	sqliteStatusHandler := func(w http.ResponseWriter, _ *http.Request) {
		m.mu.Lock()
		openCount := len(m.dbs)
		m.mu.Unlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"driver":                               sqlite.DriverName,
			"primitive_version":                    sqlite.Version,
			"format":                               "SQLite format 3",
			"cgo_enabled":                          false,
			"open_databases":                       openCount,
			"sqlite_version":                       sqlite.SQLiteVersionNumber,
			"wal_supported":                        true,
			"cte_window_supported":                 true,
			"alter_table_supported":                true,
			"foreign_keys_supported":               true,
			"triggers_supported":                   true,
			"views_supported":                      true,
			"fts5_supported":                       true,
			"attach_database_supported":            true,
			"without_rowid_supported":              true,
			"json_tvf_supported":                   true,
			"rtree_supported":                      true,
			"analyze_stat1_supported":              true,
			"generated_columns_supported":          true,
			"online_backup_supported":              true,
			"partial_indexes_supported":            true,
			"expression_indexes_supported":         true,
			"covering_index_scans_supported":       true,
			"window_exclude_cume_dist_supported":   true,
			"cost_based_join_reordering_supported": true,
			"index_hints_supported":                true,
			"window_groups_supported":              true,
			"analyze_stat4_supported":              true,
			"automatic_covering_index_supported":   true,
			"fts5_near_unindexed_supported":        true,
			"merge_join_supported":                 true,
			"bloom_semi_anti_join_supported":       true,
			"incremental_vacuum_supported":         true,
			"page_checksums_supported":             true,
			"jsonb_supported":                      true,
			"session_changeset_supported":          true,
			"aes256gcm_page_encryption_supported":  true,
			"update_from_supported":                true,
			"wal_stream_replication_supported":     true,
			"rtree_aux_knn_geometry_supported":     true,
			"grouping_sets_rollup_cube_supported":  true,
			"strict_tables_supported":              true,
			"ordered_set_percentiles_supported":    true,
			"vectorized_batch_supported":           true,
			"window_exclude_supported":             true,
			"row_value_seek_supported":             true,
			"dpccp_join_optimizer_supported":       true,
			"bloom_hash_join_supported":            true,
			"asof_join_supported":                  true,
			"merge_into_supported":                 true,
			"morsel_parallel_agg_supported":        true,
			"sql_pgq_graph_path_supported":         true,
			"aqe_adaptive_join_supported":          true,
			"ivm_incremental_views_supported":      true,
			"pivot_unpivot_supported":              true,
			"qualify_window_supported":             true,
			"lateral_joins_supported":              true,
			"zonemap_column_pruning_supported":     true,
		})
	}
	m.app.Router.Get("/_rawgo/sqlite/status", sqliteStatusHandler)
	m.app.Router.Get("/_sqlite/status", sqliteStatusHandler)

	m.app.Router.Post("/api/sqlite/inspect", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, err := m.Inspect(req.Database)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("sqlite.inspect")

	m.app.Router.Post("/api/sqlite/analyze", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
			Target   string `json:"target,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		stats, err := m.Analyze(r.Context(), req.Database, req.Target)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		stat4Count, _ := m.Stat4Count(r.Context(), req.Database)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"stat1_count":  len(stats),
			"stat4_count":  stat4Count,
			"sqlite_stat1": stats,
		})
	}).Name("sqlite.analyze")

	m.app.Router.Post("/api/sqlite/backup", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database    string `json:"database"`
			Destination string `json:"destination"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		savedPath, err := m.Backup(r.Context(), req.Database, req.Destination)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		rep, err := sqlite.InspectFile(savedPath)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"destination": savedPath,
			"report":      rep,
		})
	}).Name("sqlite.backup")

	m.app.Router.Post("/api/sqlite/verify-checksums", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, err := m.VerifyPageChecksums(r.Context(), req.Database)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     rep.IntegrityOK,
			"report": rep,
		})
	}).Name("sqlite.verify_checksums")

	m.app.Router.Post("/api/sqlite/incremental-vacuum", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
			MaxPages int    `json:"max_pages,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, err := m.IncrementalVacuum(r.Context(), req.Database, req.MaxPages)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     rep.IntegrityOK,
			"report": rep,
		})
	}).Name("sqlite.incremental_vacuum")

	m.app.Router.Post("/api/sqlite/changeset/inspect", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			ChangesetB64 string `json:"changeset_b64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ChangesetB64))
		if err != nil {
			raw, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(req.ChangesetB64), "="))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "invalid base64 changeset_b64"})
				return
			}
		}
		entries, err := sqlite.InspectChangeset(raw)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		isPatchset := len(entries) > 0 && entries[0].IsPatchset
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"is_patchset": isPatchset,
			"entry_count": len(entries),
			"byte_length": len(raw),
		})
	}).Name("sqlite.changeset.inspect")

	m.app.Router.Post("/api/sqlite/changeset/apply", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database       string `json:"database"`
			ChangesetB64   string `json:"changeset_b64"`
			ConflictPolicy string `json:"conflict_policy,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ChangesetB64))
		if err != nil {
			raw, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(req.ChangesetB64), "="))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "invalid base64 changeset_b64"})
				return
			}
		}
		stats, err := m.ApplyChangeset(r.Context(), req.Database, raw, req.ConflictPolicy)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, sqlite.ErrChangesetAborted) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error(), "stats": stats})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"stats": stats,
		})
	}).Name("sqlite.changeset.apply")

	m.app.Router.Post("/api/sqlite/cipher/status", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		st, err := m.CipherStatus(r.Context(), req.Database)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"status": st,
		})
	}).Name("sqlite.cipher.status")

	m.app.Router.Post("/api/sqlite/cipher/rekey", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
			HexKey   string `json:"hex_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := m.Rekey(r.Context(), req.Database, req.HexKey); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		st, _ := m.CipherStatus(r.Context(), req.Database)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"status": st,
		})
	}).Name("sqlite.cipher.rekey")

	m.app.Router.Post("/api/sqlite/wal-stream/snapshot", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database    string `json:"database"`
			Destination string `json:"destination"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		dst, pos, err := m.SnapshotWithPosition(r.Context(), req.Database, req.Destination)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"destination": dst,
			"position":    pos,
		})
	}).Name("sqlite.wal_stream.snapshot")

	m.app.Router.Post("/api/sqlite/wal-stream/export", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database       string `json:"database"`
			AfterCommitSeq uint64 `json:"after_commit_seq"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rawBatch, pos, err := m.ExportWALFramesSince(req.Database, req.AfterCommitSeq)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, sqlite.ErrWALStreamGap) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"batch_b64":   base64.StdEncoding.EncodeToString(rawBatch),
			"byte_length": len(rawBatch),
			"position":    pos,
		})
	}).Name("sqlite.wal_stream.export")

	m.app.Router.Post("/api/sqlite/wal-stream/apply", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string `json:"database"`
			BatchB64 string `json:"batch_b64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rawBatch, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.BatchB64))
		if err != nil {
			rawBatch, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(req.BatchB64), "="))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "invalid base64 batch_b64"})
				return
			}
		}
		pos, err := m.ApplyWALStreamBatch(r.Context(), req.Database, rawBatch)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, sqlite.ErrWALStreamGap) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"position": pos,
		})
	}).Name("sqlite.wal_stream.apply")

	m.app.Router.Post("/api/sqlite/rtree/knn", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "admin.sqlite") {
			return
		}
		var req struct {
			Database string    `json:"database"`
			Table    string    `json:"table"`
			Point    []float64 `json:"point"`
			K        int       `json:"k"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		hits, scanStats, err := m.QueryRTreeKNN(r.Context(), req.Database, req.Table, req.Point, req.K)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"hits":       hits,
			"scan_stats": scanStats,
		})
	}).Name("sqlite.rtree.knn")
}
