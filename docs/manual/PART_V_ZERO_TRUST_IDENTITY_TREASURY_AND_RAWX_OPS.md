# Part V — Zero-Trust Identity (`GNAP` & Post-Quantum Hybrid), Confidential ZK Solvency, Basel III Treasury & Resilient Cloud Operations

[← Part IV: SQLite, Raft `v0.3.0` & Wasm/WASI](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part VI — Philosophical, Quant & SciComp Frontiers →](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)

High-assurance financial, healthcare, sovereign cloud, and defense workloads require sender-constrained and post-quantum-ready identity, zero-knowledge reserve proofs, exact minor-unit double-entry accounting with Basel III regulatory capital, tail-tolerant multiprotocol isolation, and fenced rolling upgrades. Part V details how RawGo delivers these capabilities natively in `primitives/auth` (`v0.11.0`), `primitives/zkp` (`v0.2.0`), `primitives/ledger` (`v0.9.0`), `primitives/unified` (`v0.11.0`), and `primitives/deploy` (`v0.6.0`).

---

## 5.1 Zero-Trust FAPI 2.0, RFC 9635 `GNAP`, FIPS 203 PQ-Hybrid & Verifiable Identity (`primitives/auth` `v0.11.0` & `@rawgo/frontend` `v1.10.0`)

`github.com/ericsonweah/rawgo/primitives/auth` (`v0.11.0`) and `@rawgo/frontend` (`v1.10.0`, `37` package entrypoints, `30` `#imports` aliases) implement modern zero-trust authentication, RFC 9635 Grant Negotiation and Authorization Protocol (`GNAP`), NIST FIPS 203 `X25519MLKEM768` post-quantum hybrid cryptography, FAPI 2.0 OAuth2/OIDC, OpenID4VCI/VP, CAEP 1.0, and ISO 18013-5 mobile credentials with zero third-party packages:

| Standard / Specification | Server (`primitives/auth` `v0.11.0`) & Browser (`@rawgo/frontend@1.10.0`) Capabilities | Quiescent Benchmark Median |
| :--- | :--- | :--- |
| **RFC 9635 `GNAP` (`v0.11.0`)** | `GNAPServer` (`/gnap/tx`, `/gnap/continue/{id}`, `/gnap/token/rotate`, `/gnap/token/revoke`, `/gnap/introspect`), structured `AccessRight` arrays, interactive redirect/`user_code` SHA-256 `interact_ref` binding (`ComputeGNAPInteractHash`/`VerifyGNAPInteractHash`), single-use continuation rotation (grant-wide replay revocation), key-bound `httpsig` & `jwsd` (`gnap_pqhybrid.js`: `21,813 B` raw / **`5,047 B` `gzip -9`**). | `269.6 µs/op` (`GNAPInteractiveGrantAndRotate`, `36,757 B/op`, `329 allocs`) |
| **NIST FIPS 203 `X25519MLKEM768` PQ-Hybrid (`v0.11.0`)** | Go 1.27 stdlib `crypto/mlkem` (`ML-KEM-768`) + `crypto/ecdh` (`X25519`) + `crypto/hkdf` (`SHA-256`) + `AES-256-GCM` (`GenerateX25519MLKEM768KeyPair`, `SealHybridPQEnvelope`, `OpenHybridPQEnvelope`, `IssuePQHybridConfidentialToken`, `VerifyPQHybridConfidentialToken`, `pqh1.*` compact wire format). | `310.3 µs/op` (`SealOpen`, `66 allocs`); `444.9 µs/op` (`ConfidentialToken`) |
| **OpenID4VCI 1.0, RFC 8693 & OpenID SSF/CAEP 1.0 (`v0.10.0`)** | `CreateCredentialOffer` (`pre-authorized_code` + `tx_code`), `/oauth/vci/{nonce,credential,batch_credential,deferred_credential}` (`dc+sd-jwt` & `mso_mdoc`), RFC 8693 `ExchangeToken` (`may_act` + nested `act`), `CAEPStreamHub` `secevent+jwt` (`/oauth/ssf/{streams,poll,push}` + `CAEPMiddleware`, `openid4vci_tokenexchange_caep.js`). | `224.4 µs/op` (`VCI`); `47.2 µs/op` (`RFC8693`); `80.7 µs/op` (`CAEP`) |
| **ISO/IEC 18013-5 `mso_mdoc`, `statuslist+jwt` & RFC 9470 (`v0.9.0`)** | CBOR Tag `24` `IssuerSignedItem` digests, ES256 `COSE_Sign1` `MSO`, `OpenID4VPHandover` `SessionTranscript`, 1/2-bit zlib `statuslist+jwt`, and RFC 9470 `StepUpAuthMiddleware` (`mdoc_statuslist_stepup.js`). | **`27.40 ns/op`, `0 B/op`, `0 allocs`** (100k status lookup) |
| **OpenID4VP 1.0 (`DCQL`), `SD-JWT` & RFC 9421 HTTP Signatures** | `dc+sd-jwt` + `kb+jwt`, encrypted `direct_post.jwt` `DCQLQuery`, and RFC 9421 + RFC 9530 `Content-Digest` (`ecdsa-p256-sha256`, `ed25519`). | `446.9 µs/op` (`OpenID4VP`); `126.7 µs/op` (`RFC9421`) |
| **FAPI 2.0 `DPoP`, `mTLS`, `PAR`, `JWS-in-JWE` `JAR`, `RAR`, `CIBA` & Passkeys** | Hardware-attested Passkeys + CTAP2 `prf`, `cnf.jkt` (`dpop.js`), `cnf.x5t#S256` (`mTLS`), `ECDH-ES+A256KW` `JAR`, `RequireRARMatch`, and `CIBA` (`ciba.js`, `rar_jar.js`, `jwe_sdjwt_passkey.js`). | `83.98 µs/op` (`DPoP`); `245.9 µs/op` (`Attestation`) |

