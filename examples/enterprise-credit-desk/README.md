# RawGo Enterprise Credit Desk (`examples/enterprise-credit-desk`)

`enterprise-credit-desk` is a runnable institutional lending, GAAP double-entry accounting, scientific yield/risk modeling, and single-port multiprotocol showcase built with **100% zero third-party dependencies** (`CGO_ENABLED=0`, Go standard library + RawGo first-party modules only).

It proves RawGo's **Independent Primitive Architecture** and **Standalone <-> MVC Bit-Exact Parity** side by side:

1. **Standalone Primitive Composition (`./standalone`)** — Imports **only** standalone RawGo primitives (`primitives/ledger`, `primitives/gaussquad`, `primitives/tensor`, `primitives/sim`, `primitives/view`, `primitives/router`, `primitives/unified`) with **zero `mvc` dependency** (verified via `go list` in tests).
2. **Opinionated MVC Composition (`.` / `main.go`)** — Composes those **exact same public implementations** onto `mvc.App` (`app.Router`, `app.Ledger.Engine`, `app.CPUBudget`, `app.Views`, `app.PublishMandatoryAudit` / `RecordAudit`, `app.AdminResources`).

---

## Supported Scope & Capabilities

### 1. Multi-Product Lending & Double-Entry Accounting (`primitives/ledger`)
- **Chart of Accounts & Statements**: Typed Asset, Contra-Asset, Liability, Equity, Revenue, and Expense accounts producing balanced **Trial Balance**, **Balance Sheet** (`Assets == Liabilities + Equity + Retained Net Income`), and **Income Statement** reports in exact integer minor units (`USD` cents).
- **Product A — Fixed-Rate Amortizing Mortgage (`MORT-2026-001`)**:
  - Arbitrary-precision `big.Int` / `big.Rat` level-payment calculation (`30/360_US`, `HALF_EVEN`), scheduled monthly curtailments, and final-installment penny conservation (`PrincipalExactConserved == true`).
  - Truth-in-Lending **Regulation Z (12 CFR 1026.22 / Appendix J) Actuarial APR** solved to `0.01 bps` precision with statutory tolerance verification (`WithinRegZTolerance`).
  - Early **Payoff Quote** with stub interest, per-diem rate, and prorated unamortized prepaid finance charge rebate.
- **Product B — CFPB Average Daily Balance (`ADB`) & CARD Act Revolving Credit (`CARD-CORP-77`)**:
  - Multi-bucket billing cycle simulation across Promotional (`0.00%`), Purchases (`19.99%`), and Cash Advance (`28.99%`) balances.
  - **12 CFR 1026.53 Payment Allocation**: minimum-due portion applied per disclosure order; **100% of excess payment above minimum due** allocated strictly from highest APR (`CASH_ADVANCE`) down to lowest APR (`PROMO`).
- **Product C — Structured Commercial Facilities**:
  - **Adjustable-Rate Mortgage (`ARM-5-1-002`)** with SOFR index path, margin, initial/periodic/lifetime caps, floor, and payment recasting at reset boundaries.
  - **Interest-Only Bridge Facility (`IO-BRIDGE-003`)** with zero-principal IO window followed by P&I recast.
  - **Commercial Real Estate Balloon (`BALLOON-CRE-004`)** amortized over 120 months with full balloon principal settlement at month 24.
- **Double-Entry Servicing Postings**: Atomic `PostLoanDisbursement`, `PostInterestAccrual`, and `PostLoanPaymentWaterfall` (`Fees -> Accrued Interest -> Principal -> Escrow/Overpayment`), persisted across restarts via `ledger.wal` in MVC mode.
- **NACHA ACH, ISO 20022 & SCRA / Usury Guardrails (`GET /desk/settlement`)**:
  - **94-Byte NACHA ACH (`EncodeNACHA` / `ParseNACHA`)**: `PPD` borrower debit collections and `CCD` corporate credit disbursements with ABA `[3,7,1]` mod-10 routing checks, `EntryHash` mod $10^{10}$, and `99` Return (`R01` Insufficient Funds) extraction.
  - **ISO 20022 XML & 3-Way Bank-to-Ledger Reconciliation (`GenerateISO20022Pain001`, `ParseISO20022Camt053`, `ReconcileSettlementRun`)**: Reconciles `camt.053.001.08` bank statements + NACHA `R01` returns against `CashInTransit` and `OperatingCash`, posting immutable reversals + NSF fees so `ClosingCashMatchesStatement == true`.
  - **SCRA (`50 U.S.C. § 3937`) & Usury Compliance (`ApplySCRAProtection`, `ValidateLoanRegulatoryCaps`)**: Enforces retroactive `6.00%` (`600 bps`) active-duty rate/fee ceiling with permanent excess interest forgiveness (`DeferredInterestMinor == 0`), payment-reducing recast, and state usury / CFPB anti-pyramiding late-fee guardrails.

