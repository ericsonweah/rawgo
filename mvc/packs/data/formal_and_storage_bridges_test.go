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

// --- Consolidated from data_consolidated_bridge_test.go ---

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := datapack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}

// --- Consolidated from data_wave10_bridge_test.go ---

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

// --- Consolidated from data_wave6_bridge_test.go ---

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

// --- Consolidated from data_wave7_bridge_test.go ---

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

// --- Consolidated from data_wave8_bridge_test.go ---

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

// --- Consolidated from data_wave9_bridge_test.go ---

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