```go
// Server-side Go 1.27 stdlib NIST FIPS 203 X25519MLKEM768 Confidential GNAP Token + GNAPServer
pqPub, pqPriv, err := auth.GenerateX25519MLKEM768KeyPair()
if err != nil {
	return err
}
confidentialTok, err := auth.IssuePQHybridConfidentialToken(auth.PQHybridTokenIssueOptions{
	Issuer:       "https://id.acme.example",
	Subject:      "dealer-ny-01",
	Audience:     "https://treasury.acme.example/api",
	Access:       []auth.AccessRight{{Type: "fx-pvp", Actions: []string{"execute"}, Locations: []string{"https://treasury.acme.example/api/pvp"}}},
	ClientKeyJKT: clientJKT,
	Signer:       issuerEd25519Priv,
	RecipientPub: pqPub,
})
verified, err := auth.VerifyPQHybridConfidentialToken(confidentialTok, auth.PQHybridTokenVerifyOptions{
	ExpectedIssuer:   "https://id.acme.example",
	ExpectedAudience: "https://treasury.acme.example/api",
	VerifyKey:        issuerEd25519Pub,
	RecipientPriv:    pqPriv,
})
_ = verified
```

```js
// Zero-dependency Browser ESM (@rawgo/frontend@1.10.0 ./auth/gnap): key-bound jwsd grant + resource call
import {
  generateGNAPClientKeyPair,
  requestGNAPGrant,
  verifyGNAPInteractCallback,
  continueGNAPGrant,
  fetchWithGNAPBoundToken,
} from '/_frontend/auth/gnap_pqhybrid.js';

const clientKey = await generateGNAPClientKeyPair();
const tx = await requestGNAPGrant({
  txEndpoint: '/gnap/tx',
  clientKey,
  access: [{ type: 'fx-pvp', actions: ['execute'] }],
  interactRedirectURI: window.location.origin + '/gnap/callback',
});
await verifyGNAPInteractCallback({
  callbackHash: callbackParams.get('hash'),
  clientNonce: tx.clientNonce,
  asNonce: tx.response.interact.finish,
  interactRef: callbackParams.get('interact_ref'),
  grantEndpointURI: window.location.origin + '/gnap/tx',
});
const granted = await continueGNAPGrant({
  continueURI: tx.response.continue.uri,
  continueToken: tx.response.continue.access_token.value,
  interactRef: callbackParams.get('interact_ref'),
  clientKey,
});
const res = await fetchWithGNAPBoundToken('/api/treasury/pvp', {
  method: 'POST',
  accessToken: granted.access_token.value,
  clientKey,
  body: JSON.stringify({ pair: 'EUR/USD', notional_minor: 500000000 }),
});
```

