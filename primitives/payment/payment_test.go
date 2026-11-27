package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMoneyArithmeticAndCurrencies(t *testing.T) {
	// 1. 0-decimal (JPY), 2-decimal (USD), 3-decimal (KWD) parsing & formatting
	usd, err := ParseDecimalMoney("125.50", USD)
	if err != nil || usd.Amount != 12550 || usd.Currency != USD {
		t.Fatalf("ParseDecimalMoney USD failed: %v, err=%v", usd, err)
	}
	if usd.FormatDecimal() != "125.50" || usd.String() != "125.50 USD" {
		t.Fatalf("unexpected USD formatting: %s / %s", usd.FormatDecimal(), usd.String())
	}

	jpy, err := ParseDecimalMoney("5000", JPY)
	if err != nil || jpy.Amount != 5000 || jpy.FormatDecimal() != "5000" {
		t.Fatalf("ParseDecimalMoney JPY failed: %v, err=%v", jpy, err)
	}
	if _, err := ParseDecimalMoney("5000.5", JPY); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount for fractional JPY, got %v", err)
	}

	kwd, err := ParseDecimalMoney("14.375", KWD)
	if err != nil || kwd.Amount != 14375 || kwd.FormatDecimal() != "14.375" {
		t.Fatalf("ParseDecimalMoney KWD failed: %v, err=%v", kwd, err)
	}

	// Negative parsing & formatting
	negUSD, err := ParseDecimalMoney("-0.05", USD)
	if err != nil || negUSD.Amount != -5 || negUSD.FormatDecimal() != "-0.05" {
		t.Fatalf("ParseDecimalMoney -0.05 USD failed: %v, err=%v", negUSD, err)
	}

	// 2. Currency mismatch rejection
	if _, err := usd.Add(jpy); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch on USD + JPY, got %v", err)
	}

	// 3. Overflow protection
	maxUSD := Money{Amount: math.MaxInt64 - 5, Currency: USD}
	if _, err := maxUSD.Add(Money{Amount: 10, Currency: USD}); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("expected ErrMoneyOverflow on Add, got %v", err)
	}
	if _, err := maxUSD.MultiplyInt(2); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("expected ErrMoneyOverflow on MultiplyInt, got %v", err)
	}

	// 4. Rounding modes in MultiplyBasisPoints
	// 1005 cents * 1000 bps / 10000 = 100.5 cents
	base := Money{Amount: 1005, Currency: USD}
	halfEven, err := base.MultiplyBasisPoints(1000, RoundHalfEven) // 100.5 -> 100 (even)
	if err != nil || halfEven.Amount != 100 {
		t.Fatalf("RoundHalfEven expected 100, got %v (err=%v)", halfEven, err)
	}
	baseOdd := Money{Amount: 1015, Currency: USD}
	halfEvenOdd, err := baseOdd.MultiplyBasisPoints(1000, RoundHalfEven) // 101.5 -> 102 (even)
	if err != nil || halfEvenOdd.Amount != 102 {
		t.Fatalf("RoundHalfEven odd tie expected 102, got %v (err=%v)", halfEvenOdd, err)
	}
	halfUp, err := base.MultiplyBasisPoints(1000, RoundHalfUp) // 100.5 -> 101
	if err != nil || halfUp.Amount != 101 {
		t.Fatalf("RoundHalfUp expected 101, got %v (err=%v)", halfUp, err)
	}
	roundDown, err := base.MultiplyBasisPoints(1000, RoundDown) // 100.5 -> 100
	if err != nil || roundDown.Amount != 100 {
		t.Fatalf("RoundDown expected 100, got %v (err=%v)", roundDown, err)
	}
	roundUp, err := base.MultiplyBasisPoints(1000, RoundUp) // 100.5 -> 101
	if err != nil || roundUp.Amount != 101 {
		t.Fatalf("RoundUp expected 101, got %v (err=%v)", roundUp, err)
	}

	// 5. Penny-exact allocation (Foemmel's conundrum: $1.00 split 1:1:1 -> $0.34, $0.33, $0.33)
	oneDollar := Money{Amount: 100, Currency: USD}
	parts, err := oneDollar.Allocate([]int64{1, 1, 1})
	if err != nil || len(parts) != 3 {
		t.Fatalf("Allocate failed: %v", err)
	}
	if parts[0].Amount != 34 || parts[1].Amount != 33 || parts[2].Amount != 33 {
		t.Fatalf("expected 34, 33, 33; got %d, %d, %d", parts[0].Amount, parts[1].Amount, parts[2].Amount)
	}

	// 6. Currency conversion with different minor unit exponents (USD 2 -> JPY 0)
	now := time.Now().UTC()
	rate := ExchangeRate{
		QuoteID:        "fx_quote_101",
		SourceCurrency: USD,
		TargetCurrency: JPY,
		Numerator:      15025, // 150.25 JPY per 1 USD
		Denominator:    100,
		QuotedAt:       now,
		ExpiresAt:      now.Add(time.Hour),
	}
	converted, trace, err := ConvertMoney(Money{Amount: 1000, Currency: USD}, rate, RoundHalfUp, now) // $10.00 -> 1502.5 -> 1503 JPY
	if err != nil {
		t.Fatalf("ConvertMoney failed: %v", err)
	}
	if converted.Currency != JPY || converted.Amount != 1503 || trace.QuoteID != "fx_quote_101" {
		t.Fatalf("unexpected converted JPY: %+v, trace=%+v", converted, trace)
	}
}

