package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/choreography"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/hott"
	"github.com/ericsonweah/rawgo/primitives/rhmpc"
	"github.com/ericsonweah/rawgo/primitives/waveletrg"
)

func TestWave23MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave23MVC",
		"APP_SECRET": "wave23-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave23HoTTRHMPCWaveletRGAndChoreographyRuntime()

	hottRep, err := bundle.VerifyPushoutMergeHoTT(hott.HoTTPushoutMergeSpec{
		MergeName: "mvc-diamond-pushout",
		Preset:    "commuting_cubical_pushout_diamond",
	})
	if err != nil || !hottRep.GatePassed || !hottRep.KanSquareFillable {
		t.Fatalf("VerifyPushoutMergeHoTT failed: err=%v rep=%+v", err, hottRep)
	}

	mpcRep, err := bundle.OptimizeHorizonRHMPC(rhmpc.HostMPCSpec{
		ControllerName: "mvc-rhmpc-prewarm",
		Preset:         "anticipation_spike_smooth_prewarm",
		HorizonSteps:   8,
	})
	if err != nil || !mpcRep.GateAllowed || !mpcRep.ADMMConverged {
		t.Fatalf("OptimizeHorizonRHMPC failed: err=%v rep=%+v", err, mpcRep)
	}

	wrgRep, err := bundle.AnalyzeCascadeWaveletRG(waveletrg.WaveletRGSpec{
		StreamName: "mvc-cascade-stream",
		Preset:     "multifractal_binomial_microburst_cascade",
	})
	if err != nil || !wrgRep.CascadeAnomalyDetected || !wrgRep.ParsevalExactVerified {
		t.Fatalf("AnalyzeCascadeWaveletRG failed: err=%v rep=%+v", err, wrgRep)
	}

	mpstRep, err := bundle.CompileChoreographyMPST(choreography.ChoreographySpec{
		ProtocolName: "mvc-3party-cutover",
		Preset:       "realizable_three_party_canary_cutover",
	})
	if err != nil || !mpstRep.GatePassed || !mpstRep.KnowledgeOfChoiceValid || !mpstRep.OrphanMessageFree {
		t.Fatalf("CompileChoreographyMPST failed: err=%v rep=%+v", err, mpstRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave23.hott.verify_pushout_merge", map[string]any{
		"spec": hott.HoTTPushoutMergeSpec{Preset: "commuting_cubical_pushout_diamond"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave23.hott.verify_pushout_merge: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/hott/verify?preset=commuting_cubical_pushout_diamond", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/hott/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}