> [!NOTE]
> **Post-Quantum Browser vs. Server Scope Disclosure**: Server-side Go (`primitives/auth` `v0.11.0`) executes full NIST FIPS 203 `ML-KEM-768` + `X25519` hybrid encapsulation and decapsulation natively via Go 1.27's `crypto/mlkem` and `crypto/ecdh`. In the browser, `frontend/auth/gnap_pqhybrid.js` (`0` npm dependencies) inspects `pqh1.*` PQ-hybrid envelope metadata, executes full WebCrypto key-bound GNAP `httpsig`/`jwsd` signing and classical ECDH + `HKDF-SHA-256` (`ss_mlkem || ss_classic || ek_classic || pk_classic || sha256(ek_mlkem)`) + `AES-256-GCM` sealing, and exposes pluggable `kemEncapsulate`/`kemDecapsulate` hooks while delegating FIPS 203 `ML-KEM-768` lattice operations to the Go backend until browsers ship native WebCrypto `ML-KEM`.

---

## 5.2 Zero-Knowledge `LFKN`/`GKR` Proofs & Confidential Solvency (`primitives/zkp` `v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/zkp` (`v0.2.0`, inspectable via `rawgo zkp-inspect --self-test`) enables custodians, exchanges, and clearing desks to prove reserve solvency and circuit evaluations **without trusted-setup ceremonies or revealing individual balances** (`BenchmarkGKRLayeredAndConfidentialSolvency-16`: `165,736,304 ns/op`, `17,744,011 B/op`, `265,527 allocs/op`):

1. **Multilinear `LFKN` Sumcheck & Zero-Trusted-Setup `GKR` (`ProveGKR` / `VerifyGKR`)**:
   - Evaluates multilinear extensions (`EvalMultilinear`) and non-interactive Fiat–Shamir Lund–Fortnow–Karloff–Nisan sumcheck (`ProveSumcheck`, `VerifySumcheck`) over the 127-bit Mersenne prime field $\mathbb{F}_{2^{127}-1}$.
   - Reduces layered arithmetic circuit outputs (`LayeredCircuit`) layer-by-layer through multilinear wiring predicates $\widetilde{\text{add}}_i, \widetilde{\text{mul}}_i$ down to public inputs in $O(S)$ prover work.
2. **NIST P-256 Pedersen Commitments, $\Sigma$-OR Bit-Range Proofs & Confidential Proof-of-Solvency**:
   - Derives a verifiably independent nothing-up-my-sleeve generator $H \in E(\mathbb{F}_p)$ via SHA-256 hash-to-curve (`VerifyGeneratorsIndependent`), builds homomorphic commitments $C = vG + rH$ (`PedersenCommit`), and proves non-negativity $v \in [0, 2^n)$ via Cramer–Damgård–Schoenmakers $\Sigma$-protocol bit-OR range proofs (`ProveRange`, `VerifyRange`).
   - `ProveConfidentialSolvency` and `VerifyConfidentialSolvency` prove in zero knowledge over exact `int64` minor units that $\sum_i \text{Asset}_i - \sum_j \text{Liability}_j \ge \text{MinBufferMinor} \ge 0$, while `VerifyCustomerLiabilityInclusion` lets each customer verify their committed liability leaf inside the published SHA-256 Merkle root.

> [!NOTE]
> **Cryptographic Scope Disclosure**: `primitives/zkp` (`v0.2.0`) uses transparent Fiat–Shamir `GKR` over $\mathbb{F}_{2^{127}-1}$ and Cramer–Damgård–Schoenmakers $\Sigma$-OR bit-range proofs over stdlib NIST P-256 (`crypto/elliptic`) with **zero trusted setup and zero bilinear pairings**—targeting auditable solvency and moderate arithmetic circuits rather than pairing-based `BN254`/`BLS12-381` `Groth16`/`PLONK` SNARKs.

---

## 5.3 Regulated Multi-Currency Treasury & Basel III Capital (`primitives/ledger` `v0.9.0`)

