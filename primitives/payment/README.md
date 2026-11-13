# `rawgo-payment` (`github.com/ericsonweah/rawgo/primitives/payment`)

**Version:** `v0.1.0`  
**Go Version:** `go 1.27`  
**Dependencies:** `0` (100% Go standard library; zero third-party or sibling RawGo dependencies)

`rawgo-payment` is RawGo's standalone, financial-grade payment and billing primitive. It provides exact minor-unit monetary arithmetic across 28 ISO 4217 currencies (0, 2, and 3 decimals), a strict payment state machine, idempotency with SHA-256 request fingerprinting, crash-recovering durable journal persistence, direct official HTTP provider adapters (`StripeProvider` and `PayPalProvider`) alongside a fault-injecting `DeterministicProvider`, signed webhook verification with replay and out-of-order protection, recurring subscriptions with mid-cycle proration and dunning recovery, dispute handling, and authoritative state reconciliation.

---

## 1. Threat Model & Financial Safety Invariants

| Protected Asset / Invariant | Threat / Failure Mode | Enforcement Mechanism | Verification Evidence |
|---|---|---|---|
| **Exact Monetary Precision** | Floating-point representation drift, negative/zero charge injection, currency confusion (`USD` + `JPY`), integer overflow | [`Money`](money_and_currency.go) stores `int64` minor units + uppercase [`Currency`](money_and_currency.go); `Add`/`Sub`/`MultiplyInt`/`MultiplyBasisPoints`/`Allocate` check currency match and `int64` overflow; [`CalculateOrderTotal`](money_and_currency.go) computes totals server-side | [`TestMoneyArithmeticAndCurrencies`](payment_test.go), [`FuzzParseDecimalMoney`](fuzz_bench_test.go), [`FuzzMoneyAllocate`](fuzz_bench_test.go) |
| **Idempotency & Double-Charge Prevention** | Duplicate client retries, concurrent double-clicks, or payload tampering under an existing idempotency key | [`Store.ReserveIdempotency`](models_state_and_store.go) locks `ScopedKey`, compares SHA-256 request fingerprint (`ErrIdempotencyConflict`), and replays cached responses (`IdemCompleted`) or blocks concurrent/uncertain retries (`ErrIdempotencyInProgress`) | [`TestEnginePaymentLifecycleIdempotencyAndConcurrency`](payment_test.go) |
| **Uncertain Outcomes & Crash Recovery** | Network timeout or process crash *after* provider accepts a charge/capture/refund | Outbound mutation transport errors classify as [`CategoryUncertainOutcome`](models_state_and_store.go) and persist [`StatusUncertain`](models_state_and_store.go); [`FileJournalStore`](models_state_and_store.go) converts interrupted `IdemInProgress` operations to `IdemUncertain` on restart; [`Engine.ReconcileUncertainPayments`](workflows_billing_and_reconcile.go) queries provider state before any retry | [`TestUncertainOutcomeAndCrashRecoveryJournal`](payment_test.go) |
| **PCI Scope & Secret Redaction** | Accidental storage or logging of raw card PANs, CVVs, API keys, or webhook secrets | [`ValidateNoRawCardData`](models_state_and_store.go) scans token references and metadata for forbidden keys (`pan`, `cvv`, `cvc`, `card_number`, `pin`) and Luhn-valid 13–19 digit sequences (`ErrPanOrCvvForbidden`); [`MerchantAccount.String`](providers.go) and [`RedactMetadata`](models_state_and_store.go) redact secrets | [`TestEnginePaymentLifecycleIdempotencyAndConcurrency`](payment_test.go), [`FuzzValidateNoRawCardData`](fuzz_bench_test.go) |
| **Webhook Authenticity & Ordering** | Forged webhook events, replay attacks, or older `payment.authorized` events overwriting `payment.captured` | [`VerifyHMACWebhookHeader`](providers.go) verifies constant-time HMAC-SHA256 across active and rotated secrets with timestamp tolerance; [`Engine.ProcessWebhook`](webhooks_and_checkout_http.go) deduplicates `EventID` and enforces [`StatusProgressionRank`](models_state_and_store.go) | [`TestWebhookDeduplicationOutOfOrderAndReplay`](payment_test.go), [`FuzzVerifyHMACWebhookHeader`](fuzz_bench_test.go) |
| **Fulfillment & Redirect Safety** | Open redirects via `ReturnURL` or premature order fulfillment from unverified `?status=success` browser redirects | [`ValidateCheckoutReturnURL`](webhooks_and_checkout_http.go) enforces allowlisted hosts; [`IsReadyForFulfillment`](webhooks_and_checkout_http.go) and [`VerifyReturnAndCheckFulfillment`](webhooks_and_checkout_http.go) require authoritative `StatusCaptured` / `StatusPartiallyCaptured` | [`TestCheckoutReturnURLAndFulfillmentSafety`](payment_test.go) |

---

## 2. Provider Capability Matrix

| Provider | Adapter Type | Supported Methods | Manual & Partial Capture | Partial Refund | Webhooks (HMAC + Secret Rotation) | Subscriptions & Disputes |
|---|---|---|---|---|---|---|
| **Stripe** (`"stripe"`) | [`StripeProvider`](providers.go) (Direct REST `/v1/payment_intents`, `/v1/refunds`, API `2024-06-20`) | `card`, `bank_transfer`, `wallet` | Yes | Yes | `Stripe-Signature` (`t=...,v1=...`) | Yes |
| **PayPal** (`"paypal"`) | [`PayPalProvider`](providers.go) (Direct REST `/v2/checkout/orders`, `/v2/payments/authorizations`, `/v2/payments/captures`) | `wallet`, `card` | Yes | Yes | `X-PayPal-Signature` / `PayPal-Transmission-Sig` | Yes |
| **Deterministic** (`"deterministic"`) | [`DeterministicProvider`](providers.go) (In-memory simulator + network-drop fault injector) | `card`, `bank_transfer`, `wallet`, `mobile_money` | Yes | Yes | `X-Payment-Signature` / `Stripe-Signature` | Yes |

---

## 3. Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/payment"
)

func main() {
	ctx := context.Background()
	det := payment.NewDeterministicProvider("deterministic")
	acct := payment.MerchantAccount{
		MerchantID:     "merch_acme",
		TenantID:       "tenant_acme",
		ProviderName:   "deterministic",
		Environment:    payment.EnvSandbox,
		SecretKey:      "sk_test_acme",
		FeeRateBPS:     290,
		FixedFeeMinor:  30,
		WebhookSecrets: [][]byte{[]byte("whsec_acme_secret")},
	}

	eng, _ := payment.NewEngine(payment.EngineConfig{
		Store:              payment.NewMemoryStore(),
		Providers:          []payment.Provider{det},
		Merchants:          []payment.MerchantAccount{acct},
		AllowedReturnHosts: []string{"shop.acme.example"},
	})

	rec, err := eng.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         "merch_acme",
		TenantID:           "tenant_acme",
		PaymentMethodRef:   "pm_tok_visa_4242",
		PaymentMethodType:  payment.MethodCard,
		Amount:             payment.MustMoney(4999, payment.USD),
		CaptureManual:      false,
		ConfirmImmediately: true,
		IdempotencyKey:     "order_1001_charge",
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("Payment %s status=%s net=%s\n", rec.ID, rec.Status, rec.NetSettlementAmount)
}
```

---

## 4. Isolated Verification Commands

```bash
cd primitives/payment
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -run=^$ -bench=. -benchmem .
```
