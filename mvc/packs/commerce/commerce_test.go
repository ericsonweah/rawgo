package commerce_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/feature"
)

func TestCommercePackStandaloneWithCore(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "CommercePackTest")
	cfg.Set("APP_SECRET", "commerce-pack-secret-key-2026-test")
	cfg.Set("DATA_DIR", t.TempDir())

	pack := commercepack.New(commercepack.Options{
		DefaultLocale:   "en-US",
		PersistentFlags: true,
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if err := pack.Features.Upsert(feature.Flag{
		Key:                "express_billing",
		Enabled:            true,
		RolloutBasisPoints: 10000,
	}); err != nil {
		t.Fatalf("Features.Upsert: %v", err)
	}

	if err := pack.I18n.SetMessages("en-US", map[string]string{
		"checkout.ready": "Checkout ready for {user}",
	}); err != nil {
		t.Fatalf("I18n.SetMessages: %v", err)
	}

	payRes, err := app.ExecuteOperation(ctx, "commerce.payment.create", map[string]any{
		"amount":          4900,
		"currency":        "USD",
		"idempotency_key": "idem-comm-test-1",
		"description":     "Pro Plan",
	})
	if err != nil || payRes == nil {
		t.Fatalf("commerce.payment.create failed: %v", err)
	}

	pdfDoc, err := pack.RenderInvoicePDF("INV-900", "en-US", "USD", []commercepack.InvoiceLine{
		{Description: "Pro Plan", Quantity: 2, UnitMinor: 4900},
	})
	if err != nil || !bytes.HasPrefix(pdfDoc.Bytes, []byte("%PDF-1.7")) {
		t.Fatalf("RenderInvoicePDF failed: err=%v", err)
	}

	bRec := httptest.NewRecorder()
	app.ServeHTTP(bRec, httptest.NewRequest(http.MethodGet, "/_packs/commerce/i18n/bundle?locale=en-US", nil))
	if bRec.Code != http.StatusOK || !strings.Contains(bRec.Body.String(), "checkout.ready") {
		t.Fatalf("unexpected i18n bundle response: code=%d body=%s", bRec.Code, bRec.Body.String())
	}
}
