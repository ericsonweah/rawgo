package ops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/payment"
)

func TestCoreKernelWithAllSixDomainPacksEndToEnd(t *testing.T) {
	ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "CoreSixPacksApp")
	cfg.Set("APP_SECRET", "core-six-packs-secret-key-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())

	dp := datapack.New()
	ap := aipack.New()
	pp := protocolpack.New()
	op := opspack.New(opspack.Options{
		ACMEConfig: &acme.ManagerConfig{
			DirectoryURL: ca.DirectoryURL(),
			HostPolicy:   acme.AllowDomains("app.rawgo.local"),
		},
	})
	obp := obspack.New(obspack.Options{
		NodeID:     "node-core-test",
		RedactKeys: []string{"api_secret"},
	})
	cp := commercepack.New(commercepack.Options{
		DefaultLocale:   "en-US",
		PersistentFlags: true,
	})

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{dp, ap, pp, op, obp, cp},
	})
	if err != nil {
		t.Fatalf("core.New with 6 packs: %v", err)
	}

	// 20 core + 22 data + 19 ai + 12 protocol + 28 ops (mehrotra shared with commerce) + 3 observability + 24 commerce = 127 active primitives
	if got := len(app.ActivePrimitives()); got != 127 {
		t.Fatalf("expected 127 active primitives across core + 6 domain packs, got %d", got)
	}
	// Attach 7th domain pack (scicomp): +19 unique primitives (tensor, sim, symplectic, ode, infogeo, eikonal, dg, parareal, fmm, etdrk4, tucker, multigrid, weno, sdp, pdhg, fvm, admm, sqp, lbm; sde, fem, tda, sinkhorn, control & unified shared) = 146
	sp := scicomppack.New()
	if err := app.Use(sp); err != nil {
		t.Fatalf("app.Use(scicomp): %v", err)
	}
	if got := len(app.ActivePrimitives()); got != 146 {
		t.Fatalf("expected 146 active primitives across core + all 7 domain packs, got %d", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() {
		if err := app.Shutdown(ctx); err != nil {
			t.Fatalf("app.Shutdown: %v", err)
		}
	}()

	// 1. Ops pack: Vault secret storage, release layout & built-in deployment profiles
	if err := op.Vault.PutSecret("prod/db", map[string]string{"password": "s3cr3t-ops-val"}); err != nil {
		t.Fatalf("Vault.PutSecret: %v", err)
	}
	sec, err := op.Vault.GetSecret("prod/db")
	if err != nil || sec["password"] != "s3cr3t-ops-val" {
		t.Fatalf("Vault.GetSecret mismatch: err=%v sec=%v", err, sec)
	}
	profsRaw, err := app.ExecuteOperation(ctx, "ops.deploy.profiles", nil)
	if err != nil {
		t.Fatalf("ops.deploy.profiles: %v", err)
	}
	rawJSON, _ := json.Marshal(profsRaw)
	if !strings.Contains(string(rawJSON), "rawgo-service/v1") {
		t.Fatalf("expected rawgo-service/v1 profile in ops.deploy.profiles, got %s", string(rawJSON))
	}

	// 2. Observability pack: Middleware WAF blocking + W3C traceparent + OTLP export
	wrapped := obp.Middleware(app.Handler())
	srv := httptest.NewServer(wrapped)
	defer srv.Close()

	// Attack request to /.env must be blocked by BPF rule with 403 Forbidden
	wafResp, err := http.Get(srv.URL + "/.env")
	if err != nil {
		t.Fatalf("GET /.env: %v", err)
	}
	wafResp.Body.Close()
	if wafResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden from observability WAF on /.env, got %d", wafResp.StatusCode)
	}

	// Normal request records W3C traceparent and span metric
	okResp, err := http.Get(srv.URL + "/_packs/ops/status")
	if err != nil {
		t.Fatalf("GET /_packs/ops/status: %v", err)
	}
	var opsStatus map[string]any
	_ = json.NewDecoder(okResp.Body).Decode(&opsStatus)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK || opsStatus["acme_configured"] != true {
		t.Fatalf("unexpected /_packs/ops/status: code=%d body=%v", okResp.StatusCode, opsStatus)
	}
	if tp := okResp.Header.Get("traceparent"); !strings.HasPrefix(tp, "00-") {
		t.Fatalf("expected W3C traceparent response header, got %q", tp)
	}

	otlpResp, err := http.Get(srv.URL + "/_packs/observability/traces/otlp")
	if err != nil {
		t.Fatalf("GET /_packs/observability/traces/otlp: %v", err)
	}
	var otlpBuf bytes.Buffer
	_, _ = otlpBuf.ReadFrom(otlpResp.Body)
	otlpResp.Body.Close()
	if otlpResp.StatusCode != http.StatusOK || !strings.Contains(otlpBuf.String(), "resourceSpans") {
		t.Fatalf("expected OTLP JSON resourceSpans, got status=%d body=%s", otlpResp.StatusCode, otlpBuf.String())
	}

	// 3. Commerce pack: Feature flags, i18n formatting, deterministic payment intent & PDF 1.7 invoice
	if err := cp.Features.Upsert(feature.Flag{
		Key:                "instant_checkout",
		Enabled:            true,
		RolloutBasisPoints: 10000,
	}); err != nil {
		t.Fatalf("Features.Upsert: %v", err)
	}
	evalRes, err := app.ExecuteOperation(ctx, "commerce.feature.evaluate", map[string]any{
		"flag_key":    "instant_checkout",
		"subject_key": "cust_42",
	})
	if err != nil {
		t.Fatalf("commerce.feature.evaluate: %v", err)
	}
	evalDec, ok := evalRes.(feature.EvaluationResult)
	if !ok || !evalDec.Enabled {
		t.Fatalf("expected instant_checkout enabled, got %#v", evalRes)
	}

	if err := cp.I18n.SetMessages("en-US", map[string]string{
		"order.paid": "Order {id} confirmed",
	}); err != nil {
		t.Fatalf("I18n.SetMessages: %v", err)
	}
	trOut, err := app.ExecuteOperation(ctx, "commerce.i18n.translate", map[string]any{
		"locale": "en-US",
		"key":    "order.paid",
		"args":   map[string]any{"id": "INV-2026"},
	})
	if err != nil {
		t.Fatalf("commerce.i18n.translate: %v", err)
	}
	trMap, _ := trOut.(map[string]any)
	if trMap["text"] != "Order INV-2026 confirmed" {
		t.Fatalf("unexpected translation: %v", trOut)
	}
	if formatted := i18n.FormatCurrency("en-US", 129.00, "USD"); !strings.Contains(formatted, "129") {
		t.Fatalf("unexpected currency format: %s", formatted)
	}

	payRec, err := cp.Payments.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         commercepack.DefaultMerchantID,
		TenantID:           "default",
		IdempotencyKey:     "idem-inv-2026-01",
		Amount:             payment.Money{Amount: 12900, Currency: payment.Currency("USD")},
		PaymentMethodRef:   "pm_tok_visa_ok",
		PaymentMethodType:  payment.MethodCard,
		ConfirmImmediately: true,
		CustomerID:         "cust_42",
		Description:        "RawGo Enterprise Seat",
	})
	if err != nil || payRec == nil || payRec.ID == "" {
		t.Fatalf("CreatePayment failed: err=%v rec=%+v", err, payRec)
	}

	pdfRes, err := cp.RenderInvoicePDF("INV-2026-01", "en-US", "USD", []commercepack.InvoiceLine{
		{Description: "RawGo Enterprise Seat", Quantity: 1, UnitMinor: 12900},
	})
	if err != nil {
		t.Fatalf("RenderInvoicePDF: %v", err)
	}
	if !bytes.HasPrefix(pdfRes.Bytes, []byte("%PDF-1.7")) || pdfRes.PageCount < 1 {
		t.Fatalf("expected valid PDF 1.7 document, got pages=%d prefix=%q", pdfRes.PageCount, pdfRes.Bytes[:8])
	}

	// 4. Wave 6 domain-pack endpoint verification (AI Directed HoTT + Octagon + Büchi + MCP/Vector)
	aiWave6Req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ai/directed-octagon-buchi", nil)
	if err != nil {
		t.Fatalf("NewRequest /api/ai/directed-octagon-buchi: %v", err)
	}
	aiWave6Req.Header.Set("X-Requested-With", "XMLHttpRequest")
	aiWave6Resp, err := http.DefaultClient.Do(aiWave6Req)
	if err != nil {
		t.Fatalf("POST /api/ai/directed-octagon-buchi: %v", err)
	}
	var aiWave6 map[string]any
	_ = json.NewDecoder(aiWave6Resp.Body).Decode(&aiWave6)
	aiWave6Resp.Body.Close()
	if aiWave6Resp.StatusCode != http.StatusOK || aiWave6["all_certified"] != true {
		t.Fatalf("unexpected /api/ai/directed-octagon-buchi response: status=%d body=%v", aiWave6Resp.StatusCode, aiWave6)
	}

	// 5. Wave 7 domain-pack endpoint verification (Ops FIPS 204/205 PQC + Recursive Path ORAM + Timed Automata ExtraLUPlus)
	opsWave7Req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ops/pqc-oram-timedauto", nil)
	if err != nil {
		t.Fatalf("NewRequest /api/ops/pqc-oram-timedauto: %v", err)
	}
	opsWave7Req.Header.Set("X-Requested-With", "XMLHttpRequest")
	opsWave7Resp, err := http.DefaultClient.Do(opsWave7Req)
	if err != nil {
		t.Fatalf("POST /api/ops/pqc-oram-timedauto: %v", err)
	}
	var opsWave7 map[string]any
	_ = json.NewDecoder(opsWave7Resp.Body).Decode(&opsWave7)
	opsWave7Resp.Body.Close()
	if opsWave7Resp.StatusCode != http.StatusOK || opsWave7["all_certified"] != true {
		t.Fatalf("unexpected /api/ops/pqc-oram-timedauto response: status=%d body=%v", opsWave7Resp.StatusCode, opsWave7)
	}

	// 6. Wave 8 domain-pack endpoint verification (Ops Vault v0.2.0 + Cedar Policy + ZDD/CTL BDD + PQ SBOM/VEX + Petri)
	opsWave8Req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ops/vault-cedar-bdd-sbom-petri", nil)
	if err != nil {
		t.Fatalf("NewRequest /api/ops/vault-cedar-bdd-sbom-petri: %v", err)
	}
	opsWave8Req.Header.Set("X-Requested-With", "XMLHttpRequest")
	opsWave8Resp, err := http.DefaultClient.Do(opsWave8Req)
	if err != nil {
		t.Fatalf("POST /api/ops/vault-cedar-bdd-sbom-petri: %v", err)
	}
	var opsWave8 map[string]any
	_ = json.NewDecoder(opsWave8Resp.Body).Decode(&opsWave8)
	opsWave8Resp.Body.Close()
	if opsWave8Resp.StatusCode != http.StatusOK || opsWave8["all_certified"] != true {
		t.Fatalf("unexpected /api/ops/vault-cedar-bdd-sbom-petri response: status=%d body=%v", opsWave8Resp.StatusCode, opsWave8)
	}

	// 7. Wave 9 domain-pack endpoint verification (Ops ACME v0.2.0 + Provenance + Compliance + 2PC/3PC + ProcessMine)
	opsWave9Req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ops/acme-provenance-compliance-twopc-processmine", nil)
	if err != nil {
		t.Fatalf("NewRequest /api/ops/acme-provenance-compliance-twopc-processmine: %v", err)
	}
	opsWave9Req.Header.Set("X-Requested-With", "XMLHttpRequest")
	opsWave9Resp, err := http.DefaultClient.Do(opsWave9Req)
	if err != nil {
		t.Fatalf("POST /api/ops/acme-provenance-compliance-twopc-processmine: %v", err)
	}
	var opsWave9 map[string]any
	_ = json.NewDecoder(opsWave9Resp.Body).Decode(&opsWave9)
	opsWave9Resp.Body.Close()
	if opsWave9Resp.StatusCode != http.StatusOK || opsWave9["all_certified"] != true {
		t.Fatalf("unexpected /api/ops/acme-provenance-compliance-twopc-processmine response: status=%d body=%v", opsWave9Resp.StatusCode, opsWave9)
	}

	// 8. Wave 10 domain-pack endpoint verification (Ops MLS TreeKEM + Double Ratchet + K8s Reconcile GC + VASS Coverability)
	opsWave10Req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ops/mls-reconcile-vass", nil)
	if err != nil {
		t.Fatalf("NewRequest /api/ops/mls-reconcile-vass: %v", err)
	}
	opsWave10Req.Header.Set("X-Requested-With", "XMLHttpRequest")
	opsWave10Resp, err := http.DefaultClient.Do(opsWave10Req)
	if err != nil {
		t.Fatalf("POST /api/ops/mls-reconcile-vass: %v", err)
	}
	var opsWave10 map[string]any
	_ = json.NewDecoder(opsWave10Resp.Body).Decode(&opsWave10)
	opsWave10Resp.Body.Close()
	if opsWave10Resp.StatusCode != http.StatusOK || opsWave10["all_certified"] != true {
		t.Fatalf("unexpected /api/ops/mls-reconcile-vass response: status=%d body=%v", opsWave10Resp.StatusCode, opsWave10)
	}

	// 9. Verify 8th domain pack (admin): +4 unique primitives (admin, editor, image, storage) -> 150 active primitives across core + all 8 packs.
	admp := adminpack.New(adminpack.Options{AllowUnauthenticated: true})
	if err := app.Use(admp); err != nil {
		t.Fatalf("app.Use(admin): %v", err)
	}
	if got := len(app.ActivePrimitives()); got != 150 {
		t.Fatalf("expected 150 active primitives across core + all 8 domain packs, got %d", got)
	}
}
