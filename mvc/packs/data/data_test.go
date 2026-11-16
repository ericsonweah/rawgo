package data_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestDataPackSQLiteV0120StrictExpressionIndexAndPercentiles(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "pack_v0120.sqlite")

	eng, err := sqlite.OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("sqlite.OpenEngine: %v", err)
	}
	probe, err := datapack.ProbeSQLiteV0120Capabilities(ctx, eng)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("ProbeSQLiteV0120Capabilities: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}
	if probe.Version != "v0.16.0" || !probe.StrictTypeEnforced || probe.CoveringExprIndexTableLookups != 0 ||
		probe.PercentileContP50 != 25.0 || probe.MedianValue != 25.0 || probe.ModeStatus != "ok" {
		t.Fatalf("unexpected ProbeSQLiteV0120Capabilities result: %+v", probe)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-pack-v0120-secret-0123456789")
	pack := datapack.New(datapack.Options{DatabaseFile: dbPath})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if got := pack.Primitives()[0].Version; got != "v0.16.0" {
		t.Fatalf("pack.Primitives()[0].Version = %q, want v0.16.0", got)
	}
	if got := len(pack.Primitives()); got != 15 {
		t.Fatalf("len(pack.Primitives()) = %d, want 15", got)
	}

	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_packs/data/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /_packs/data/status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status["sqlite_version"] != "v0.16.0" ||
		status["expression_indexes_supported"] != true ||
		status["strict_tables_supported"] != true ||
		status["ordered_set_percentiles_supported"] != true ||
		status["vectorized_batch_supported"] != true ||
		status["window_exclude_supported"] != true ||
		status["row_value_seek_supported"] != true {
		t.Fatalf("unexpected /_packs/data/status payload: %+v", status)
	}
}
