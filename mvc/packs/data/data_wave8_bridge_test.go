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

func TestDataPackWave8SQLiteV015OLAPFMIndexAndSuccinct(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-wave8-pack-secret-0123456789")
	pack := datapack.New(datapack.Options{DatabaseFile: filepath.Join(tmpDir, "wave8.sqlite")})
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

	opOut, err := app.ExecuteOperation(ctx, "data.wave8.sqlite_olap_fmindex_succinct", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(data.wave8.sqlite_olap_fmindex_succinct): %v", err)
	}
	opRep, ok := opOut.(*datapack.SQLiteV015OLAPFMIndexSuccinctReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opOut)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/data/sqlite-v015-olap-fmindex-succinct", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/sqlite-v015-olap-fmindex-succinct = %d: %s", rec.Code, rec.Body.String())
	}

	var rep datapack.SQLiteV015OLAPFMIndexSuccinctReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.SQLiteVersion != "v0.17.0" ||
		rep.OLAPVersion != "v0.2.0" ||
		rep.FMIndexVersion != "v0.2.0" ||
		rep.SuccinctVersion != "v0.2.0" ||
		rep.MergeReturningRows != 3 ||
		!rep.MorselParityVerified ||
		rep.PGQMinFeeBps != 4 ||
		rep.CubeCuboidCount != 8 ||
		!rep.WaveletFMLosslessExtractVerified ||
		!rep.BidiFMExtendVerified ||
		!rep.CompactRankSelectBijectionOK ||
		!rep.SuccinctRMQVerified ||
		!rep.LOUDSLCAVerified {
		t.Fatalf("unexpected Wave 8 data pack report: %+v", rep)
	}
}
