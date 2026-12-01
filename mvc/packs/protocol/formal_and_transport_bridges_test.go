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

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := protocolpack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}

func TestProbeQUICV030MigrationZeroRTTAndDatagram(t *testing.T) {
	rep, err := protocolpack.ProbeQUICV030MigrationZeroRTTAndDatagram()
	if err != nil {
		t.Fatalf("ProbeQUICV030MigrationZeroRTTAndDatagram: %v", err)
	}
	if rep.Version != "v0.3.0" || !rep.AllVerified ||
		rep.MigrationCount != 1 || !rep.AntiAmplificationEnforced || !rep.PathChallengeResponseVerified ||
		!rep.ZeroRTTFirstAccepted || !rep.ZeroRTTReplayRejected || !rep.ZeroRTTUnsafeMethodRejected ||
		rep.NegotiatedMaxDatagramSize != 1200 || !rep.DatagramRoundTripVerified {
		t.Fatalf("unexpected QUIC v0.3.0 probe report: %+v", rep)
	}
}

func TestProtocolPackWave8RaptorDisruptorAndSTM(t *testing.T) {
	ctx := context.Background()

	pack := protocolpack.New()
	if got := len(pack.Primitives()); got != 51 {
		t.Fatalf("len(protocol.Primitives()) = %d, want 51", got)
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
		t.Fatalf("unexpected Raptor-Disruptor-STM report: %+v", rep)
	}
}

func TestProtocolPackWave9NetCalcAndWebRTCEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := protocolpack.New()

	cfg := config.New()
	cfg.Set("APP_SECRET", "protocol-wave9-pack-secret-0123456789")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "protocol.wave9.netcalc_webrtc", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(protocol.wave9.netcalc_webrtc): %v", err)
	}
	opRep, ok := opRes.(*protocolpack.NetCalcWebRTCWave9Report)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/protocol/netcalc-webrtc", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/protocol/netcalc-webrtc = %d: %s", rec.Code, rec.Body.String())
	}

	var rep protocolpack.NetCalcWebRTCWave9Report
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.NetCalcVersion != "v0.2.0" ||
		rep.WebRTCVersion != "v0.2.0" ||
		rep.TandemHopCount != 3 ||
		!rep.PBOOStrictlyTighter ||
		!rep.STUNIntegrityAndCRCOK ||
		!rep.ICELitePrflxSynthesized ||
		!rep.DCEPOpenRoundTripOK ||
		!rep.UDPDataChannelDelivered ||
		rep.UDPDataChannelMessagesRecv != 2 {
		t.Fatalf("unexpected NetCalc-WebRTC report: %+v", rep)
	}
}

func TestProtocolPackWave10QCLDPCCASCLPolarAndGraphQLEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := protocolpack.New()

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
		t.Fatalf("unexpected QC-LDPC-Polar-GraphQL report: %+v", rep)
	}
}
