package mvc

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// DefaultPaymentMerchantID is the default sandbox merchant account registered on App.Payment.
const DefaultPaymentMerchantID = "merch_default"

func (a *App) configurePaymentIntegration(secretBytes, prevSecretBytes [][]byte) error {
	journalPath := filepath.Join(a.DataDir, "payment", "journal.jsonl")
	store, err := payment.NewFileJournalStore(journalPath)
	if err != nil {
		return fmt.Errorf("mvc: payment store init failed: %w", err)
	}

	var whSecrets [][]byte
	if len(secretBytes) > 0 && len(secretBytes[0]) > 0 {
		if derived, derr := security.DeriveKey(secretBytes[0], "rawgo-mvc-payment-webhook", 32); derr == nil {
			whSecrets = append(whSecrets, derived)
		}
	}
	for _, ps := range prevSecretBytes {
		if len(ps) > 0 {
			if derived, derr := security.DeriveKey(ps, "rawgo-mvc-payment-webhook", 32); derr == nil {
				whSecrets = append(whSecrets, derived)
			}
		}
	}
	if len(whSecrets) == 0 {
		whSecrets = [][]byte{[]byte("rawgo-mvc-default-webhook-secret")}
	}

	detProv := payment.NewDeterministicProvider("deterministic")
	stripeProv := payment.NewStripeProvider(payment.StripeProviderOptions{})
	paypalProv := payment.NewPayPalProvider(payment.PayPalProviderOptions{})

	defaultMerchant := payment.MerchantAccount{
		MerchantID:     DefaultPaymentMerchantID,
		TenantID:       "default",
		ProviderName:   "deterministic",
		Environment:    payment.EnvSandbox,
		SecretKey:      "sk_test_mvc_default_deterministic",
		FeeRateBPS:     290,
		FixedFeeMinor:  30,
		WebhookSecrets: whSecrets,
	}

	eng, err := payment.NewEngine(payment.EngineConfig{
		Store:              store,
		Providers:          []payment.Provider{detProv, stripeProv, paypalProv},
		Merchants:          []payment.MerchantAccount{defaultMerchant},
		AllowedReturnHosts: []string{"localhost", "127.0.0.1", "shop.rawgo.local"},
		Observer: func(ev payment.PaymentEvent) {
			if a.Metrics != nil {
				a.Metrics.Counter("rawgo_payment_events_total").Inc()
			}
			if a.Events != nil {
				meta := map[string]any{
					"event_type":          ev.EventType,
					"merchant_id":         ev.MerchantID,
					"tenant_id":           ev.TenantID,
					"payment_id":          ev.PaymentID,
					"provider_name":       ev.ProviderName,
					"provider_payment_id": ev.ProviderPaymentID,
					"status":              string(ev.Status),
					"amount":              ev.Amount.String(),
					"correlation_id":      ev.CorrelationID,
				}
				_ = a.Events.Publish(context.Background(), event.Event{
					Name:     "payment." + ev.EventType,
					Source:   "payment",
					Payload:  ev,
					Metadata: meta,
				})
			}
		},
	})
	if err != nil {
		return err
	}

	a.Payment = eng
	a.PaymentDeterministic = detProv

	if a.Health != nil {
		a.Health.Register("payment", func(_ context.Context) error {
			if a.Payment == nil {
				return fmt.Errorf("payment engine not initialized")
			}
			return nil
		})
	}

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and background jobs
	a.RegisterOperation("payment.create", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		merchantID, _ := input["merchant_id"].(string)
		if strings.TrimSpace(merchantID) == "" {
			merchantID = DefaultPaymentMerchantID
		}
		tenantID, _ := input["tenant_id"].(string)
		if strings.TrimSpace(tenantID) == "" {
			tenantID = "default"
		}
		currencyStr, _ := input["currency"].(string)
		if strings.TrimSpace(currencyStr) == "" {
			currencyStr = "USD"
		}
		var amountMinor int64
		switch v := input["amount"].(type) {
		case int64:
			amountMinor = v
		case int:
			amountMinor = int64(v)
		case float64:
			amountMinor = int64(v)
		}
		methodRef, _ := input["payment_method_ref"].(string)
		if strings.TrimSpace(methodRef) == "" {
			methodRef = "pm_tok_mvc_default"
		}
		idemKey, _ := input["idempotency_key"].(string)
		captureManual, _ := input["capture_manual"].(bool)
		description, _ := input["description"].(string)

		return app.Payment.CreatePayment(ctx, payment.CreatePaymentInput{
			MerchantID:         merchantID,
			TenantID:           tenantID,
			PaymentMethodRef:   methodRef,
			PaymentMethodType:  payment.MethodCard,
			Amount:             payment.Money{Amount: amountMinor, Currency: payment.Currency(currencyStr)},
			CaptureManual:      captureManual,
			ConfirmImmediately: true,
			Description:        description,
			IdempotencyKey:     idemKey,
		})
	})

	a.RegisterOperation("payment.reconcile", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		merchantID, _ := input["merchant_id"].(string)
		if strings.TrimSpace(merchantID) == "" {
			merchantID = DefaultPaymentMerchantID
		}
		return app.Payment.ReconcileUncertainPayments(ctx, merchantID)
	})

	return nil
}

// MountPaymentWebhookRoute mounts a signed, replay-protected payment webhook endpoint on the MVC Router.
func (a *App) MountPaymentWebhookRoute(pattern, merchantID string) {
	if strings.TrimSpace(merchantID) == "" {
		merchantID = DefaultPaymentMerchantID
	}
	a.Router.Post(pattern, a.Payment.WebhookHandler(merchantID))
}

// CreateCheckoutPayment creates a payment via App.Payment using the default merchant if MerchantID is empty.
func (a *App) CreateCheckoutPayment(ctx context.Context, in payment.CreatePaymentInput) (*payment.PaymentRecord, error) {
	if strings.TrimSpace(in.MerchantID) == "" {
		in.MerchantID = DefaultPaymentMerchantID
	}
	if strings.TrimSpace(in.TenantID) == "" {
		in.TenantID = "default"
	}
	return a.Payment.CreatePayment(ctx, in)
}

// CaptureAuthorizedPayment captures all or part of an authorized payment via App.Payment.
func (a *App) CaptureAuthorizedPayment(ctx context.Context, in payment.CapturePaymentInput) (*payment.PaymentRecord, error) {
	if strings.TrimSpace(in.MerchantID) == "" {
		in.MerchantID = DefaultPaymentMerchantID
	}
	if strings.TrimSpace(in.TenantID) == "" {
		in.TenantID = "default"
	}
	return a.Payment.CapturePayment(ctx, in)
}

// RefundCapturedPayment refunds all or part of a captured payment via App.Payment.
func (a *App) RefundCapturedPayment(ctx context.Context, in payment.RefundPaymentInput) (*payment.PaymentRecord, error) {
	if strings.TrimSpace(in.MerchantID) == "" {
		in.MerchantID = DefaultPaymentMerchantID
	}
	if strings.TrimSpace(in.TenantID) == "" {
		in.TenantID = "default"
	}
	return a.Payment.RefundPayment(ctx, in)
}

// ReconcileMerchantPayments reconciles all StatusUncertain payments for merchantID.
func (a *App) ReconcileMerchantPayments(ctx context.Context, merchantID string) ([]*payment.ReconciliationReport, error) {
	if strings.TrimSpace(merchantID) == "" {
		merchantID = DefaultPaymentMerchantID
	}
	return a.Payment.ReconcileUncertainPayments(ctx, merchantID)
}
