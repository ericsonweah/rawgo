package mvc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/cdc"
	"github.com/ericsonweah/rawgo/primitives/config"
	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/discovery"
)

func TestWave12GeoDNSEnclaveCDCAndAutoscalerRuntimeComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave12MVC",
		"APP_SECRET": "wave12-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	bundle := app.RegisterWave12GeoDNSEnclaveCDCAndAutoscalerRuntime(nil, nil, nil)

	// 1. Geo-DNS resolution route
	bundle.GeoDNS.UpsertPolicy(discovery.GeoRoutingPolicy{
		PolicyID:       "geo_mvc",
		Domain:         "mvc12.rawgo.test",
		Enabled:        true,
		LatencyBiasPct: 85,
		Endpoints: []discovery.GeoEndpoint{
			{EndpointID: "iad", Region: "us-east", TargetHost: "iad.mvc12.test", Weight: 100, ObservedLatencyMS: 10, Healthy: true},
			{EndpointID: "fra", Region: "eu-central", TargetHost: "fra.mvc12.test", Weight: 100, ObservedLatencyMS: 12, Healthy: true},
		},
	})
	geoRec := httptest.NewRecorder()
	geoReq := httptest.NewRequest(http.MethodGet, "http://mvc12.rawgo.test/_rawgo/geodns/resolve?policy_id=geo_mvc&client_region=eu-central", nil)
	app.Router.ServeHTTP(geoRec, geoReq)
	if geoRec.Code != http.StatusOK || !strings.Contains(geoRec.Body.String(), `"selected_region":"eu-central"`) {
		t.Fatalf("expected eu-central Geo-DNS resolution on MVC route, got code=%d body=%s", geoRec.Code, geoRec.Body.String())
	}

	// 2. Enclave PCR quote verification via bundle
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC()
	regs := crypto.HostMeasurementRegisters{
		EnclaveProfile: "tpm2-quote",
		PCR0Hex:        strings.Repeat("a", 64),
		PCR4Hex:        strings.Repeat("b", 64),
		PCR7Hex:        strings.Repeat("c", 64),
	}
	q, err := crypto.GenerateHostAttestationQuote("srv_mvc_1", "nonce123", regs, priv, now)
	if err != nil {
		t.Fatalf("GenerateHostAttestationQuote: %v", err)
	}
	if err := bundle.VerifyQuote(q, "nonce123", crypto.AttestationBaselinePolicy{AllowedPCR4: []string{regs.PCR4Hex}}, now); err != nil {
		t.Fatalf("VerifyQuote failed: %v", err)
	}

	// 3. Immutable CDC stream + replay operation
	bundle.CDCStream.AppendMutation("org_mvc", "service", "svc_1", cdc.CDCOpInsert, "op@fpl.test", map[string]any{"replicas": 2}, now)
	rawRep, err := app.ExecuteOperation(ctx, "wave12.cdc.replay", map[string]any{"tenant_id": "org_mvc", "entity_type": "service"})
	if err != nil {
		t.Fatalf("wave12.cdc.replay: %v", err)
	}
	if rep := rawRep.(cdc.ReplayProjectionResult); rep.ActiveEntityCount != 1 || !rep.ChainVerified {
		t.Fatalf("unexpected CDC replay result: %+v", rep)
	}

	// 4. PID Replica Autoscaler operation
	bundle.Autoscaler.ConfigurePolicy(pidcontrol.AutoscalerPolicy{
		ScopeID:            "env_mvc",
		Enabled:            true,
		MinReplicas:        1,
		MaxReplicas:        5,
		TargetP95LatencyMS: 80,
	})
	rawScale, err := app.ExecuteOperation(ctx, "wave12.autoscaler.evaluate", map[string]any{
		"scope_id":          "env_mvc",
		"p95_latency_ms":    240.0,
		"active_in_flight":  int64(32),
		"queue_lag":         int64(60),
	})
	if err != nil {
		t.Fatalf("wave12.autoscaler.evaluate: %v", err)
	}
	if dec := rawScale.(pidcontrol.AutoscaleDecision); dec.Action != "scale_out" || dec.DesiredReplicas <= 1 {
		t.Fatalf("expected PID scale_out via MVC operation, got %+v", dec)
	}
}
