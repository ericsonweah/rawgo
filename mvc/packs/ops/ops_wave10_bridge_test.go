package ops_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestOpsPackWave10MLSTreeKEMReconcileAndVASSEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 28 {
		t.Fatalf("len(ops.Primitives()) = %d, want 28", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave10-pack-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave10.mls_reconcile_vass", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave10.mls_reconcile_vass): %v", err)
	}
	opRep, ok := opRes.(*opspack.MLSTreeKEMReconcileVASSReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ops/mls-reconcile-vass", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/mls-reconcile-vass status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep opspack.MLSTreeKEMReconcileVASSReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.CryptoVersion != "v0.3.0" ||
		rep.ReconcileVersion != "v0.3.0" ||
		rep.VASSVersion != "v0.2.0" ||
		rep.MLSLogNCiphertextCount != 3 ||
		!rep.MLSEpochSynchronizedOK ||
		!rep.MLSPostRemovalEvictionVerified ||
		rep.DoubleRatchetOutOfOrderDelivered != 4 ||
		!rep.DoubleRatchetReplayRejected ||
		!rep.ReconcileCASConflictRejected ||
		!rep.ReconcileOwnerGCCascadedOK ||
		!rep.WorkQueueDirtyProcessingSerializedOK ||
		!rep.VASSCoverableWitnessVerified ||
		!rep.VASSUnboundedOmegaWitnessVerified ||
		!rep.VASSBoundedMutexVerified {
		t.Fatalf("unexpected Wave 10 Ops report: %+v", rep)
	}
}
