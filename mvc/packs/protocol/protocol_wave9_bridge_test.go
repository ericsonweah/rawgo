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

func TestProtocolPackWave9NetCalcAndWebRTCEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := protocolpack.New()
	if got := len(pack.Primitives()); got != 12 {
		t.Fatalf("len(protocol.Primitives()) = %d, want 12", got)
	}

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
		t.Fatalf("unexpected Wave 9 protocol report: %+v", rep)
	}
}
