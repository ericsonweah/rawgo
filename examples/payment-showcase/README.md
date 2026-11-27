# `examples/payment-showcase` — Standalone `rawgo-payment` Showcase

Demonstrates direct, standalone consumption of [`github.com/ericsonweah/rawgo/primitives/payment`](../../primitives/payment) (`v0.1.0`) in an ordinary Go application without importing `github.com/ericsonweah/rawgo/mvc` or any third-party packages.

## Capabilities Demonstrated

1. **Exact Monetary Arithmetic & Allocation**: Splits `$100.00 USD` across `[1, 1, 1]` into `33.34 USD`, `33.33 USD`, and `33.33 USD` with zero penny loss.
2. **Customer & Tokenized Method Attachment**: Creates a customer profile and attaches a tokenized Visa reference (`pm_tok_visa_4242`) while enforcing raw PAN/CVV rejection.
3. **Manual Authorization, Partial Captures & Partial Refund**: Authorizes `$120.00 USD`, captures `$80.00 USD` + `$40.00 USD`, and partially refunds `$25.00 USD` with fee and net settlement calculation.
4. **Uncertain Outcome Fault Injection & Reconciliation**: Injects a simulated mid-flight network reset after provider acceptance, verifies `StatusUncertain` persistence, and heals state via `ReconcileUncertainPayments`.
5. **Signed Webhook Verification & Deduplication**: Verifies HMAC-SHA256 `X-Payment-Signature` headers and deduplicates replayed webhook deliveries.
6. **Subscriptions & Mid-Cycle Proration**: Enrolls the customer in a `$20.00/month` plan and upgrades mid-cycle to a `$60.00/month` plan, generating and collecting an exact `$20.00 USD` prorated invoice.

## Verification Commands

```bash
cd examples/payment-showcase
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run .
```
