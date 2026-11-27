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
)

func TestDataPackWave7SQLiteV014ParquetRoaringAndLRC(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-wave7-pack-secret-0123456789")
	pack := datapack.New(datapack.Options{DatabaseFile: filepath.Join(tmpDir, "wave7.sqlite")})
	if got := len(pack.Primitives()); got != 48 {
		t.Fatalf("len(data.Primitives()) = %d, want 48", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opOut, err := app.ExecuteOperation(ctx, "data.wave7.lakehouse_suite", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(data.wave7.lakehouse_suite): %v", err)
	}
	opRep, ok := opOut.(*datapack.SQLiteV014ParquetRoaringLRCReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opOut)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v014-parquet-roaring-lrc", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v014-parquet-roaring-lrc = %d: %s", rec.Code, rec.Body.String())
	}

	var rep datapack.SQLiteV014ParquetRoaringLRCReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.SQLiteVersion != "v0.17.0" ||
		rep.ParquetVersion != "v0.2.0" ||
		rep.RoaringVersion != "v0.2.0" ||
		rep.ErasureVersion != "v0.2.0" ||
		rep.BloomHashJoinFilteredRows == 0 ||
		rep.ParquetBloomPruned != 1 ||
		rep.ParquetZoneMapPruned != 1 ||
		!rep.Roaring64RoundTripVerified ||
		!rep.CauchyRSBlindSyndromeRepaired ||
		rep.LRCLocalRepairShardsRead != 3 ||
		!rep.LRCBlindSyndromeRepaired {
		t.Fatalf("unexpected Wave 7 data lakehouse report: %+v", rep)
	}
}
