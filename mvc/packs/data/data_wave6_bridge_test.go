package data_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

func TestProbeSQLiteV013VectorizedCDCAndPeritextAndPackEndpoint(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "wave6_v0130.sqlite")

	eng, err := sqlite.OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("sqlite.OpenEngine: %v", err)
	}
	rep, err := datapack.ProbeSQLiteV013VectorizedCDCAndPeritext(ctx, eng)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("ProbeSQLiteV013VectorizedCDCAndPeritext: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}

	if rep.SQLiteVersion != "v0.17.0" || rep.CDCVersion != "v0.2.0" || rep.CRDTVersion != "v0.3.0" {
		t.Fatalf("unexpected versions: %+v", rep)
	}
	if !rep.AllVerified || rep.VectorizedGroupByBatches < 1 || rep.VectorizedHashJoinMatchedRows != 600 ||
		!rep.WindowExcludeVerified || !rep.RowValueSeekIndexed || rep.RowValueSeekRows != 2 ||
		!rep.CDCSinkDigestMatch || rep.CDCDuplicateAnomalies != 0 ||
		!rep.OutboxDedupIgnored || !rep.OutboxDLQRequeued ||
		!rep.PeritextConverged || !rep.MoveTreeCycleFreeConverged {
		t.Fatalf("incomplete data Wave 6 verification report: %+v", rep)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-wave6-pack-secret-0123456789")
	pack := datapack.New(datapack.Options{DatabaseFile: filepath.Join(tmpDir, "app.sqlite")})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v013-cdc-crdt", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v013-cdc-crdt = %d, body=%s", rec.Code, rec.Body.String())
	}
	var httpRep datapack.SQLiteV013CDCAndPeritextReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !httpRep.AllVerified || httpRep.PeritextConvergedText != "Hello RawGo World" {
		t.Fatalf("unexpected HTTP report: %+v", httpRep)
	}
}
