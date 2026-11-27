package protocol_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestProtocolPackWave10QCLDPCCASCLPolarAndGraphQLEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := protocolpack.New()
	if got := len(pack.Primitives()); got != 12 {
		t.Fatalf("len(protocol.Primitives()) = %d, want 12", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "protocol-wave10-pack-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "protocol.wave10.ldpc_polar_graphql", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(protocol.wave10.ldpc_polar_graphql): %v", err)
	}
	opRep, ok := opRes.(*protocolpack.QCLDPCCASCLPolarGraphQLWave10Report)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/protocol/ldpc-polar-graphql", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/protocol/ldpc-polar-graphql = %d: %s", rec.Code, rec.Body.String())
	}

	var rep protocolpack.QCLDPCCASCLPolarGraphQLWave10Report
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.LDPCVersion != "v0.2.0" ||
		rep.PolarVersion != "v0.2.0" ||
		rep.GraphQLVersion != "v0.3.0" ||
		rep.QCLDPCTannerGirth < 6 ||
		rep.QCLDPCLayeredDecodedErrors != 0 ||
		rep.QCLDPCLayeredSpeedupRatio <= 1.3 ||
		!rep.PolarCRCPassed ||
		!rep.PolarRecoveredExactOK ||
		rep.PolarLazyClonesSaved <= 0 ||
		!rep.GraphQLOverBudgetBlocked ||
		!rep.GraphQLFragmentCycleBlocked ||
		!rep.GraphQLAPQMissThenHitVerified ||
		!rep.GraphQLDeferInitialHasNext ||
		rep.GraphQLDeferPatchCount != 2 {
		t.Fatalf("unexpected Wave 10 protocol report: %+v", rep)
	}
}
