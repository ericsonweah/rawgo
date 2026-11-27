package payment

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestStripeAndLemonSqueezySubscriptionWebhooksAndModeGate(t *testing.T) {
	now := time.Date(2026, 11, 19, 5, 0, 0, 0, time.UTC)
	stripeSecret := []byte("whsec_live_stripe_test_key_2026")
	lsSecret := []byte("ls_whsec_key_2026")

	// 1. Live Stripe subscription webhook succeeds under EnvLive and fails under EnvSandbox!
	stripeBody := []byte(`{
		"id": "evt_sub_live_001",
		"type": "customer.subscription.updated",
		"livemode": true,
		"created": 1795064400,
		"data": {
			"object": {
				"id": "sub_1QabcXYZ",
				"customer": "cus_999",
				"status": "active",
				"amount": 14900,
				"currency": "usd",
				"current_period_end": 1797656400,
				"metadata": {
					"org_id": "org_acme",
					"plan_code": "scale"
				}
			}
		}
	}`)
	stripeHdr := make(http.Header)
	stripeHdr.Set("Stripe-Signature", ComputeHMACWebhookHeader(stripeSecret, now, stripeBody))

	if _, err := VerifyAndParseSubscriptionWebhook("stripe", EnvSandbox, stripeBody, stripeHdr, [][]byte{stripeSecret}, 5*time.Minute, now); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("expected ErrEnvironmentMismatch when sending livemode=true Stripe event to EnvSandbox, got %v", err)
	}

	evStripe, err := VerifyAndParseSubscriptionWebhook("stripe", EnvLive, stripeBody, stripeHdr, [][]byte{stripeSecret}, 5*time.Minute, now)
	if err != nil {
		t.Fatalf("VerifyAndParseSubscriptionWebhook(stripe, EnvLive): %v", err)
	}
	if evStripe.TenantID != "org_acme" || evStripe.PlanCode != "scale" || evStripe.State != SubStateActive || !evStripe.LiveMode {
		t.Fatalf("unexpected parsed Stripe subscription webhook: %+v", evStripe)
	}

	// 2. LemonSqueezy test_mode webhook succeeds under EnvSandbox and fails under EnvLive!
	lsBody := []byte(`{
		"meta": {
			"event_name": "subscription_payment_failed",
			"webhook_id": "wh_ls_009",
			"test_mode": true,
			"custom_data": {
				"org_id": "org_beta",
				"plan_code": "growth"
			}
		},
		"data": {
			"id": "88421",
			"type": "subscriptions",
			"attributes": {
				"status": "past_due",
				"customer_id": 4412,
				"total": 4900,
				"currency": "USD",
				"renews_at": "2026-12-19T05:00:00Z"
			}
		}
	}`)
	lsHdr := make(http.Header)
	lsHdr.Set("X-Signature", ComputeHexHMACSignature(lsSecret, lsBody))

	if _, err := VerifyAndParseSubscriptionWebhook("lemonsqueezy", EnvLive, lsBody, lsHdr, [][]byte{lsSecret}, 5*time.Minute, now); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("expected ErrEnvironmentMismatch when sending test_mode=true LemonSqueezy event to EnvLive, got %v", err)
	}

	evLS, err := VerifyAndParseSubscriptionWebhook("lemonsqueezy", EnvSandbox, lsBody, lsHdr, [][]byte{lsSecret}, 5*time.Minute, now)
	if err != nil {
		t.Fatalf("VerifyAndParseSubscriptionWebhook(lemonsqueezy, EnvSandbox): %v", err)
	}
	if evLS.TenantID != "org_beta" || evLS.PlanCode != "growth" || evLS.State != SubStatePastDue || evLS.LiveMode {
		t.Fatalf("unexpected parsed LemonSqueezy subscription webhook: %+v", evLS)
	}

	// Forged X-Signature must be rejected with ErrWebhookVerificationFailed!
	forgedHdr := make(http.Header)
	forgedHdr.Set("X-Signature", ComputeHexHMACSignature([]byte("wrong-key"), lsBody))
	if _, err := VerifyAndParseSubscriptionWebhook("lemonsqueezy", EnvSandbox, lsBody, forgedHdr, [][]byte{lsSecret}, 5*time.Minute, now); !errors.Is(err, ErrWebhookVerificationFailed) {
		t.Fatalf("expected ErrWebhookVerificationFailed on forged X-Signature, got %v", err)
	}
}
