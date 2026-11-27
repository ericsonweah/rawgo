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

func TestProtocolPackWave8RaptorDisruptorAndSTM(t *testing.T) {
	ctx := context.Background()

	pack := protocolpack.New()
	if got := len(pack.Primitives()); got != 50 {
		t.Fatalf("len(protocol.Primitives()) = %d, want 50", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "protocol-pack-wave8-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "protocol.wave8.raptor_disruptor_stm", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(protocol.wave8.raptor_disruptor_stm): %v", err)
	}
	opRep, ok := opRes.(*protocolpack.RaptorDisruptorSTMReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/protocol/raptor-disruptor-stm", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/protocol/raptor-disruptor-stm = %d: %s", rec.Code, rec.Body.String())
	}

	var rep protocolpack.RaptorDisruptorSTMReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.FountainVersion != "v0.2.0" ||
		rep.DisruptorVersion != "v0.2.0" ||
		rep.STMVersion != "v0.2.0" ||
		!rep.RaptorRecoveredExact ||
		rep.RaptorPacketsDropped == 0 ||
		!rep.DiamondStageOrderingVerified ||
		rep.WorkPoolEventsProcessed != 24 ||
		!rep.STMAlwaysInvariantEnforced ||
		!rep.STMTChanSelectAndTMapConsistent {
		t.Fatalf("unexpected Wave 8 protocol report: %+v", rep)
	}
}