func TestCalculateOrderTotal(t *testing.T) {
	items := []LineItem{
		{
			SKU:        "PRO-SEAT",
			Name:       "Pro Seat License",
			Quantity:   3,
			UnitPrice:  Money{Amount: 2000, Currency: USD}, // 3 * $20.00 = $60.00
			TaxRateBPS: 825,                                // 8.25% of 6000 = 495 cents
		},
		{
			SKU:        "ADDON-AUDIT",
			Name:       "Compliance Audit Add-on",
			Quantity:   1,
			UnitPrice:  Money{Amount: 1500, Currency: USD}, // $15.00
			TaxRateBPS: 0,
		},
	}
	breakdown, err := CalculateOrderTotal(
		USD,
		items,
		Money{Amount: 500, Currency: USD}, // $5.00 discount
		Money{Amount: 300, Currency: USD}, // $3.00 shipping
		RoundHalfEven,
	)
	if err != nil {
		t.Fatalf("CalculateOrderTotal failed: %v", err)
	}
	if breakdown.Subtotal.Amount != 7500 {
		t.Fatalf("expected Subtotal 7500, got %d", breakdown.Subtotal.Amount)
	}
	if breakdown.Tax.Amount != 495 {
		t.Fatalf("expected Tax 495, got %d", breakdown.Tax.Amount)
	}
	if breakdown.Discount.Amount != 500 {
		t.Fatalf("expected Discount 500, got %d", breakdown.Discount.Amount)
	}
	// Total = 7500 + 495 + 300 - 500 = 7795
	if breakdown.Total.Amount != 7795 {
		t.Fatalf("expected Total 7795, got %d", breakdown.Total.Amount)
	}
}

func TestStripeProviderWireContractAndWebhooks(t *testing.T) {
	var receivedHeaders http.Header
	var receivedForm string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders = r.Header.Clone()
		bodyBytes := new(bytes.Buffer)
		_, _ = bodyBytes.ReadFrom(r.Body)
		receivedForm = bodyBytes.String()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Request-Id", "req_stripe_wire_1")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payment_intents":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "pi_stripe_live_101",
				"status": "requires_capture",
				"amount": 5000,
				"amount_capturable": 5000,
				"amount_received":   0,
				"currency":          "usd",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payment_intents/pi_stripe_live_101/capture":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":              "pi_stripe_live_101",
				"status":          "succeeded",
				"amount":          5000,
				"amount_received": 3500,
				"currency":        "usd",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/refunds":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       "re_stripe_101",
				"status":   "succeeded",
				"amount":   1500,
				"currency": "usd",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/payment_intents/pi_stripe_live_101":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":              "pi_stripe_live_101",
				"status":          "succeeded",
				"amount":          5000,
				"amount_received": 5000,
				"currency":        "usd",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	provider := NewStripeProvider(StripeProviderOptions{
		BaseURL:          server.URL,
		APIVersion:       "2024-06-20",
		HTTPClient:       server.Client(),
		WebhookTolerance: 5 * time.Minute,
	})
	acct := MerchantAccount{
		MerchantID:   "merch_stripe_test",
		TenantID:     "tenant_a",
		ProviderName: "stripe",
		Environment:  EnvSandbox,
		SecretKey:    "sk_test_1234567890",
		WebhookSecrets: [][]byte{
			[]byte("whsec_primary_secret"),
			[]byte("whsec_rotated_old_secret"),
		},
	}

	ctx := context.Background()
	res, err := provider.CreatePayment(ctx, acct, ProviderChargeRequest{
		LocalPaymentID:     "pay_internal_1",
		Amount:             Money{Amount: 5000, Currency: USD},
		CaptureManual:      true,
		ConfirmImmediately: true,
		PaymentMethodType:  MethodCard,
		PaymentMethodRef:   "pm_card_visa",
		IdempotencyKey:     "idem_stripe_create_1",
		Description:        "Enterprise Plan",
		Metadata:           map[string]string{"order_id": "ord_99"},
	})
	if err != nil {
		t.Fatalf("Stripe CreatePayment failed: %v", err)
	}
	if res.ProviderPaymentID != "pi_stripe_live_101" || res.Status != StatusAuthorized {
		t.Fatalf("unexpected Stripe create result: %+v", res)
	}
	if receivedHeaders.Get("Authorization") != "Bearer sk_test_1234567890" {
		t.Fatalf("missing Bearer auth header: %v", receivedHeaders.Get("Authorization"))
	}
	if receivedHeaders.Get("Idempotency-Key") != "idem_stripe_create_1" {
		t.Fatalf("missing Idempotency-Key header: %v", receivedHeaders.Get("Idempotency-Key"))
	}
	if !strings.Contains(receivedForm, "capture_method=manual") || !strings.Contains(receivedForm, "amount=5000") {
		t.Fatalf("unexpected Stripe form body: %s", receivedForm)
	}

	// Partial capture
	capRes, err := provider.CapturePayment(ctx, acct, "pi_stripe_live_101", Money{Amount: 3500, Currency: USD}, "idem_stripe_cap_1")
	if err != nil || capRes.CapturedAmount.Amount != 3500 {
		t.Fatalf("Stripe CapturePayment failed: %+v, err=%v", capRes, err)
	}
	if !strings.Contains(receivedForm, "amount_to_capture=3500") {
		t.Fatalf("expected amount_to_capture=3500 in form, got %s", receivedForm)
	}

	// Partial refund
	refRes, err := provider.RefundPayment(ctx, acct, "pi_stripe_live_101", Money{Amount: 1500, Currency: USD}, "requested_by_customer", "idem_stripe_ref_1")
	if err != nil || refRes.ProviderRefundID != "re_stripe_101" {
		t.Fatalf("Stripe RefundPayment failed: %+v, err=%v", refRes, err)
	}

	// Webhook verification with rotated old secret
	now := time.Now().UTC().Truncate(time.Second)
	payload := []byte(`{"id":"evt_stripe_1","type":"payment_intent.succeeded","created":1730000000,"data":{"object":{"id":"pi_stripe_live_101","status":"succeeded","amount":5000,"amount_received":5000,"currency":"usd","metadata":{"local_payment_id":"pay_internal_1"}}}}`)
	sigHeader := ComputeHMACWebhookHeader([]byte("whsec_rotated_old_secret"), now, payload)

	headers := http.Header{}
	headers.Set("Stripe-Signature", sigHeader)

	event, err := provider.VerifyAndParseWebhook(acct, payload, headers, now.Add(30*time.Second))
	if err != nil {
		t.Fatalf("Stripe VerifyAndParseWebhook failed: %v", err)
	}
	if event.EventID != "evt_stripe_1" || event.LocalPaymentID != "pay_internal_1" || event.NewStatus != StatusCaptured {
		t.Fatalf("unexpected parsed Stripe webhook event: %+v", event)
	}
}

func TestPayPalProviderWireContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Paypal-Debug-Id", "pp_dbg_777")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/oauth2/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "paypal_access_tok_777",
				"expires_in":   3600,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/checkout/orders":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "ORDER-PAYPAL-777",
				"status": "CREATED",
				"links": []map[string]string{
					{"rel": "approve", "href": "https://www.sandbox.paypal.com/checkoutnow?token=ORDER-PAYPAL-777"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v2/payments/authorizations/ORDER-PAYPAL-777/capture":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "CAP-PAYPAL-777",
				"status": "COMPLETED",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	paypal := NewPayPalProvider(PayPalProviderOptions{
		BaseURL:    server.URL,
		HTTPClient: server.Client(),
	})
	acct := MerchantAccount{
		MerchantID:     "merch_paypal_sandbox",
		TenantID:       "tenant_pp",
		ProviderName:   "paypal",
		Environment:    EnvSandbox,
		ClientID:       "paypal_client_id",
		SecretKey:      "paypal_secret_sandbox",
		WebhookSecrets: [][]byte{[]byte("paypal_wh_secret")},
	}

	ctx := context.Background()
	createRes, err := paypal.CreatePayment(ctx, acct, ProviderChargeRequest{
		LocalPaymentID:     "pay_pp_1",
		Amount:             Money{Amount: 9900, Currency: USD},
		CaptureManual:      false,
		ConfirmImmediately: false,
		PaymentMethodType:  MethodWallet,
		IdempotencyKey:     "idem_pp_1",
	})
	if err != nil || createRes.ProviderPaymentID != "ORDER-PAYPAL-777" || createRes.Status != StatusRequiresAction {
		t.Fatalf("unexpected PayPal create result: %+v, err=%v", createRes, err)
	}
	if !strings.Contains(createRes.CheckoutURL, "ORDER-PAYPAL-777") {
		t.Fatalf("expected approval redirect URL, got %s", createRes.CheckoutURL)
	}

	capRes, err := paypal.CapturePayment(ctx, acct, "ORDER-PAYPAL-777", Money{Amount: 9900, Currency: USD}, "idem_pp_cap_1")
	if err != nil || capRes.Status != StatusCaptured {
		t.Fatalf("PayPal CapturePayment failed: %+v, err=%v", capRes, err)
	}
}

func TestEnginePaymentLifecycleIdempotencyAndConcurrency(t *testing.T) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		ProviderName:   "deterministic",
		Environment:    EnvSandbox,
		SecretKey:      "det_secret_1",
		FeeRateBPS:     290, // 2.90%
		FixedFeeMinor:  30,  // $0.30
		WebhookSecrets: [][]byte{[]byte("whsec_deterministic_test_secret")},
	}
	engine, err := NewEngine(EngineConfig{
		Store:              store,
		Providers:          []Provider{det},
		Merchants:          []MerchantAccount{acct},
		AllowedReturnHosts: []string{"checkout.example.com"},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	ctx := context.Background()
	cust, err := engine.CreateCustomer(ctx, CreateCustomerInput{
		MerchantID: "merch_1",
		TenantID:   "tenant_1",
		Email:      "alice@example.com",
		Name:       "Alice",
	})
	if err != nil {
		t.Fatalf("CreateCustomer failed: %v", err)
	}

	// 1. Raw card data rejection on AttachPaymentMethod
	_, err = engine.AttachPaymentMethod(ctx, AttachPaymentMethodInput{
		MerchantID:        "merch_1",
		TenantID:          "tenant_1",
		CustomerID:        cust.ID,
		ProviderMethodRef: "4111111111111111", // Valid Luhn PAN must be rejected!
		Type:              MethodCard,
	})
	if !errors.Is(err, ErrPanOrCvvForbidden) {
		t.Fatalf("expected ErrPanOrCvvForbidden on raw Luhn card number in token, got %v", err)
	}

	// Valid tokenized attachment
	pm, err := engine.AttachPaymentMethod(ctx, AttachPaymentMethodInput{
		MerchantID:        "merch_1",
		TenantID:          "tenant_1",
		CustomerID:        cust.ID,
		ProviderMethodRef: "pm_tok_visa_safe",
		Type:              MethodCard,
		Brand:             "visa",
		Last4:             "4242",
		ExpMonth:          12,
		ExpYear:           2029,
		Reusable:          true,
		SetAsDefault:      true,
	})
	if err != nil {
		t.Fatalf("AttachPaymentMethod failed: %v", err)
	}

	// 2. Concurrent CreatePayment with same IdempotencyKey executes provider only once
	const goroutines = 12
	var wg sync.WaitGroup
	results := make([]*PaymentRecord, goroutines)
	errs := make([]error, goroutines)

	input := CreatePaymentInput{
		MerchantID:         "merch_1",
		TenantID:           "tenant_1",
		CustomerID:         cust.ID,
		PaymentMethodID:    pm.ID,
		Amount:             Money{Amount: 10000, Currency: USD},
		CaptureManual:      true,
		ConfirmImmediately: true,
		IdempotencyKey:     "idem_concurrent_auth_1",
		ReturnURL:          "https://checkout.example.com/complete",
		Metadata:           map[string]string{"invoice_id": "inv_500"},
	}

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p, e := engine.CreatePayment(ctx, input)
			results[idx] = p
			errs[idx] = e
		}(i)
	}
	wg.Wait()

	var createdPayment *PaymentRecord
	for i := 0; i < goroutines; i++ {
		if errs[i] != nil && !errors.Is(errs[i], ErrIdempotencyInProgress) {
			t.Fatalf("unexpected error in concurrent CreatePayment[%d]: %v", i, errs[i])
		}
		if results[i] != nil {
			if createdPayment != nil && createdPayment.ID != results[i].ID {
				t.Fatalf("idempotency violation: produced two distinct payment IDs %s and %s", createdPayment.ID, results[i].ID)
			}
			createdPayment = results[i]
		}
	}
	if createdPayment == nil || createdPayment.Status != StatusAuthorized {
		t.Fatalf("expected authorized payment from concurrent group, got %+v", createdPayment)
	}

	// Subsequent replay with exact same IdempotencyKey returns identical PaymentRecord without calling provider again
	replayed, err := engine.CreatePayment(ctx, input)
	if err != nil || replayed.ID != createdPayment.ID {
		t.Fatalf("idempotent replay failed: %+v, err=%v", replayed, err)
	}

	// Subsequent replay with same IdempotencyKey but different amount returns ErrIdempotencyConflict
	modifiedInput := input
	modifiedInput.Amount = Money{Amount: 25000, Currency: USD}
	if _, err := engine.CreatePayment(ctx, modifiedInput); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict on altered amount with same idempotency key, got %v", err)
	}

	// 3. Partial captures: capture $40.00 then $60.00 (and reject $70.00 over-capture)
	p1, err := engine.CapturePayment(ctx, CapturePaymentInput{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		PaymentID:      createdPayment.ID,
		Amount:         Money{Amount: 4000, Currency: USD},
		IdempotencyKey: "idem_cap_part_1",
	})
	if err != nil || p1.Status != StatusPartiallyCaptured || p1.CapturedAmount.Amount != 4000 {
		t.Fatalf("expected StatusPartiallyCaptured (4000), got %+v, err=%v", p1, err)
	}

	// Over-capture attempt ($70.00 when only $60.00 remains)
	if _, err := engine.CapturePayment(ctx, CapturePaymentInput{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		PaymentID:      createdPayment.ID,
		Amount:         Money{Amount: 7000, Currency: USD},
		IdempotencyKey: "idem_cap_over",
	}); !errors.Is(err, ErrCaptureExceedsAuthorized) {
		t.Fatalf("expected ErrCaptureExceedsAuthorized, got %v", err)
	}

	// Remaining $60.00 capture transitions to StatusCaptured
	p2, err := engine.CapturePayment(ctx, CapturePaymentInput{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		PaymentID:      createdPayment.ID,
		Amount:         Money{Amount: 6000, Currency: USD},
		IdempotencyKey: "idem_cap_part_2",
	})
	if err != nil || p2.Status != StatusCaptured || p2.CapturedAmount.Amount != 10000 {
		t.Fatalf("expected StatusCaptured (10000), got %+v, err=%v", p2, err)
	}

	// 4. Partial refunds & over-refund rejection
	r1, err := engine.RefundPayment(ctx, RefundPaymentInput{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		PaymentID:      createdPayment.ID,
		Amount:         Money{Amount: 3500, Currency: USD},
		Reason:         "partial_return",
		IdempotencyKey: "idem_ref_1",
	})
	if err != nil || r1.Status != StatusPartiallyRefunded || r1.RefundedAmount.Amount != 3500 {
		t.Fatalf("first partial refund failed: %+v, err=%v", r1, err)
	}

	if _, err := engine.RefundPayment(ctx, RefundPaymentInput{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		PaymentID:      createdPayment.ID,
		Amount:         Money{Amount: 8000, Currency: USD},
		Reason:         "excess_refund",
		IdempotencyKey: "idem_ref_excess",
	}); !errors.Is(err, ErrRefundExceedsCaptured) {
		t.Fatalf("expected ErrRefundExceedsCaptured, got %v", err)
	}

	pFinal, err := engine.RefundPayment(ctx, RefundPaymentInput{
		MerchantID:     "merch_1",
		TenantID:       "tenant_1",
		PaymentID:      createdPayment.ID,
		Amount:         Money{Amount: 6500, Currency: USD},
		Reason:         "final_return",
		IdempotencyKey: "idem_ref_2",
	})
	if err != nil || pFinal.Status != StatusRefunded || pFinal.RefundedAmount.Amount != 10000 {
		t.Fatalf("expected StatusRefunded (10000), got %+v, err=%v", pFinal, err)
	}

	// 5. Cross-tenant isolation check
	if _, err := engine.GetPayment(ctx, "merch_1", "tenant_2", createdPayment.ID); !errors.Is(err, ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch when tenant_2 reads tenant_1 payment, got %v", err)
	}
}