`github.com/ericsonweah/rawgo/primitives/ledger` (`v0.9.0`) implements an immutable, exact `int64` minor-unit double-entry general ledger ($\sum \text{Debits} \equiv \sum \text{Credits}$ per currency) spanning Basel III market/counterparty risk capital, G10 FX PvP, derivatives margining, and correspondent ISO 20022 clearing:

1. **Basel III `MAR21` `FRTB-SBM` Market-Risk Capital Engine (`v0.9.0` — `319,415 ns/op`, `170,987 B/op`, `4,140 allocs/op`)**:
   - `ComputeFRTBSBMCapital` and `FXTreasuryDesk.EvaluateDeskFRTBCapital` aggregate `FX`, `GIRR` (`0.25Y`..`30Y` tenors), and `CSR` (`MAR21.51` buckets `1..16`) **Delta**, **Vega**, and nonlinear **Curvature** ($\text{CVR}_k = -\min(\text{CVR}_k^+, \text{CVR}_k^-)$) over deterministic 30-digit `math/big` fixed-point arithmetic.
   - Evaluates all three `MAR21.6` supervisory correlation scenarios—**Low** ($\max(2\rho-1, 0.75\rho)$), **Medium** ($\rho$), and **High** ($\min(1.25\rho, 1)$)—binding `TotalCapitalMinor = max(K_low, K_med, K_high)` via conservative ceiling rounding to `int64` minor units + `12.5x` `TotalRWAMinor`.
2. **Stateful ISO 20022 `pacs.004.001.09` Payment Return & Fee Compensation Lifecycle (`v0.9.0` — `216,906 ns/op`, `77,815 B/op`, `1,090 allocs/op`)**:
   - `FXTreasuryDesk.ExecutePaymentReturnPacs004` links to settled `pacs.009` correspondent wires, PvP legs, or open `camt.056` recalls (`FOCR`), enforces `ReturnID` idempotency, prevents over-returning across `pacs.004` and `camt.029`, posts atomic `int64` double-entry reversal and `ChrgsInf` compensation journals, and emits validated `pacs.004.001.09` XML.
3. **Basel III `CRE52` `SA-CCR`, `MAR50` `BA-CVA` & `camt.052` Intraday Liquidity Sweeps (`v0.8.0`)**:
   - `ComputeSACCRNettingSet` & `ComputeBACVACapital` (`156.6 µs/op`) pull live CSA VM + UMR SIMM `NICA` to compute counterparty `EAD` and CVA capital; `ExecuteIntradayLiquiditySweep` (`350.9 µs/op`) sweeps Nostro target bands against central-bank/intraday-repo facilities with `pacs.009` + `camt.052.001.08` XML.
4. **CLS Atomic FX PvP (`pacs.009`), Multilateral Netting, ISDA/CSA VM (`colr.003`/`004`), UMR SIMM IM, `camt.056`/`029` Recalls, NACHA ACH, FedNow/RTP, BCBS 248 & SCRA `6.00%`**:
   - Zero-Herstatt-exposure atomic PvP (`193.7 µs/op`), 6-bank multilateral compression (`65.4 µs/op`), bankruptcy-remote segregated UMR SIMM (`166.6 µs/op`, `RehypothecationProhibited: true`, `VMOffsetAppliedMinor == 0`), `camt.053`/`054` 3-way reconciliation, and `50 U.S.C. § 3937` active-duty `6.00%` retroactive interest forgiveness.

```go
// Exact 30-Digit math/big Basel III MAR21 FRTB-SBM Capital + ISO 20022 pacs.004.001.09 Return
frtbRes, err := desk.EvaluateDeskFRTBCapital("DESK-G10-FX", "USD", additionalGIRRAndCSRSensitivities)
if err != nil {
	return err
}
// frtbRes.TotalCapitalMinor = max(Low, Medium, High) ceiling-rounded to exact USD cents!

retRes, err := desk.ExecutePaymentReturnPacs004(ledger.CorrespondentPacs004ReturnRequest{
	ReturnID:             "RTR-2026-11-15-01",
	OriginalUETR:         settledWire.UETR,
	ReturnedAmountMinor:  settledWire.AmountMinor,
	CompensationFeeMinor: 2500, // $25.00 correspondent return fee
	ReasonCode:           "AC04",
})
_, _ = frtbRes, retRes
```

