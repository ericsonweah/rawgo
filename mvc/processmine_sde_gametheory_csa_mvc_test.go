package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/processmine"
)

func TestMVCProcessMineAlphaSDEMilsteinGameTheoryNashAndCSAKasaiLCPEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-148-Primitives-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("DB_DRIVER", "memory")
	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.ProcessMine == nil || app.SDE == nil || app.GameTheory == nil || app.CSA == nil {
		t.Fatalf("expected ProcessMine, SDE, GameTheory, and CSA managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Process Mining (Alpha Miner + Token-Replay Conformance + Bottlenecks)
	pmBody, _ := json.Marshal(map[string]any{
		"traces": []processmine.Trace{
			{
				CaseID: "case-1",
				Events: []processmine.TraceEvent{
					{Activity: "Submit", TimestampMs: 0},
					{Activity: "Verify", TimestampMs: 100},
					{Activity: "Settle", TimestampMs: 800},
				},
			},
		},
	})
	resp1, err := http.Post(srv.URL+"/api/processmine/discover", "application/json", bytes.NewReader(pmBody))
	if err != nil {
		t.Fatalf("POST /api/processmine/discover: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/processmine/discover, got %d", resp1.StatusCode)
	}
	var pmRes struct {
		Conformance processmine.ConformanceReport `json:"conformance"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&pmRes); err != nil {
		t.Fatalf("decode processmine response: %v", err)
	}
	if pmRes.Conformance.Fitness != 1.0 {
		t.Fatalf("expected token-replay fitness 1.0, got %.4f", pmRes.Conformance.Fitness)
	}

	// 2. Track 2: Stochastic Calculus (Black-Scholes Analytical & Antithetic Monte-Carlo Greeks)
	sdeBody, _ := json.Marshal(map[string]any{
		"spot":     100.0,
		"strike":   100.0,
		"rate":     0.05,
		"sigma":    0.20,
		"maturity": 1.0,
		"pairs":    5000,
	})
	resp2, err := http.Post(srv.URL+"/api/sde/black-scholes", "application/json", bytes.NewReader(sdeBody))
	if err != nil {
		t.Fatalf("POST /api/sde/black-scholes: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/sde/black-scholes, got %d", resp2.StatusCode)
	}
	var sdeRes struct {
		Analytical struct {
			CallPrice float64 `json:"call_price"`
		} `json:"analytical"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&sdeRes); err != nil {
		t.Fatalf("decode sde response: %v", err)
	}
	if math.Abs(sdeRes.Analytical.CallPrice-10.4506) > 1e-3 {
		t.Fatalf("expected Black-Scholes Call ~ 10.4506, got %.4f", sdeRes.Analytical.CallPrice)
	}

	// 3. Track 3: Game-Theoretic Regret Matching & Bimatrix Nash Equilibria
	gtBody, _ := json.Marshal(map[string]any{
		"payoff_a": [][]float64{{2, 0}, {0, 1}},
		"payoff_b": [][]float64{{1, 0}, {0, 2}},
	})
	resp3, err := http.Post(srv.URL+"/api/gametheory/solve", "application/json", bytes.NewReader(gtBody))
	if err != nil {
		t.Fatalf("POST /api/gametheory/solve: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/gametheory/solve, got %d", resp3.StatusCode)
	}
	var gtRes struct {
		Equilibria []map[string]any `json:"equilibria"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&gtRes); err != nil {
		t.Fatalf("decode gametheory response: %v", err)
	}
	if len(gtRes.Equilibria) != 3 {
		t.Fatalf("expected 3 Nash equilibria in Battle of the Sexes, got %d", len(gtRes.Equilibria))
	}

	// 4. Track 4: Compressed Suffix Array (Grossi-Vitter Psi, Kasai LCP & Maximal Exact Matches)
	csaBody, _ := json.Marshal(map[string]any{
		"reference": "banana_bandana_bananas",
		"query":     "xyz_bandana_123",
		"min_len":   6,
	})
	resp4, err := http.Post(srv.URL+"/api/csa/align", "application/json", bytes.NewReader(csaBody))
	if err != nil {
		t.Fatalf("POST /api/csa/align: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/csa/align, got %d", resp4.StatusCode)
	}
	var csaRes struct {
		LRS    string `json:"lrs"`
		LRSLen int    `json:"lrs_len"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&csaRes); err != nil {
		t.Fatalf("decode csa response: %v", err)
	}
	if csaRes.LRS != "ana_ban" || csaRes.LRSLen != 7 {
		t.Fatalf("expected LRS ('ana_ban', 7), got (%q, %d)", csaRes.LRS, csaRes.LRSLen)
	}
}