func TestUncertainOutcomeAndCrashRecoveryJournal(t *testing.T) {
	journalPath := filepath.Join(t.TempDir(), "payment-journal.jsonl")
	store, err := NewFileJournalStore(journalPath)
	if err != nil {
		t.Fatalf("NewFileJournalStore failed: %v", err)
	}
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:   "merch_crash",
		TenantID:     "tenant_crash",
		ProviderName: "deterministic",
		Environment:  EnvSandbox,
		SecretKey:    "det_crash_sec",
	}
	engine, err := NewEngine(EngineConfig{
		Store:     store,
		Providers: []Provider{det},
		Merchants: []MerchantAccount{acct},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	ctx := context.Background()

	// 1. Inject uncertain network timeout AFTER provider has already executed the charge
	det.InjectUncertainDropOnNextMutation()

	uncertainPay, err := engine.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         "merch_crash",
		TenantID:           "tenant_crash",
		PaymentMethodRef:   "pm_card_ok",
		PaymentMethodType:  MethodCard,
		Amount:             Money{Amount: 4200, Currency: USD},
		ConfirmImmediately: true,
		IdempotencyKey:     "idem_uncertain_drop_1",
	})
	if err == nil || !IsUncertainOutcome(err) {
		t.Fatalf("expected uncertain outcome error on dropped provider response, got %v", err)
	}
	if uncertainPay == nil || uncertainPay.Status != StatusUncertain {
		t.Fatalf("expected local payment to be persisted in StatusUncertain, got %+v", uncertainPay)
	}

	// Retrying with the same idempotency key before reconciliation must NOT blind-retry and double-charge
	if _, retryErr := engine.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         "merch_crash",
		TenantID:           "tenant_crash",
		PaymentMethodRef:   "pm_card_ok",
		PaymentMethodType:  MethodCard,
		Amount:             Money{Amount: 4200, Currency: USD},
		ConfirmImmediately: true,
		IdempotencyKey:     "idem_uncertain_drop_1",
	}); !errors.Is(retryErr, ErrIdempotencyInProgress) {
		t.Fatalf("expected ErrIdempotencyInProgress while uncertain payment awaits reconciliation, got %v", retryErr)
	}

	// ReconcileUncertainPayments queries the provider and heals the state to StatusCaptured
	reports, err := engine.ReconcileUncertainPayments(ctx, "merch_crash")
	if err != nil {
		t.Fatalf("ReconcileUncertainPayments failed: %v", err)
	}
	if len(reports) != 1 || !reports[0].Healed || reports[0].ReconciledStatus != StatusCaptured {
		t.Fatalf("expected 1 healed payment in reconciliation reports, got %+v", reports)
	}

	healed, err := engine.GetPayment(ctx, "merch_crash", "tenant_crash", uncertainPay.ID)
	if err != nil || healed.Status != StatusCaptured {
		t.Fatalf("expected healed payment in StatusCaptured, got %+v, err=%v", healed, err)
	}

	// 2. Simulate an in-flight crash by saving a StatusCreated payment and an IdemInProgress record, then reopening FileJournalStore
	crashPay := &PaymentRecord{
		ID:           "pay_inflight_crash_99",
		MerchantID:   "merch_crash",
		TenantID:     "tenant_crash",
		ProviderName: "deterministic",
		Amount:       Money{Amount: 8800, Currency: USD},
		Status:       StatusCreated,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	if err := store.SavePayment(ctx, crashPay, 0); err != nil {
		t.Fatalf("SavePayment failed: %v", err)
	}
	_, _, err = store.ReserveIdempotency(ctx, IdempotencyRecord{
		ScopedKey:   "merch_crash:tenant_crash:create_payment:idem_crash_99",
		MerchantID:  "merch_crash",
		TenantID:    "tenant_crash",
		Operation:   "create_payment",
		Key:         "idem_crash_99",
		RequestHash: "hash_99",
		ResourceID:  crashPay.ID,
	})
	if err != nil {
		t.Fatalf("ReserveIdempotency failed: %v", err)
	}

	// Reopen journal store (simulating process restart after crash)
	reloadedStore, err := NewFileJournalStore(journalPath)
	if err != nil {
		t.Fatalf("reopening FileJournalStore failed: %v", err)
	}

	recoveredPay, err := reloadedStore.GetPayment(ctx, "merch_crash", "tenant_crash", crashPay.ID)
	if err != nil || recoveredPay.Status != StatusUncertain {
		t.Fatalf("expected interrupted in-flight payment to recover as StatusUncertain on restart, got %+v, err=%v", recoveredPay, err)
	}
}

