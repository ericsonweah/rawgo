package mvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// sqliteMVCDialect adapts pure-Go rawgo-sqlite to rawgo-sql's Dialect contract
// inside the MVC composition layer so primitives/sql and primitives/sqlite remain 100% independent.
type sqliteMVCDialect struct{}

// SQLiteDialect implements rawsql.Dialect for RawGo's pure-Go SQLite3 engine ("rawgo-sqlite").
var SQLiteDialect rawsql.Dialect = sqliteMVCDialect{}

func (sqliteMVCDialect) Name() string { return "sqlite" }
func (sqliteMVCDialect) PlaceholderStyle() rawsql.PlaceholderStyle {
	return rawsql.PlaceholderQuestion
}
func (sqliteMVCDialect) Placeholder(_ int) string { return "?" }
func (sqliteMVCDialect) QuoteIdent(ident string) (string, error) {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("mvc/sqlite: invalid SQL identifier")
	}
	parts := strings.Split(trimmed, ".")
	quoted := make([]string, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return "", errors.New("mvc/sqlite: empty identifier segment")
		}
		if p == "*" {
			quoted[i] = "*"
			continue
		}
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, "."), nil
}
func (sqliteMVCDialect) Capabilities() rawsql.DialectCapabilities {
	return rawsql.DialectCapabilities{
		SupportsReturning:        true,
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: true,
		SupportsOnConflictTarget: true,
		LiveServerVerified:       true,
	}
}
func (sqliteMVCDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	switch level {
	case sql.LevelDefault, sql.LevelSerializable, sql.LevelReadCommitted:
		return nil
	default:
		return fmt.Errorf("mvc/sqlite: unsupported isolation level %v", level)
	}
}

// SQLiteManager composes github.com/ericsonweah/rawgo/primitives/sqlite into mvc.App with explicit handle lifecycle.
type SQLiteManager struct {
	app *App

	mu      sync.Mutex
	dbs     map[string]*sql.DB
	paths   map[string]string
	engines map[string]*sqlite.Engine
	closed  bool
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

// Close closes all managed SQLite database handles and engines.
func (m *SQLiteManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	var errs []error
	for _, eng := range m.engines {
		if err := eng.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, db := range m.dbs {
		if err := db.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	m.engines = nil
	m.dbs = nil
	return errors.Join(errs...)
}

func (m *SQLiteManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Get("/_rawgo/sqlite/status", func(w http.ResponseWriter, _ *http.Request) {
		m.mu.Lock()
		openCount := len(m.dbs)
		m.mu.Unlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"driver":                    sqlite.DriverName,
			"primitive_version":         sqlite.Version,
			"format":                    "SQLite format 3",
			"cgo_enabled":               false,
			"open_databases":            openCount,
			"sqlite_version":            sqlite.SQLiteVersionNumber,
			"wal_supported":             true,
			"cte_window_supported":      true,
			"alter_table_supported":     true,
			"foreign_keys_supported":    true,
			"triggers_supported":        true,
			"views_supported":           true,
			"fts5_supported":            true,
			"attach_database_supported": true,
			"without_rowid_supported":   true,
			"json_tvf_supported":        true,
			"rtree_supported":           true,
		})
	})

	m.app.Router.Post("/api/sqlite/inspect", func(w http.ResponseWriter, r *http.Request) {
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
	})
}
