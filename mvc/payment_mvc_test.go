package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCPaymentIntegrationLifecycleWebhooksAndReconcile(t *testing.T) {
	ctx := context.Background()
	secret := "mvc-payment-integration-secret-key-2026"
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "PaymentMVCApp",
		"APP_SECRET": secret,
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer app.DB.Close()

	var paymentEventsObserved atomic.Int32
	app.Events.Subscribe("payment.*", func(_ context.Context, _ event.Event) error {
		paymentEventsObserved.Add(1)
		return nil
	})

	// 1. Create an authorized payment via MVC helper
	p, err := app.CreateCheckoutPayment(ctx, payment.CreatePaymentInput{
		PaymentMethodRef:   "pm_tok_mvc_visa",
		PaymentMethodType:  payment.MethodCard,
		Amount:             payment.MustMoney(8500, payment.USD),
		CaptureManual:      true,
		ConfirmImmediately: true,
		Description:        "MVC Subscription Order",
		IdempotencyKey:     "idem_mvc_pay_1",
	})
	if err != nil || p.Status != payment.StatusAuthorized {
		t.Fatalf("CreateCheckoutPayment failed: %+v, err=%v", p, err)
	}

	// 2. Capture $50.00 then $35.00, and partially refund $15.00
	cap1, err := app.CaptureAuthorizedPayment(ctx, payment.CapturePaymentInput{
		PaymentID:      p.ID,
		Amount:         payment.MustMoney(5000, payment.USD),
		IdempotencyKey: "idem_mvc_cap_1",
	})
	if err != nil || cap1.Status != payment.StatusPartiallyCaptured {
		t.Fatalf("expected StatusPartiallyCaptured, got %+v, err=%v", cap1, err)
	}
	cap2, err := app.CaptureAuthorizedPayment(ctx, payment.CapturePaymentInput{
		PaymentID:      p.ID,
		Amount:         payment.MustMoney(3500, payment.USD),
		IdempotencyKey: "idem_mvc_cap_2",
	})
	if err != nil || cap2.Status != payment.StatusCaptured {
		t.Fatalf("expected StatusCaptured, got %+v, err=%v", cap2, err)
	}

	ref, err := app.RefundCapturedPayment(ctx, payment.RefundPaymentInput{
		PaymentID:      p.ID,
		Amount:         payment.MustMoney(1500, payment.USD),
		Reason:         "mvc_partial_refund",
		IdempotencyKey: "idem_mvc_ref_1",
	})
	if err != nil || ref.Status != payment.StatusPartiallyRefunded {
		t.Fatalf("expected StatusPartiallyRefunded, got %+v, err=%v", ref, err)
	}

	// 3. Reusable operation invocation ("payment.create" & "payment.reconcile")
	app.PaymentDeterministic.InjectUncertainDropOnNextMutation()
	_, opErr := app.ExecuteOperation(ctx, "payment.create", map[string]any{
		"amount":             int64(4000),
		"currency":           "USD",
		"idempotency_key":    "idem_mvc_op_uncertain",
		"payment_method_ref": "pm_tok_mvc_op",
	})
	if !payment.IsUncertainOutcome(opErr) {
		t.Fatalf("expected uncertain outcome from fault-injected operation, got %v", opErr)
	}

	recRes, err := app.ExecuteOperation(ctx, "payment.reconcile", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation payment.reconcile failed: %v", err)
	}
	reports, ok := recRes.([]*payment.ReconciliationReport)
	if !ok || len(reports) != 1 || !reports[0].Healed {
		t.Fatalf("expected 1 healed payment from payment.reconcile operation, got %+v", recRes)
	}

	// 4. Mount payment webhook route and test valid vs forged HMAC delivery
	app.MountPaymentWebhookRoute("/webhooks/payment/default", mvc.DefaultPaymentMerchantID)

	derivedSecret, err := security.DeriveKey([]byte(secret), "rawgo-mvc-payment-webhook", 32)
	if err != nil {
		t.Fatalf("DeriveKey failed: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	whBody, _ := json.Marshal(payment.ProviderWebhookEvent{
		EventID:           "evt_mvc_wh_1",
		EventType:         "payment.disputed",
		ProviderPaymentID: p.ProviderPaymentID,
		LocalPaymentID:    p.ID,
		NewStatus:         payment.StatusDisputed,
		Amount:            payment.MustMoney(7000, payment.USD),
		FeeAmount:         payment.MustMoney(1500, payment.USD),
		Reason:            "product_not_received",
		OccurredAt:        now,
	})

	// Forged webhook signature -> 401 Unauthorized
	badReq := httptest.NewRequest(http.MethodPost, "/webhooks/payment/default", bytes.NewReader(whBody))
	badReq.Header.Set("X-Payment-Signature", "t=1730000000,v1=0000000000000000000000000000000000000000000000000000000000000000")
	badRec := httptest.NewRecorder()
	app.Router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on invalid webhook signature, got %d", badRec.Code)
	}

	// Authentic webhook signature -> 200 OK & payment status updated to StatusDisputed
	goodReq := httptest.NewRequest(http.MethodPost, "/webhooks/payment/default", bytes.NewReader(whBody))
	goodReq.Header.Set("X-Payment-Signature", payment.ComputeHMACWebhookHeader(derivedSecret, now, whBody))
	goodRec := httptest.NewRecorder()
	app.Router.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid webhook signature, got %d: %s", goodRec.Code, goodRec.Body.String())
	}

	disputedPay, err := app.Payment.GetPayment(ctx, mvc.DefaultPaymentMerchantID, "default", p.ID)
	if err != nil || disputedPay.Status != payment.StatusDisputed {
		t.Fatalf("expected StatusDisputed after webhook, got %+v, err=%v", disputedPay, err)
	}

	if paymentEventsObserved.Load() < 4 {
		t.Fatalf("expected at least 4 payment events published to MVC EventBus, got %d", paymentEventsObserved.Load())
	}
}
