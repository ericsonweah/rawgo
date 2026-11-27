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

func TestDataPackWave9SQLiteV016FSTSAISCSAShardingEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	pack := datapack.New(datapack.Options{DatabaseFile: filepath.Join(tmpDir, "wave9.sqlite")})
	if got := len(pack.Primitives()); got != 48 {
		t.Fatalf("len(data.Primitives()) = %d, want 48", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-wave9-pack-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "data.wave9.sqlite_fst_sais_csa_sharding", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(data.wave9.sqlite_fst_sais_csa_sharding): %v", err)
	}
	opRep, ok := opRes.(*datapack.SQLiteV016FSTSAISCSAShardingReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v016-fst-sais-csa-sharding", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v016-fst-sais-csa-sharding = %d: %s", rec.Code, rec.Body.String())
	}

	var rep datapack.SQLiteV016FSTSAISCSAShardingReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.SQLiteVersion != "v0.17.0" ||
		rep.FSTVersion != "v0.2.0" ||
		rep.SAISVersion != "v0.2.0" ||
		rep.CSAVersion != "v0.2.0" ||
		rep.ShardingVersion != "v0.2.0" ||
		!rep.AQEBroadcastConverted ||
		!rep.AQESkewDetected ||
		!rep.IVMParityVerified ||
		rep.PivotRowsReturned != 2 ||
		rep.UnpivotRoundTripRows != 4 ||
		rep.FSTCommonPrefixes != 3 ||
		rep.FSTFuzzyDamerauHits < 1 ||
		!rep.SAISLCEVerified ||
		!rep.CSAExtractExactOK ||
		rep.MaglevTableSize != 65537 ||
		!rep.ShardSplitParityVerified ||
		rep.ShardSplitCounterExact != 150 {
		t.Fatalf("unexpected Wave 9 data pack report: %+v", rep)
	}
}
