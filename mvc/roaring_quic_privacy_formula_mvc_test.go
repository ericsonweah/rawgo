package mvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/faker"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/search"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

func TestMVCRoaringBitmapsQUICTransportDifferentialPrivacyAndReactiveFormulaDAGEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-100-Primitives-Milestone")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)
	app, err := New(Options{
		DataDir: tmpDir,
		Config:  cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	if len(IntegratedPrimitives()) < 100 {
		t.Fatalf("expected >= 100 IntegratedPrimitives milestone, got %d", len(IntegratedPrimitives()))
	}

	// =========================================================================
	// 1. Roaring Bitmaps Multi-Attribute Facet Index & Search Roaring Accelerator
	// =========================================================================
	for _, doc := range []struct {
		id     uint32
		terms  []string
		facets map[string]string
	}{
		{101, []string{"roaring", "simd", "analytics"}, map[string]string{"region": "us-east", "tier": "enterprise"}},
		{102, []string{"roaring", "simd", "search"}, map[string]string{"region": "eu-west", "tier": "enterprise"}},
		{103, []string{"roaring", "legacy"}, map[string]string{"region": "us-east", "tier": "free"}},
	} {
		b, _ := json.Marshal(map[string]any{
			"doc_id": doc.id,
			"terms":  doc.terms,
			"facets": doc.facets,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/roaring/index", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/roaring/index status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	qBody, _ := json.Marshal(map[string]any{
		"must_terms":  []string{"roaring", "simd"},
		"must_facets": map[string][]string{"tier": {"enterprise"}},
		"not_terms":   []string{"legacy"},
	})
	qReq := httptest.NewRequest(http.MethodPost, "/api/roaring/query", bytes.NewReader(qBody))
	qReq.Header.Set("Content-Type", "application/json")
	qRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("POST /api/roaring/query status=%d body=%s", qRec.Code, qRec.Body.String())
	}
	var qResp struct {
		Count  int                         `json:"count"`
		DocIDs []uint32                    `json:"doc_ids"`
		Facets map[string]map[string]int64 `json:"facets"`
	}
	if err := json.Unmarshal(qRec.Body.Bytes(), &qResp); err != nil {
		t.Fatalf("unmarshal roaring query: %v", err)
	}
	if qResp.Count != 2 || qResp.Facets["tier"]["enterprise"] != 2 {
		t.Fatalf("unexpected roaring query response: %+v", qResp)
	}

	// Also verify app.Search.BuildRoaringFacetAccelerator()
	_ = app.Search.Index(ctx, search.Document{
		ID:     "s-1",
		Fields: map[string]string{"title": "roaring bitmap search"},
		Facets: map[string][]string{"env": {"prod"}},
	})
	acc := app.Search.BuildRoaringFacetAccelerator()
	matched, _ := acc.FilterDocs([]string{"roar"}, []search.TermFilter{{Field: "env", Values: []string{"prod"}}}, nil)
	if len(matched) != 1 || matched[0] != "s-1" {
		t.Fatalf("expected search RoaringFacetAccelerator match s-1, got %v", matched)
	}

	// =========================================================================
	// 2. QUIC/HTTP3 Multiplexed Stream Transport, Congestion Control & UDP Demux
	// =========================================================================
	sealedPkt := app.QUIC.SealStreamPacket(1, 8, 0, true, []byte("H3-STREAM-8-OK"))
	qIngestBody, _ := json.Marshal(map[string]any{
		"packet_base64": base64.StdEncoding.EncodeToString(sealedPkt),
	})
	qIngestReq := httptest.NewRequest(http.MethodPost, "/api/quic/ingest", bytes.NewReader(qIngestBody))
	qIngestReq.Header.Set("Content-Type", "application/json")
	qIngestRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, qIngestRec, qIngestReq)
	if qIngestRec.Code != http.StatusOK {
		t.Fatalf("POST /api/quic/ingest status=%d body=%s", qIngestRec.Code, qIngestRec.Body.String())
	}
	var quicResp struct {
		Streams map[string]string `json:"streams"`
	}
	if err := json.Unmarshal(qIngestRec.Body.Bytes(), &quicResp); err != nil {
		t.Fatalf("unmarshal quic ingest response: %v", err)
	}
	if quicResp.Streams["8"] != "H3-STREAM-8-OK" {
		t.Fatalf("unexpected QUIC stream 8 payload: %+v", quicResp)
	}

	sid, udpStreamBytes, err := app.QUIC.UDPDemuxer().PushChunk(rawudp.EncodeQUICStreamChunk(rawudp.QUICStreamChunk{
		StreamID: 4,
		Offset:   0,
		Fin:      true,
		Data:     []byte("udp-mux-ok"),
	}))
	if err != nil || sid != 4 || string(udpStreamBytes) != "udp-mux-ok" {
		t.Fatalf("unexpected UDP QUIC demux output: sid=%d data=%q err=%v", sid, string(udpStreamBytes), err)
	}

	// =========================================================================
	// 3. Differential Privacy, k-Anonymity, FedAvg & Faker Synthetic Cohort
	// =========================================================================
	fedBody, _ := json.Marshal(map[string]any{
		"updates": []privacy.ClientUpdate{
			{ClientID: "edge-1", NumSamples: 100, Weights: []float64{1.0, 2.0}},
			{ClientID: "edge-2", NumSamples: 100, Weights: []float64{1.4, 2.2}},
		},
		"epsilon": 1.0,
		"delta":   1e-5,
	})
	fedReq := httptest.NewRequest(http.MethodPost, "/api/privacy/fedavg", bytes.NewReader(fedBody))
	fedReq.Header.Set("Content-Type", "application/json")
	fedRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, fedRec, fedReq)
	if fedRec.Code != http.StatusOK {
		t.Fatalf("POST /api/privacy/fedavg status=%d body=%s", fedRec.Code, fedRec.Body.String())
	}
	cohort := app.Privacy.SynthesizeCohort([]map[string]any{
		{"email": "u1@example.com", "zip": "94105", "age": 25, "salary": 110000.0},
		{"email": "u2@example.com", "zip": "94108", "age": 29, "salary": 115000.0},
	}, faker.DPSyntheticSpec{
		Seed:       123,
		Epsilon:    1.0,
		KAnonymity: 2,
		DirectDrop: []string{"email"},
	})
	if len(cohort) != 2 {
		t.Fatalf("expected 2 k-anonymous synthetic cohort records, got %d", len(cohort))
	}

	// =========================================================================
	// 4. Reactive Dataflow Spreadsheet, Formula DAG & Live DOM Morph Sync
	// =========================================================================
	var liveFragments []string
	app.Formula.LiveBridge().OnBroadcast(func(sheetID string, deltas []live.LiveFormulaCellDelta, htmlFragment string) {
		liveFragments = append(liveFragments, htmlFragment)
	})

	for _, op := range []map[string]any{
		{"sheet_id": "cfo-model", "cell": "A1", "value": 1000.0},
		{"sheet_id": "cfo-model", "cell": "A2", "value": 2500.0},
		{"sheet_id": "cfo-model", "cell": "B1", "formula": "=SUM(A1:A2)"},
		{"sheet_id": "cfo-model", "cell": "A1", "value": 1500.0},
	} {
		b, _ := json.Marshal(op)
		req := httptest.NewRequest(http.MethodPost, "/api/formula/set", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/formula/set status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	if got := app.Formula.Sheet("cfo-model").Get("B1"); got != 4000 {
		t.Fatalf("expected reactive B1=4000 after A1 update, got %v", got)
	}
	if len(liveFragments) == 0 || !strings.Contains(liveFragments[len(liveFragments)-1], `data-value="4000.0000"`) {
		t.Fatalf("expected Live DOM morph fragment with B1=4000.0000, got %v", liveFragments)
	}
}
