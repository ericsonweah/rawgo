package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/payment"
)

// ShowcaseReport summarizes the end-to-end payment workflows executed by RunShowcase.
type ShowcaseReport struct {
	AllocatedShares      []string                     `json:"allocated_shares"`
	PaymentID            string                       `json:"payment_id"`
	FinalPaymentStatus   payment.PaymentStatus        `json:"final_payment_status"`
	CapturedAmount       string                       `json:"captured_amount"`
	RefundedAmount       string                       `json:"refunded_amount"`
	NetSettlement        string                       `json:"net_settlement"`
	ReconciledStatus     payment.PaymentStatus        `json:"reconciled_status"`
	SubscriptionID       string                       `json:"subscription_id"`
	ProrationInvoicePaid string                       `json:"proration_invoice_paid"`
	WebhookDuplicate     bool                         `json:"webhook_duplicate"`
	Metrics              payment.EngineMetricsSnapshot `json:"metrics"`
}

// NewShowcaseEngine constructs a configured standalone payment.Engine with a deterministic provider.
func NewShowcaseEngine() (*payment.Engine, *payment.DeterministicProvider, error) {
	det := payment.NewDeterministicProvider("deterministic")
	acct := payment.MerchantAccount{
		MerchantID:     "merch_showcase",
		TenantID:       "tenant_showcase",
		ProviderName:   "deterministic",
		Environment:    payment.EnvSandbox,
		SecretKey:      "sk_test_showcase_secret",
		FeeRateBPS:     290,
		FixedFeeMinor:  30,
		WebhookSecrets: [][]byte{[]byte("whsec_showcase_signing_secret")},
	}
	eng, err := payment.NewEngine(payment.EngineConfig{
		Store:              payment.NewMemoryStore(),
		Providers:          []payment.Provider{det},
		Merchants:          []payment.MerchantAccount{acct},
		AllowedReturnHosts: []string{"shop.rawgo.local"},
	})
	return eng, det, err
}

