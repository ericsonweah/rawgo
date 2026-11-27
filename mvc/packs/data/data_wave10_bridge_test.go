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

func TestDataPackWave10SQLiteV017TextCompressionAndCQRSEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	pack := datapack.New(datapack.Options{DatabaseFile: filepath.Join(tmpDir, "wave10.sqlite")})
	if got := len(pack.Primitives()); got != 48 {
		t.Fatalf("len(data.Primitives()) = %d, want 48", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "data-wave10-pack-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "data.wave10.qualify_lateral_zonemap_text_cqrs", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(data.wave10.qualify_lateral_zonemap_text_cqrs): %v", err)
	}
	opRep, ok := opRes.(*datapack.SQLiteV017TextCompressionCQRSReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/data/wave10-suite", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/data/wave10-suite = %d: %s", rec.Code, rec.Body.String())
	}

	var rep datapack.SQLiteV017TextCompressionCQRSReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.SQLiteVersion != "v0.17.0" ||
		rep.UkkonenVersion != "v0.2.0" ||
		rep.AhoVersion != "v0.2.0" ||
		rep.BitapVersion != "v0.2.0" ||
		rep.RePairVersion != "v0.2.0" ||
		rep.ArithCodeVersion != "v0.2.0" ||
		rep.SchemaRegVersion != "v0.2.0" ||
		rep.EventSourceVersion != "v0.2.0" ||
		rep.QualifyFilteredRows != 4 ||
		!rep.LateralNullPaddedPreserved ||
		rep.ZoneMapInt64SkipRatio <= 0.90 ||
		rep.ZoneMapStringSkipRatio <= 0.90 ||
		!rep.ZoneMapShadowReloadVerified ||
		!rep.AhoStreamParityVerified ||
		!rep.BitapDamerauTranspositionMatched ||
		!rep.RePairSLPSubstringExactOK ||
		rep.InterleavedRANSShannonGapBits >= 0.03 ||
		!rep.Order1BeatsOrder0Verified ||
		!rep.SchemaFullTransitiveCompatible ||
		!rep.SchemaLensRoundTripVerified ||
		rep.SnapshotVersionUsed != 10 ||
		rep.SnapshotDeltaEventsReplayed != 2 ||
		!rep.UpcasterImmutableRawLogOK ||
		rep.ProjectionExactOnceTotal != 3000 {
		t.Fatalf("unexpected Wave 10 data pack report: %+v", rep)
	}
}