---

## 5.4 Multiprotocol `primitives/unified` (`v0.11.0`): Tail-Tolerant Hedging, Fair Queuing & Hitless Handoff

`github.com/ericsonweah/rawgo/primitives/unified` (`v0.11.0`) multiplexes **HTTP/1.1, HTTP/2, WebSocket, custom framed TCP (`0 B/op`, `0 allocs/op` at `19.8 µs/op`), and UDP** on one `host:port` while protecting both inbound and outbound tail latency:

1. **Tail-Tolerant Outbound Hedging & Concurrency-Aware `AdaptiveCircuitBreaker` (`v0.11.0`)**:
   - `HedgedExecutor[T]` (`2,246 ns/op`, `616 B/op`, `9 allocs/op`) and `HedgedRoundTripper` (`3,534 ns/op`, `1,568 B/op`, `17 allocs/op`) track rolling P95 latency (`RollingLatencyTracker`), hedge **only** idempotent methods or requests carrying `Idempotency-Key` / `X-Idempotency-Key`, cap secondary traffic via a lock-free **`10%` `HedgeBudgetBucket`** to prevent retry storms, and cancel/drain losing responses immediately with zero goroutine or FD leaks.
   - `AdaptiveCircuitBreaker` (`380.7 ns/op`, `48 B/op`, `2 allocs/op` on `Allow`) manages `Closed -> Open -> HalfOpen` single-flight probes without penalizing local hedge cancellations, composed with `DeadlineBudgetController` via `NewResilientOutboundTransport`.
2. **Virtual-Finish-Time `TenantFairQueueScheduler` & `DeadlineBudgetController` (`v0.10.0`)**:
   - Isolates quiet tenants from noisy-neighbor floods (`120.1 ns/op` uncontended, `0` background goroutines) and sheds inbound requests whose remaining `X-RawGo-Timeout-Ms` / `Grpc-Timeout` budget is `< MinRemainingBudget` with pre-execution `504` (`783.3 ns/op`).
3. **Lock-Free `DrainController` (`46.61 ns/op`, `0 allocs`), `SCM_RIGHTS` Hitless Handoff (`169.0 µs/op`), `AdaptiveConcurrencyLimiter` (`Vegas`/`Gradient2`) & `cgroup v2` `SubprocessExecutionPool`**:
   - Transfers live TCP/UDP sockets across binary generations with zero dropped packets and preemptively supervises child worker pools (`-pgid`, `0700` `TMPDIR`, `RLimit`s, Linux `cgroup v2` + `cgroup.kill`).

---

## 5.5 Multi-Region Placement, Fencing Leases & Fleet Rollouts (`primitives/deploy` `v0.6.0`)

`github.com/ericsonweah/rawgo/primitives/deploy` (`v0.6.0`) coordinates multi-region topology safety, split-brain fencing, and quorum-safe upgrades:

- **Multi-Region Failure-Domain Anti-Affinity Placement (`v0.6.0`, `12.45 µs/op`)**: `PlanFailureDomainPlacement` and minimal-move `RebalanceFailureDomainPlacement` spread replicas across `Region > Zone > Rack > Node` to certify `QuorumSafeUnderRegionLoss` and `QuorumSafeUnderZoneLoss`.
- **Monotonic Ed25519 Epoch Fencing-Token Leases (`v0.6.0`, `78.16 µs/op`)**: `FencingLeaseCoordinator` and `FencedResourceGuard` advance monotonic epoch high-water marks so superseded zombie coordinators fail closed with `ErrStaleFencingToken` even before wall-clock TTL expiry (`QuorumRolloutCoordinator.WithFencingLease`).
- **`QuorumRolloutCoordinator` (`163.5 µs/op`), `DynamicCertRotator` (`0.72 ns/op`, `0 allocs`) & Signed Ops Bundles (`rawgo deploy-bundle`)**: Executes multi-shard canary waves with deterministic fleet-wide rollback on any single-shard SLO breach, zero-downtime TLS 1.3 / mTLS rotation, and Ed25519-signed `systemd` / `launchd` production bundles.