func TestWebhookDeduplicationOutOfOrderAndReplay(t *testing.T) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:     "merch_wh",
		TenantID:       "tenant_wh",
		ProviderName:   "deterministic",
		Environment:    EnvSandbox,
		SecretKey:      "det_wh_sec",
		WebhookSecrets: [][]byte{[]byte("whsec_deterministic_test_secret")},
	}
	now := time.Now().UTC().Truncate(time.Second)
	engine, err := NewEngine(EngineConfig{
		Store:     store,
		Providers: []Provider{det},
		Merchants: []MerchantAccount{acct},
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	ctx := context.Background()
	p, err := engine.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         "merch_wh",
		TenantID:           "tenant_wh",
		PaymentMethodRef:   "pm_3ds_pending",
		PaymentMethodType:  MethodCard,
		Amount:             Money{Amount: 6000, Currency: USD},
		CaptureManual:      true,
		ConfirmImmediately: false,
		IdempotencyKey:     "idem_wh_pay_1",
	})
	if err != nil {
		t.Fatalf("CreatePayment failed: %v", err)
	}

	signPayload := func(body []byte) http.Header {
		h := http.Header{}
		h.Set("X-Payment-Signature", ComputeHMACWebhookHeader([]byte("whsec_deterministic_test_secret"), now, body))
		return h
	}

	// 1. Deliver `payment.captured` webhook first
	capturedPayload, _ := json.Marshal(ProviderWebhookEvent{
		EventID:           "evt_wh_captured_100",
		EventType:         "payment.captured",
		ProviderPaymentID: p.ProviderPaymentID,
		LocalPaymentID:    p.ID,
		NewStatus:         StatusCaptured,
		Amount:            Money{Amount: 6000, Currency: USD},
		OccurredAt:        now,
	})
	res1, err := engine.ProcessWebhook(ctx, "merch_wh", capturedPayload, signPayload(capturedPayload))
	if err != nil || res1.Duplicate || res1.ResultingStatus != StatusCaptured {
		t.Fatalf("ProcessWebhook captured failed: %+v, err=%v", res1, err)
	}

	updated, _ := engine.GetPayment(ctx, "merch_wh", "tenant_wh", p.ID)
	if updated.Status != StatusCaptured {
		t.Fatalf("expected StatusCaptured after webhook, got %s", updated.Status)
	}

	// 2. Duplicate delivery of the exact same `evt_wh_captured_100` is idempotently ignored
	resDup, err := engine.ProcessWebhook(ctx, "merch_wh", capturedPayload, signPayload(capturedPayload))
	if err != nil || !resDup.Duplicate {
		t.Fatalf("expected duplicate webhook Duplicate=true, got %+v, err=%v", resDup, err)
	}

	// 3. Out-of-order older `payment.authorized` webhook arriving AFTER `payment.captured` must be ignored without regressing status
	authPayload, _ := json.Marshal(ProviderWebhookEvent{
		EventID:           "evt_wh_auth_099",
		EventType:         "payment.authorized",
		ProviderPaymentID: p.ProviderPaymentID,
		LocalPaymentID:    p.ID,
		NewStatus:         StatusAuthorized,
		Amount:            Money{Amount: 6000, Currency: USD},
		OccurredAt:        now.Add(-10 * time.Second),
	})
	resOut, err := engine.ProcessWebhook(ctx, "merch_wh", authPayload, signPayload(authPayload))
	if err != nil || !resOut.OutOfOrderIgnored {
		t.Fatalf("expected OutOfOrderIgnored=true, got %+v, err=%v", resOut, err)
	}
	stillCaptured, _ := engine.GetPayment(ctx, "merch_wh", "tenant_wh", p.ID)
	if stillCaptured.Status != StatusCaptured {
		t.Fatalf("out-of-order webhook regressed payment status to %s", stillCaptured.Status)
	}
}

