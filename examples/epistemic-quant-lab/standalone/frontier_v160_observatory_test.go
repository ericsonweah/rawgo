package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func TestExecuteFrontierV160SuiteBitExactDeterminismAndObservatory7Panels(t *testing.T) {
	ledStand := ledger.NewEngine()
	ledMVC := ledger.NewEngine()

	req := FrontierV160Request{
		RunID:                  "unit-v160-42",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		DGOrderP:               3,
	}

	repStand, err := ExecuteFrontierV160Suite("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV160Suite standalone: %v", err)
	}
	repMVC, err := ExecuteFrontierV160Suite("mvc", ledMVC, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV160Suite mvc: %v", err)
	}

	if !repStand.AllTracksCertifiedOK || !repMVC.AllTracksCertifiedOK {
		t.Fatalf("expected AllTracksCertifiedOK=true: standalone=%+v mvc=%+v", repStand, repMVC)
	}
	if repStand.SeedCashMinor != 17_500_000 || repStand.PostHoldCashMinor+repStand.RequiredMarginMinor != repStand.SeedCashMinor {
		t.Fatalf("conservation mismatch: seed=%d cash=%d hold=%d",
			repStand.SeedCashMinor, repStand.PostHoldCashMinor, repStand.RequiredMarginMinor)
	}
	if gotCash := ledStand.Balance("lab:standalone:v160:unit-v160-42:cash"); gotCash != repStand.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:standalone:v160:unit-v160-42:cash balance=%d, got %d",
			repStand.PostHoldCashMinor, gotCash)
	}
	if gotCashMVC := ledMVC.Balance("lab:mvc:v160:unit-v160-42:cash"); gotCashMVC != repMVC.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:mvc:v160:unit-v160-42:cash balance=%d, got %d",
			repMVC.PostHoldCashMinor, gotCashMVC)
	}
	if repStand.PinTPararealIterations != 12 || repStand.PinTMGRITFCF2LIterations != 8 {
		t.Fatalf("unexpected PinT iteration counts: parareal=%d mgrit2L=%d",
			repStand.PinTPararealIterations, repStand.PinTMGRITFCF2LIterations)
	}
	if repStand.BFVDecryptedInnerProductModT != repStand.BFVExpectedInnerProductModT {
		t.Fatalf("BFV inner product mismatch: got %d want %d",
			repStand.BFVDecryptedInnerProductModT, repStand.BFVExpectedInnerProductModT)
	}

	normStand := repStand
	normMVC := repMVC
	normStand.Mode = ""
	normMVC.Mode = ""
	if !reflect.DeepEqual(normStand, normMVC) {
		t.Fatalf("standalone <-> mvc FrontierV160Report not bit-exact:\nstand=%+v\nmvc=%+v", normStand, normMVC)
	}

	// Verify 7-Panel Observatory HTML + 6th Workbench Tab + 100/100 WCAG 2.2 AA audit
	ctx := context.Background()
	srv, err := NewLabServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewLabServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	baseURL := "http://" + srv.Addr()
	rawBody, _ := json.Marshal(FrontierV160Request{
		RunID:                  "http-v160-1",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		DGOrderP:               3,
	})
	httpResp, err := http.Post(baseURL+"/api/lab/frontier-v160", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("POST /api/lab/frontier-v160: %v", err)
	}
	respBytes, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/lab/frontier-v160 status=%d: %s", httpResp.StatusCode, string(respBytes))
	}

	obsResp, err := http.Get(baseURL + "/lab/observatory")
	if err != nil {
		t.Fatalf("GET /lab/observatory: %v", err)
	}
	obsBytes, _ := io.ReadAll(obsResp.Body)
	obsResp.Body.Close()
	obsHTML := string(obsBytes)
	if strings.Contains(obsHTML, "%!") {
		t.Fatalf("RenderObservatoryPageHTML contains fmt.Sprintf formatting defect: %%!")
	}
	for _, want := range []string{
		"RawGo v1.12.0 — Philosophical, Topological &amp; Quantitative Visual Observatory",
		"wave6-directed-dg-pint-fhe",
		`id="panel-wave6-heading"`,
		`id="svg-directed-buchi-octagon"`,
		`id="canvas-dg-mgrit-pillar1"`,
		`id="select-wave6-mode"`,
		`value="dg-shock"`,
		`value="mgrit-pillar1"`,
		`id="btn-v160-resolve"`,
		`id="v160-live-status"`,
		`id="obs-v160-bigint-conservation"`,
	} {
		if !strings.Contains(obsHTML, want) {
			t.Fatalf("/lab/observatory missing expected marker %q", want)
		}
	}

	snap, err := BuildObservatorySnapshot("standalone", ledger.NewEngine())
	if err != nil {
		t.Fatalf("BuildObservatorySnapshot: %v", err)
	}
	comp := &ObservatoryLiveComponent{Mode: "standalone", Snapshot: snap}
	if err := comp.Mount(ctx, nil); err != nil {
		t.Fatalf("comp.Mount: %v", err)
	}
	if err := comp.SelectTab(ctx, live.Params{"tab": "wave6-directed-dg-pint-fhe"}); err != nil {
		t.Fatalf("comp.SelectTab wave6: %v", err)
	}
	frag, err := comp.Render(ctx)
	if err != nil {
		t.Fatalf("comp.Render: %v", err)
	}
	a11y := live.AuditComponentHTML("obs-v160-standalone", comp.Name(), string(frag))
	if !a11y.Passed || a11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on 6-tab ObservatoryLiveComponent, got %+v", a11y)
	}
}