### 2. Scientific Yield, Factor & Stress Modeling (`gaussquad`, `tensor`, `sim`)
- **Dimensional Unit Validation (`primitives/sim`)**: 7-base SI verification of horizon (`s`), hazard intensity (`Hz` = `s^-1`), and dimensionless LGD (`1`).
- **Yield Curve & Implied Z-Spread (`primitives/gaussquad`)**: Natural cubic spline Treasury spot curve interpolation (`Eval`, `Derivative`, `Integrate`) paired with safeguarded Dekkers-Brent root finding (`BrentRoot`) to solve implied risky Z-spreads to `1e-12`.
- **Factor Decomposition (`primitives/tensor`)**: Golub-Kahan Householder bidiagonalization + Wilkinson-shift QR **Singular Value Decomposition (`DecomposeSVD`)** extracting principal macro factor concentration.
- **Calibration & Stress Sweeps (`primitives/sim`)**: Box-constrained **Levenberg-Marquardt** hazard curve calibration (`CalibrateLevenbergMarquardt`) and deterministic **Latin Hypercube Sampling (`SweepLHS`)** under bounded worker concurrency (`RunParameterSweep` + `CompareScenarios` with SHA-256 `ModelRunManifest` provenance).

### 3. Single-Port Multiprotocol & CPU Execution Budget (`primitives/unified`, `primitives/view`)
- **Single Shared Host & Port (`127.0.0.1:0`)**:
  - **HTTP**: `GET /healthz`, `GET /desk/statements`, `GET /desk/loans`, `GET /desk/settlement`, `GET /desk/memo`, `GET /_view/manifest`, `POST /desk/risk/stress`, `POST /api/desk/risk/stress`
  - **WebSocket (`/ws`)**: `desk.health`, `desk.statements`
  - **Custom Line TCP (`credit-wire`, prefix `"DESK "`)**: `DESK HEALTH\n`, `DESK STATEMENTS\n`
  - **Custom Datagram UDP (`credit-udp`, prefix `"DUDP:"`)**: `DUDP:HEALTH`, `DUDP:SUMMARY` (guarded by `MaxAmplificationFactor: 16`)
- **Bounded CPU Execution Fairness (`unified.CPUExecutionBudget`)**: Heavy SVD + LHS stress workloads execute inside bounded worker/queue budgets, returning HTTP `429 Too Many Requests` (`Retry-After: 1`) on queue saturation and honoring cooperative `context.Context` cancellation while interactive `/healthz`, `/desk/statements`, WebSocket, TCP, and UDP probes remain low-latency.
- **Unified Blade Credit Memo (`resources/views/desk/memo.blade.html`)**: Renders `$account->holder?->name` null-safe chains, safe `@markdown` (`javascript:` URL neutralization), and lossless `$rawgo_type: "money"` & `"int64"` portable state JSON (`view.EncodePortableState` / `view.DecodePortableState`).

---

## Commands (Offline / Zero External Dependencies)

### Run Self-Contained CLI Demonstration (`--demo`)
```bash
cd examples/enterprise-credit-desk
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --demo
```

### Run Full Test Suite (Standalone Protocols, CPU Fairness, Bit-Exact MVC Parity & Demo)
```bash
cd examples/enterprise-credit-desk
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```

### Run Live HTTP / Multiprotocol Server
```bash
# Opinionated MVC mode (default on 127.0.0.1:8096)
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --mode mvc --addr 127.0.0.1:8096

# Standalone single-port HTTP + WS + Custom TCP + Custom UDP mode
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run . --mode standalone --addr 127.0.0.1:8096
```