func TestSubscriptionsProrationDunningAndDisputes(t *testing.T) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:   "merch_sub",
		TenantID:     "tenant_sub",
		ProviderName: "deterministic",
		Environment:  EnvSandbox,
		SecretKey:    "det_sub_sec",
	}
	currentNow := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	engine, err := NewEngine(EngineConfig{
		Store:     store,
		Providers: []Provider{det},
		Merchants: []MerchantAccount{acct},
		Now:       func() time.Time { return currentNow },
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	ctx := context.Background()
	cust, err := engine.CreateCustomer(ctx, CreateCustomerInput{
		MerchantID: "merch_sub",
		TenantID:   "tenant_sub",
		Email:      "subscriber@example.com",
		Name:       "Subscriber Corp",
	})
	if err != nil {
		t.Fatalf("CreateCustomer failed: %v", err)
	}
	goodPM, err := engine.AttachPaymentMethod(ctx, AttachPaymentMethodInput{
		MerchantID:        "merch_sub",
		TenantID:          "tenant_sub",
		CustomerID:        cust.ID,
		ProviderMethodRef: "pm_card_good",
		Type:              MethodCard,
		Reusable:          true,
		SetAsDefault:      true,
	})
	if err != nil {
		t.Fatalf("AttachPaymentMethod failed: %v", err)
	}

	if err := engine.CreatePlan(ctx, Plan{
		ID:         "plan_starter_monthly",
		MerchantID: "merch_sub",
		Name:       "Starter Monthly",
		Interval:   IntervalMonth,
		Amount:     Money{Amount: 3000, Currency: USD}, // $30.00/mo
		TrialDays:  14,
	}); err != nil {
		t.Fatalf("CreatePlan starter failed: %v", err)
	}
	if err := engine.CreatePlan(ctx, Plan{
		ID:         "plan_pro_monthly",
		MerchantID: "merch_sub",
		Name:       "Pro Monthly",
		Interval:   IntervalMonth,
		Amount:     Money{Amount: 9000, Currency: USD}, // $90.00/mo
	}); err != nil {
		t.Fatalf("CreatePlan pro failed: %v", err)
	}

	sub, firstInv, err := engine.CreateSubscription(ctx, CreateSubscriptionInput{
		MerchantID:      "merch_sub",
		TenantID:        "tenant_sub",
		CustomerID:      cust.ID,
		PlanID:          "plan_starter_monthly",
		PaymentMethodID: goodPM.ID,
		IdempotencyKey:  "idem_sub_create_1",
	})
	if err != nil {
		t.Fatalf("CreateSubscription failed: %v", err)
	}
	if sub.Status != SubTrialing || firstInv != nil {
		t.Fatalf("expected SubTrialing with no immediate invoice, got status=%s, inv=%+v", sub.Status, firstInv)
	}

	// Advance clock to end of trial and run ProcessBillingCycle
	currentNow = sub.TrialEnd
	inv1, pay1, err := engine.ProcessBillingCycle(ctx, "merch_sub", "tenant_sub", sub.ID, currentNow)
	if err != nil || inv1 == nil || inv1.Status != InvoicePaid || pay1 == nil {
		t.Fatalf("expected paid $30 invoice after trial, got inv=%+v, pay=%+v, err=%v", inv1, pay1, err)
	}
	subAfterTrial, _ := store.GetSubscription(ctx, "merch_sub", "tenant_sub", sub.ID)

	// Advance clock halfway through the billing period and upgrade from $30 Starter to $90 Pro with proration
	midCycle := subAfterTrial.CurrentPeriodStart.Add(subAfterTrial.CurrentPeriodEnd.Sub(subAfterTrial.CurrentPeriodStart) / 2)
	currentNow = midCycle

	upgradedSub, prorationInv, err := engine.ChangeSubscriptionPlan(ctx, ChangePlanInput{
		MerchantID:     "merch_sub",
		TenantID:       "tenant_sub",
		SubscriptionID: sub.ID,
		NewPlanID:      "plan_pro_monthly",
		AsOf:           midCycle,
		IdempotencyKey: "idem_prorate_1",
	})
	if err != nil {
		t.Fatalf("ChangeSubscriptionPlan failed: %v", err)
	}
	// Half of $90 ($45) minus half of $30 ($15) = $30.00 (3000 cents) net proration charge
	if upgradedSub.PlanID != "plan_pro_monthly" || prorationInv.ProrationDelta.Amount != 3000 || prorationInv.Status != InvoicePaid {
		t.Fatalf("expected proration net charge of 3000 cents, got %+v", prorationInv)
	}

	// Attach a declining card to simulate failed renewal -> subscription enters SubPastDue
	badPM, err := engine.AttachPaymentMethod(ctx, AttachPaymentMethodInput{
		MerchantID:        "merch_sub",
		TenantID:          "tenant_sub",
		CustomerID:        cust.ID,
		ProviderMethodRef: "pm_card_declined_insufficient",
		Type:              MethodCard,
		Reusable:          true,
	})
	if err != nil {
		t.Fatalf("AttachPaymentMethod badPM failed: %v", err)
	}
	upgradedSub.PaymentMethodID = badPM.ID
	_ = store.SaveSubscription(ctx, upgradedSub)

	currentNow = upgradedSub.CurrentPeriodEnd.Add(time.Minute)
	pastDueInv, _, err := engine.ProcessBillingCycle(ctx, "merch_sub", "tenant_sub", sub.ID, currentNow)
	if err == nil || pastDueInv == nil || pastDueInv.Status != InvoiceOpen {
		t.Fatalf("expected declined renewal to return error and leave invoice open, got inv=%+v, err=%v", pastDueInv, err)
	}
	pastDueSub, _ := store.GetSubscription(ctx, "merch_sub", "tenant_sub", sub.ID)
	if pastDueSub.Status != SubPastDue {
		t.Fatalf("expected SubPastDue on declined renewal, got %s", pastDueSub.Status)
	}

	// Customer updates payment method back to goodPM and dunning retry succeeds -> SubActive & InvoicePaid
	recoveredInv, _, err := engine.RetryInvoicePayment(ctx, "merch_sub", "tenant_sub", pastDueInv.ID, goodPM.ID, "idem_dunning_retry_1")
	if err != nil || recoveredInv.Status != InvoicePaid {
		t.Fatalf("expected dunning retry to pay invoice, got inv=%+v, err=%v", recoveredInv, err)
	}
	recoveredSub, _ := store.GetSubscription(ctx, "merch_sub", "tenant_sub", sub.ID)
	if recoveredSub.Status != SubActive {
		t.Fatalf("expected dunning retry to recover subscription to SubActive, got %s", recoveredSub.Status)
	}

	// Open and resolve a dispute on the first invoice's payment
	disputedPay, err := engine.OpenDispute(ctx, OpenDisputeInput{
		MerchantID:        "merch_sub",
		TenantID:          "tenant_sub",
		PaymentID:         inv1.PaymentID,
		ProviderDisputeID: "dp_101",
		Reason:            "fraudulent",
		Amount:            inv1.AmountDue,
		FeeAmount:         Money{Amount: 1500, Currency: USD},
	})
	if err != nil || disputedPay.Status != StatusDisputed || len(disputedPay.Disputes) != 1 {
		t.Fatalf("OpenDispute failed: %+v, err=%v", disputedPay, err)
	}

	restoredPay, err := engine.ResolveDispute(ctx, ResolveDisputeInput{
		MerchantID:    "merch_sub",
		TenantID:      "tenant_sub",
		PaymentID:     inv1.PaymentID,
		DisputeID:     "dp_101",
		Outcome:       DisputeWon,
		EvidenceNotes: "UPS tracking 1Z999AA10123456784 signed by customer",
	})
	if err != nil || restoredPay.Status != StatusCaptured {
		t.Fatalf("expected won dispute to restore payment to StatusCaptured, got %+v, err=%v", restoredPay, err)
	}
}

func TestCheckoutReturnURLAndFulfillmentSafety(t *testing.T) {
	store := NewMemoryStore()
	det := NewDeterministicProvider("deterministic")
	acct := MerchantAccount{
		MerchantID:   "merch_chk",
		TenantID:     "tenant_chk",
		ProviderName: "deterministic",
		Environment:  EnvSandbox,
		SecretKey:    "det_chk_sec",
	}
	engine, err := NewEngine(EngineConfig{
		Store:              store,
		Providers:          []Provider{det},
		Merchants:          []MerchantAccount{acct},
		AllowedReturnHosts: []string{"shop.example.com"},
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	ctx := context.Background()

	// 1. Open redirect protection on CreatePayment
	_, err = engine.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:        "merch_chk",
		TenantID:          "tenant_chk",
		PaymentMethodRef:  "pm_card_ok",
		PaymentMethodType: MethodCard,
		Amount:            Money{Amount: 2500, Currency: USD},
		IdempotencyKey:    "idem_chk_bad_url",
		ReturnURL:         "https://evil-phishing.example.org/steal",
	})
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount for untrusted redirect domain, got %v", err)
	}

	// 2. Unconfirmed redirect payment must NOT be ready for fulfillment merely because user visited return URL
	p, err := engine.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         "merch_chk",
		TenantID:           "tenant_chk",
		PaymentMethodRef:   "pm_3ds_challenge",
		PaymentMethodType:  MethodCard,
		Amount:             Money{Amount: 2500, Currency: USD},
		CaptureManual:      false,
		ConfirmImmediately: false,
		IdempotencyKey:     "idem_chk_1",
		ReturnURL:          "https://shop.example.com/checkout/return",
		LineItems: []LineItem{
			{SKU: "BOOK-GO", Name: "RawGo Architecture Handbook", Quantity: 1, UnitPrice: Money{Amount: 2500, Currency: USD}},
		},
	})
	if err != nil {
		t.Fatalf("CreatePayment failed: %v", err)
	}

	ready, verifiedPay, err := engine.VerifyReturnAndCheckFulfillment(ctx, "merch_chk", "tenant_chk", p.ID)
	if err != nil || ready || verifiedPay.Status != StatusRequiresAction {
		t.Fatalf("expected unconfirmed redirect payment to NOT be ready for fulfillment, got ready=%v, status=%s", ready, verifiedPay.Status)
	}

	// Render accessible server-side checkout HTML and verify zero raw card inputs
	rec := httptest.NewRecorder()
	if err := RenderCheckoutHTML(rec, verifiedPay, "/checkout/confirm", "csrf_tok_123"); err != nil {
		t.Fatalf("RenderCheckoutHTML failed: %v", err)
	}
	htmlOut := rec.Body.String()
	if !strings.Contains(htmlOut, "25.00 USD") || !strings.Contains(htmlOut, `name="_csrf"`) {
		t.Fatalf("expected formatted 25.00 USD and CSRF token in checkout HTML, got:\n%s", htmlOut)
	}
	if strings.Contains(htmlOut, `name="card_number"`) || strings.Contains(htmlOut, `name="cvv"`) {
		t.Fatalf("checkout HTML must never render raw PAN or CVV fields")
	}

	// Confirm payment -> now fulfillment check succeeds
	_, err = engine.ConfirmPayment(ctx, ConfirmPaymentInput{
		MerchantID:       "merch_chk",
		TenantID:         "tenant_chk",
		PaymentID:        p.ID,
		PaymentMethodRef: "pm_tok_valid",
		IdempotencyKey:   "idem_confirm_1",
	})
	if err != nil {
		t.Fatalf("ConfirmPayment failed: %v", err)
	}
	readyAfterConfirm, _, err := engine.VerifyReturnAndCheckFulfillment(ctx, "merch_chk", "tenant_chk", p.ID)
	if err != nil || !readyAfterConfirm {
		t.Fatalf("expected confirmed & captured payment to be ready for fulfillment, got ready=%v, err=%v", readyAfterConfirm, err)
	}
}