// RunShowcase executes the complete standalone payment workflow and returns a verifiable ShowcaseReport.
func RunShowcase(ctx context.Context) (*ShowcaseReport, error) {
	eng, det, err := NewShowcaseEngine()
	if err != nil {
		return nil, err
	}

	// 1. Penny-exact allocation ($100.00 split 1:1:1 -> 33.34 USD, 33.33 USD, 33.33 USD)
	hundredUSD := payment.MustMoney(10000, payment.USD)
	shares, err := hundredUSD.Allocate([]int64{1, 1, 1})
	if err != nil {
		return nil, err
	}
	shareStrs := make([]string, len(shares))
	for i, s := range shares {
		shareStrs[i] = s.String()
	}

	// 2. Customer & tokenized payment method
	cust, err := eng.CreateCustomer(ctx, payment.CreateCustomerInput{
		MerchantID: "merch_showcase",
		TenantID:   "tenant_showcase",
		Email:      "buyer@rawgo.local",
		Name:       "Ada Lovelace",
	})
	if err != nil {
		return nil, err
	}
	pm, err := eng.AttachPaymentMethod(ctx, payment.AttachPaymentMethodInput{
		MerchantID:        "merch_showcase",
		TenantID:          "tenant_showcase",
		CustomerID:        cust.ID,
		ProviderMethodRef: "pm_tok_visa_4242",
		Type:              payment.MethodCard,
		Brand:             "visa",
		Last4:             "4242",
		ExpMonth:          12,
		ExpYear:           2030,
		Reusable:          true,
		SetAsDefault:      true,
	})
	if err != nil {
		return nil, err
	}

	// 3. Authorize $120.00 with server-priced line items, capture $80.00 + $40.00, refund $25.00
	pay, err := eng.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         "merch_showcase",
		TenantID:           "tenant_showcase",
		CustomerID:         cust.ID,
		PaymentMethodID:    pm.ID,
		Amount:             payment.MustMoney(12000, payment.USD),
		LineItems: []payment.LineItem{
			{SKU: "RAWGO-ENT", Name: "RawGo Enterprise License", Quantity: 1, UnitPrice: payment.MustMoney(12000, payment.USD)},
		},
		CaptureManual:      true,
		ConfirmImmediately: true,
		ReturnURL:          "https://shop.rawgo.local/orders/complete",
		IdempotencyKey:     "idem_showcase_auth_1",
	})
	if err != nil {
		return nil, err
	}

	if _, err := eng.CapturePayment(ctx, payment.CapturePaymentInput{
		MerchantID:     "merch_showcase",
		TenantID:       "tenant_showcase",
		PaymentID:      pay.ID,
		Amount:         payment.MustMoney(8000, payment.USD),
		IdempotencyKey: "idem_showcase_cap_1",
	}); err != nil {
		return nil, err
	}
	if _, err := eng.CapturePayment(ctx, payment.CapturePaymentInput{
		MerchantID:     "merch_showcase",
		TenantID:       "tenant_showcase",
		PaymentID:      pay.ID,
		Amount:         payment.MustMoney(4000, payment.USD),
		IdempotencyKey: "idem_showcase_cap_2",
	}); err != nil {
		return nil, err
	}
	payAfterRefund, err := eng.RefundPayment(ctx, payment.RefundPaymentInput{
		MerchantID:     "merch_showcase",
		TenantID:       "tenant_showcase",
		PaymentID:      pay.ID,
		Amount:         payment.MustMoney(2500, payment.USD),
		Reason:         "customer_partial_return",
		IdempotencyKey: "idem_showcase_ref_1",
	})
	if err != nil {
		return nil, err
	}

	// 4. Uncertain outcome fault injection + reconciliation healing
	det.InjectUncertainDropOnNextMutation()
	_, uncertainErr := eng.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         "merch_showcase",
		TenantID:           "tenant_showcase",
		CustomerID:         cust.ID,
		PaymentMethodID:    pm.ID,
		Amount:             payment.MustMoney(5000, payment.USD),
		ConfirmImmediately: true,
		IdempotencyKey:     "idem_showcase_uncertain_1",
	})
	if !payment.IsUncertainOutcome(uncertainErr) {
		return nil, fmt.Errorf("expected uncertain outcome error, got %v", uncertainErr)
	}
	reports, err := eng.ReconcileUncertainPayments(ctx, "merch_showcase")
	if err != nil || len(reports) != 1 {
		return nil, fmt.Errorf("reconciliation failed: %v (reports=%d)", err, len(reports))
	}

	// 5. Signed webhook verification & replay deduplication
	now := time.Now().UTC().Truncate(time.Second)
	whBody, _ := json.Marshal(payment.ProviderWebhookEvent{
		EventID:           "evt_showcase_wh_1",
		EventType:         "payment.captured",
		ProviderPaymentID: pay.ProviderPaymentID,
		LocalPaymentID:    pay.ID,
		NewStatus:         payment.StatusPartiallyRefunded,
		Amount:            payment.MustMoney(12000, payment.USD),
		OccurredAt:        now,
	})
	hdr := http.Header{}
	hdr.Set("X-Payment-Signature", payment.ComputeHMACWebhookHeader([]byte("whsec_showcase_signing_secret"), now, whBody))
	if _, err := eng.ProcessWebhook(ctx, "merch_showcase", whBody, hdr); err != nil {
		return nil, err
	}
	dupRes, err := eng.ProcessWebhook(ctx, "merch_showcase", whBody, hdr)
	if err != nil {
		return nil, err
	}

	// 6. Recurring subscription & mid-cycle proration upgrade
	if err := eng.CreatePlan(ctx, payment.Plan{
		ID:         "plan_basic",
		MerchantID: "merch_showcase",
		Name:       "Basic Monthly",
		Amount:     payment.MustMoney(2000, payment.USD),
		Interval:   payment.IntervalMonth,
	}); err != nil {
		return nil, err
	}
	if err := eng.CreatePlan(ctx, payment.Plan{
		ID:         "plan_scale",
		MerchantID: "merch_showcase",
		Name:       "Scale Monthly",
		Amount:     payment.MustMoney(6000, payment.USD),
		Interval:   payment.IntervalMonth,
	}); err != nil {
		return nil, err
	}
	sub, _, err := eng.CreateSubscription(ctx, payment.CreateSubscriptionInput{
		MerchantID:      "merch_showcase",
		TenantID:        "tenant_showcase",
		CustomerID:      cust.ID,
		PlanID:          "plan_basic",
		PaymentMethodID: pm.ID,
		IdempotencyKey:  "idem_showcase_sub_1",
	})
	if err != nil {
		return nil, err
	}
	midPeriod := sub.CurrentPeriodStart.Add(sub.CurrentPeriodEnd.Sub(sub.CurrentPeriodStart) / 2)
	_, proratedInv, err := eng.ChangeSubscriptionPlan(ctx, payment.ChangePlanInput{
		MerchantID:     "merch_showcase",
		TenantID:       "tenant_showcase",
		SubscriptionID: sub.ID,
		NewPlanID:      "plan_scale",
		AsOf:           midPeriod,
		IdempotencyKey: "idem_showcase_prorate_1",
	})
	if err != nil {
		return nil, err
	}

	return &ShowcaseReport{
		AllocatedShares:      shareStrs,
		PaymentID:            payAfterRefund.ID,
		FinalPaymentStatus:   payAfterRefund.Status,
		CapturedAmount:       payAfterRefund.CapturedAmount.String(),
		RefundedAmount:       payAfterRefund.RefundedAmount.String(),
		NetSettlement:        payAfterRefund.NetSettlementAmount.String(),
		ReconciledStatus:     reports[0].ReconciledStatus,
		SubscriptionID:       sub.ID,
		ProrationInvoicePaid: proratedInv.AmountPaid.String(),
		WebhookDuplicate:     dupRes.Duplicate,
		Metrics:              eng.MetricsSnapshot(),
	}, nil
}

func main() {
	addr := flag.String("addr", "", "optional HTTP listen address (e.g. 127.0.0.1:8095); if empty, runs one-shot verification")
	flag.Parse()

	ctx := context.Background()
	report, err := RunShowcase(ctx)
	if err != nil {
		log.Fatalf("payment showcase failed: %v", err)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)

	if *addr != "" {
		eng, _, err := NewShowcaseEngine()
		if err != nil {
			log.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/webhook", eng.WebhookHandler("merch_showcase"))
		mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(eng.MetricsSnapshot())
		})
		fmt.Fprintf(os.Stderr, "payment-showcase listening on %s\n", *addr)
		log.Fatal(http.ListenAndServe(*addr, mux))
	}
}
