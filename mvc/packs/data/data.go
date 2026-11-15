// Package data provides an opt-in Persistence & Search domain composition pack
// (pure-Go SQLite3, SQL Query Builder/ORM, and BM25F Full-Text Search) for github.com/ericsonweah/rawgo/mvc/core.
package data

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/search"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

// Options configures the Data & Search Extension pack.
type Options struct {
	DatabaseFile string
	SearchOpts   *search.Options
}

// Pack attaches rawgo-sqlite, rawgo-sql, and rawgo-search onto a core.App instance.
type Pack struct {
	opts       Options
	SQLitePath string
	SQLiteDB   *sql.DB
	RawSQL     *rawsql.DB
	Search     *search.Engine
}

// New creates an opt-in Data + Search Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "data" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "sqlite", ModulePath: "github.com/ericsonweah/rawgo/primitives/sqlite", Version: "v0.11.0"},
		{Name: "sql", ModulePath: "github.com/ericsonweah/rawgo/primitives/sql", Version: "v0.3.0"},
		{Name: "search", ModulePath: "github.com/ericsonweah/rawgo/primitives/search", Version: "v0.1.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	dbFile := p.opts.DatabaseFile
	if dbFile == "" {
		dbFile = filepath.Join(app.DataDir, "sqlite", "core.sqlite")
	}
	if dbFile != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
			return err
		}
	}
	db, err := sqlite.Open(dbFile)
	if err != nil {
		return err
	}
	rawSQLDB, err := rawsql.OpenDB(db, rawsql.SQLite)
	if err != nil {
		_ = db.Close()
		return err
	}
	p.SQLitePath = dbFile
	p.SQLiteDB = db
	p.RawSQL = rawSQLDB

	var sOpts search.Options
	if p.opts.SearchOpts != nil {
		sOpts = *p.opts.SearchOpts
	}
	p.Search = search.NewMemory(sOpts)

	app.Health.Register("sqlite", func(ctx context.Context) error {
		return p.SQLiteDB.PingContext(ctx)
	})
	app.Router.Handle(http.MethodGet, "/_packs/data/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":           "data",
			"sqlite_driver":  sqlite.DriverName,
			"sqlite_version": sqlite.Version,
			"sqlite_path":    p.SQLitePath,
			"sql_dialects":   []string{rawsql.MySQL.Name(), rawsql.Postgres.Name(), "sqlite"},
		})
	}))
	return nil
}

func (p *Pack) Start(_ context.Context) error { return nil }

func (p *Pack) Shutdown(_ context.Context) error {
	if p.Search != nil {
		_ = p.Search.Close()
	}
	if p.SQLiteDB != nil {
		return p.SQLiteDB.Close()
	}
	return nil
}
