# Part V — Zero-Trust Identity (`SCIM 2.0`, `SSF/RISC`, `GNAP` & PQ-Hybrid), Threshold Custody (`FROST` × `SPDZ` × `BFV` × `IPA` / ZK), Basel III `FRTB` Pillar-1 Treasury & QUIC / RawX Ops

[← Part IV: SQLite `v0.13.0`, CDC, Raft `v0.3.0` & Wasm/WASI](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part VI — Philosophical, Quant & SciComp Frontiers →](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)

High-assurance financial, healthcare, sovereign cloud, and defense workloads require standards-compliant enterprise provisioning and continuous risk signaling, sender-constrained and post-quantum-ready identity, threshold custody and confidential multiparty/homomorphic risk computation, zero-knowledge reserve proofs, exact minor-unit double-entry accounting with unified Basel III Pillar-1 regulatory capital, 0-RTT/migrating QUIC + tail-tolerant multiprotocol isolation, and fenced rolling upgrades. Part V details how RawGo delivers these capabilities natively in `primitives/auth` (`v0.12.0`), `primitives/dkg` (`v0.2.0`), `primitives/mpc` (`v0.2.0`), `primitives/fhe` (`v0.2.0`), `primitives/ipa` (`v0.2.0`), `primitives/zkp` (`v0.2.0`), `primitives/ledger` (`v0.10.0`), `primitives/quic` (`v0.3.0`), `primitives/unified` (`v0.11.0`), and `primitives/deploy` (`v0.6.0`).

---

## 5.1 Zero-Trust `SCIM 2.0`, `SSF`/`RISC`, RFC 9635 `GNAP`, FIPS 203 PQ-Hybrid & Verifiable Identity (`primitives/auth` `v0.12.0` & `@rawgo/frontend` `v1.11.0`)

`github.com/ericsonweah/rawgo/primitives/auth` (`v0.12.0`) and `@rawgo/frontend` (`v1.11.0`, `42` package entrypoints, `31` `#imports` aliases) implement RFC 7643/7644 `SCIM 2.0` provisioning, OpenID Shared Signals Framework (`SSF` / `RISC` RFC 8417/8935/8936), RFC 9635 Grant Negotiation and Authorization Protocol (`GNAP`), NIST FIPS 203 `X25519MLKEM768` post-quantum hybrid cryptography, FAPI 2.0 OAuth2/OIDC, OpenID4VCI/VP, CAEP 1.0, and ISO 18013-5 mobile credentials with zero third-party packages:

| Standard / Specification | Server (`primitives/auth` `v0.12.0`) & Browser (`@rawgo/frontend@1.11.0`) Capabilities | Quiescent Benchmark Median |
| :--- | :--- | :--- |
| **RFC 7643/7644 `SCIM 2.0` & OpenID `SSF`/`RISC` (`v0.12.0`)** | `SCIMServer` (`/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups,Bulk}`, recursive-descent `ParseSCIMFilter`/`EvaluateSCIMFilter` with `valuePath` `emails[type eq "work"]`, `ApplySCIMPatchOp` `add`/`replace`/`remove`, weak `ETag` `W/"..."` + `If-Match` `412`), `SSFStreamServer` (RFC 8417 `secevent+jwt` Push RFC 8935 & Poll RFC 8936, auto-emitting `account-disabled`/`session-revoked`/`account-purged` SETs on SCIM deactivation/delete), and `scim_ssf.js` (`38,455 B` raw / **`8,690 B` `gzip -9`**: `SCIMDirectoryClient`, `SCIMFilterBuilder`, `SCIMPatchBuilder`, `SSFReceiverClient`). | **`21.6 µs/op`** (`SCIMFilterAndPatchOp`, `7,451 B/op`, `132 allocs`); **`259.6 µs/op`** (`SSFSETSignVerifyAndPoll`) |
| **RFC 9635 `GNAP` (`v0.11.0`)** | `GNAPServer` (`/gnap/tx`, `/gnap/continue/{id}`, `/gnap/token/rotate`, `/gnap/token/revoke`, `/gnap/introspect`), structured `AccessRight` arrays, interactive redirect/`user_code` SHA-256 `interact_ref` binding (`ComputeGNAPInteractHash`/`VerifyGNAPInteractHash`), single-use continuation rotation (grant-wide replay revocation), key-bound `httpsig` & `jwsd` (`gnap_pqhybrid.js`: `21,813 B` raw / **`5,047 B` `gzip -9`**). | `269.6 µs/op` (`GNAPInteractiveGrantAndRotate`, `36,757 B/op`, `329 allocs`) |
| **NIST FIPS 203 `X25519MLKEM768` PQ-Hybrid (`v0.11.0`)** | Go 1.27 stdlib `crypto/mlkem` (`ML-KEM-768`) + `crypto/ecdh` (`X25519`) + `crypto/hkdf` (`SHA-256`) + `AES-256-GCM` (`GenerateX25519MLKEM768KeyPair`, `SealHybridPQEnvelope`, `OpenHybridPQEnvelope`, `IssuePQHybridConfidentialToken`, `VerifyPQHybridConfidentialToken`, `pqh1.*` compact wire format). | `310.3 µs/op` (`SealOpen`, `66 allocs`); `444.9 µs/op` (`ConfidentialToken`) |
| **OpenID4VCI 1.0, RFC 8693 & OpenID CAEP 1.0 (`v0.10.0`)** | `CreateCredentialOffer` (`pre-authorized_code` + `tx_code`), `/oauth/vci/{nonce,credential,batch_credential,deferred_credential}` (`dc+sd-jwt` & `mso_mdoc`), RFC 8693 `ExchangeToken` (`may_act` + nested `act`), `CAEPStreamHub` `secevent+jwt` (`/oauth/ssf/{streams,poll,push}` + `CAEPMiddleware`, `openid4vci_tokenexchange_caep.js`). | `224.4 µs/op` (`VCI`); `47.2 µs/op` (`RFC8693`); `80.7 µs/op` (`CAEP`) |
| **ISO/IEC 18013-5 `mso_mdoc`, `statuslist+jwt` & RFC 9470 (`v0.9.0`)** | CBOR Tag `24` `IssuerSignedItem` digests, ES256 `COSE_Sign1` `MSO`, `OpenID4VPHandover` `SessionTranscript`, 1/2-bit zlib `statuslist+jwt`, and RFC 9470 `StepUpAuthMiddleware` (`mdoc_statuslist_stepup.js`). | **`27.40 ns/op`, `0 B/op`, `0 allocs`** (100k status lookup) |
| **OpenID4VP 1.0 (`DCQL`), `SD-JWT` & RFC 9421 HTTP Signatures** | `dc+sd-jwt` + `kb+jwt`, encrypted `direct_post.jwt` `DCQLQuery`, and RFC 9421 + RFC 9530 `Content-Digest` (`ecdsa-p256-sha256`, `ed25519`). | `446.9 µs/op` (`OpenID4VP`); `126.7 µs/op` (`RFC9421`) |
| **FAPI 2.0 `DPoP`, `mTLS`, `PAR`, `JWS-in-JWE` `JAR`, `RAR`, `CIBA` & Passkeys** | Hardware-attested Passkeys + CTAP2 `prf`, `cnf.jkt` (`dpop.js`), `cnf.x5t#S256` (`mTLS`), `ECDH-ES+A256KW` `JAR`, `RequireRARMatch`, and `CIBA` (`ciba.js`, `rar_jar.js`, `jwe_sdjwt_passkey.js`). | `83.98 µs/op` (`DPoP`); `245.9 µs/op` (`Attestation`) |

```go
// Server-side SCIM 2.0 + SSF/RISC Auto-Bridge + FIPS 203 X25519MLKEM768 Confidential GNAP Token
ssfSrv, _ := auth.NewSSFStreamServer(auth.SSFServerConfig{Issuer: "https://id.acme.example", Signer: ssfECDSAPriv})
scimSrv := auth.NewSCIMServer(auth.SCIMServerConfig{
	BaseURL:   "https://id.acme.example/scim/v2",
	SSFBridge: ssfSrv, // Deactivating/deleting a SCIM User auto-emits RISC account-disabled + CAEP session-revoked SETs!
})
_ = scimSrv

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
// Zero-dependency Browser ESM (@rawgo/frontend@1.11.0 ./auth/scim & ./auth/gnap):
import { SCIMDirectoryClient, SCIMFilterBuilder, SCIMPatchBuilder, SSFReceiverClient } from '/_frontend/auth/scim_ssf.js';
import { generateGNAPClientKeyPair, requestGNAPGrant } from '/_frontend/auth/gnap_pqhybrid.js';

const scim = new SCIMDirectoryClient({ baseUrl: '/scim/v2', bearerToken: adminToken });
const filter = new SCIMFilterBuilder().eq('active', true).and().valuePath('emails', (f) => f.eq('type', 'work')).build();
const page = await scim.listUsers({ filter, count: 25 });

// Optimistic concurrency: weak ETag If-Match guards against lost updates (412 Precondition Failed)
const patch = new SCIMPatchBuilder().replace('active', false).build();
await scim.patchUser(page.Resources[0].id, patch, { ifMatch: page.Resources[0].meta.version });

const ssf = new SSFReceiverClient({ pollEndpoint: '/ssf/poll', verifyKey: issuerPublicJWK, expectedIssuer: 'https://id.acme.example' });
const events = await ssf.poll({ maxEvents: 10, ack: [] });
const clientKey = await generateGNAPClientKeyPair();
const tx = await requestGNAPGrant({ txEndpoint: '/gnap/tx', clientKey, access: [{ type: 'fx-pvp', actions: ['execute'] }] });
void events; void tx;
```

> [!NOTE]
> **Post-Quantum Browser vs. Server Scope Disclosure**: Server-side Go (`primitives/auth` `v0.12.0`) executes full NIST FIPS 203 `ML-KEM-768` + `X25519` hybrid encapsulation and decapsulation natively via Go 1.27's `crypto/mlkem` and `crypto/ecdh`. In the browser, `frontend/auth/gnap_pqhybrid.js` (`0` npm dependencies) inspects `pqh1.*` PQ-hybrid envelope metadata, executes full WebCrypto key-bound GNAP `httpsig`/`jwsd` signing and classical ECDH + `HKDF-SHA-256` + `AES-256-GCM` sealing, and exposes pluggable `kemEncapsulate`/`kemDecapsulate` hooks while delegating FIPS 203 `ML-KEM-768` lattice operations to the Go backend until browsers ship native WebCrypto `ML-KEM`.

---

## 5.2 Threshold Custody, Multiparty Compute, Homomorphic Risk, Halo IPA & Confidential ZK Solvency (`dkg`, `mpc`, `fhe`, `ipa`, `zkp` `v0.2.0`)

RawGo `mvc/v1.6.0` unites five zero-trusted-setup cryptographic primitives for institutional custody, cross-bank dark-pool netting, encrypted analytics, polynomial commitment accumulation, and proof-of-solvency (inspectable via `rawgo frost-mpc-inspect --self-test` and `rawgo zkp-inspect --self-test`):

1. **RFC 9591 2-Round `(t, n)` `FROST` Threshold Schnorr (`primitives/dkg` `v0.2.0`)**:
   - Distributed Pedersen+Feldman KeyGen with rogue-key `FROSTSchnorrPoK` (`RunFROSTKeyGen`: `16.81 ms/op` for 3-of-5 over NIST P-256), 2-round threshold signing (`FROSTRound1Commit`, `FROSTRound2SignShare`, `FROSTAggregate`: `1.57 ms/op`, `FROSTVerify`: `82.5 µs/op`) with per-signer verification shares $Y_i = [s_i]G$ isolating malicious signers via `*FROSTAbortError`, and zero-sum proactive share refresh (`FROSTRefreshShares`: `10.38 ms/op`) rotating shares while preserving the group public key $Y$ invariant.
2. **Maliciously-Secure `SPDZ` & Commutative `ECDH-PSI` (`primitives/mpc` `v0.2.0`)**:
   - Active-security `SPDZEngine` over $\mathbb{F}_{2^{127}-1}$ (`SPDZMultiply` + two-phase SHA-256 Commit-then-Open `SPDZMACCheck`: **`9.17 µs/op`**, `2,560 B/op`, `35 allocs` across 4 parties), confidential cross-institution netting and Herfindahl–Hirschman concentration (`ComputeConfidentialNetExposureSPDZ`: `218.0 µs/op`), and commutative P-256 `RunECDHPrivateSetIntersection` (`12.93 ms/op` on $32 \times 32$ sets).
3. **Ring-LWE `BFV` Homomorphic Encryption (`primitives/fhe` `v0.2.0`)**:
   - Power-of-two cyclotomic Ring-LWE over $\mathbb{Z}_q[X]/(X^N+1)$ ($N=256/512$) with $O(N \log N)$ negacyclic Cooley–Tukey/Gentleman–Sande `NTTForward`/`NTTInverse` (`52.5 µs/op`, `1 alloc`), CRT SIMD batching (`EncodeSIMD`/`DecodeSIMD`, `344.5 µs/op` encrypt), 192-bit 3-prime Garner CRT exact-rounded multiplication + gadget relinearization (`BFVMulRelin`: `2.30 ms/op`), and Galois automorphisms $X \mapsto X^{5^k}$ (`BFVRotateSlots`, `BFVEncryptedInnerProduct`: `7.22 ms/op`).
4. **Halo Polynomial Commitment Folding & Accumulation (`primitives/ipa` `v0.2.0`)**:
   - Zero-trusted-setup Inner-Product Argument folding over P-256 (`ProveOpeningWithSuccinctChallengePoly`: `1.26 ms/op`, $O(\log d)$ `SuccinctChallengePoly.EvalSuccinct`, `FoldIPA`, `AccumulateIPAInstances`, `VerifyAccumulatedIPA`) deferring $m$ linear-time $O(d)$ verifiers into a single $O(d)$ multi-scalar multiplication (**`3.25 ms/op` vs. `5.28 ms/op` separate** on 8 $d=32$ openings — **`1.63x` faster** and **`1.58x` less RAM**).
5. **Multilinear `LFKN`/`GKR` & Confidential Proof-of-Solvency (`primitives/zkp` `v0.2.0`)**:
   - Fiat–Shamir `ProveGKR`/`VerifyGKR` over $\mathbb{F}_{2^{127}-1}$ plus NIST P-256 Pedersen commitments and Cramer–Damgård–Schoenmakers $\Sigma$-OR bit-range `ProveConfidentialSolvency`/`VerifyConfidentialSolvency` (`165.7 ms/op`), proving $\sum \text{Assets} - \sum \text{Liabilities} \ge \text{MinBufferMinor} \ge 0$ with SHA-256 Merkle customer inclusion (`VerifyCustomerLiabilityInclusion`).

> [!NOTE]
> **Cryptographic Scope Disclosure**: `dkg`, `mpc`, `fhe`, `ipa`, and `zkp` (`v0.2.0`) operate purely over Go stdlib NIST P-256 (`crypto/elliptic`), $\mathbb{F}_{2^{127}-1}$, and leveled Ring-LWE `BFV` ($N \in \{256, 512\}$) with **zero trusted setup and zero bilinear pairings**. `mpc` SPDZ takes offline Beaver triples via `BeaverTripleSource` (deterministic dealer for single-process simulation; external OT/FHE triple generator required for distributed active security), and `fhe` targets bounded-depth SIMD inner products without unbounded TFHE/CKKS bootstrapping.

---

## 5.3 Regulated Multi-Currency Treasury & Unified Basel III `FRTB` Pillar-1 Capital (`primitives/ledger` `v0.10.0`)

`github.com/ericsonweah/rawgo/primitives/ledger` (`v0.10.0`) implements an immutable, exact `int64` minor-unit double-entry general ledger ($\sum \text{Debits} \equiv \sum \text{Credits}$ per currency) spanning full Basel III Standardized Approach market/counterparty risk capital, G10 FX PvP, derivatives margining, intraday liquidity ladders, and correspondent ISO 20022 clearing:

1. **Basel III `MAR22` `FRTB-DRC`, `MAR23` `FRTB-RRAO`, Unified Pillar-1 Capital (`SBM + DRC + RRAO`), `camt.054.001.08` & BCBS 248 Intraday Ladder (`v0.10.0`)**:
   - `ComputeFRTBDefaultRiskCharge` (`MAR22` seniority-hierarchy intra-obligor netting across `EQUITY < SUBORDINATED < SENIOR < COVERED` + bucketed $WtS = \sum JTD_{\text{long}} / (\sum JTD_{\text{long}} + \sum |JTD_{\text{short}}|)$ across `CORPORATES`, `SOVEREIGNS`, and `LOCAL_GOVS`) and `ComputeFRTBResidualRiskAddOn` (`MAR23` `1.0%` exotic / `0.1%` other residual notional) (`63.8 µs/op`, `31,778 B/op`, `1,139 allocs`).
   - `ComputeFRTBPillar1Capital` and `FXTreasuryDesk.EvaluateDeskFRTBPillar1Capital` (`144.5 µs/op`, `69,945 B/op`, `1,851 allocs`, inspectable via `rawgo frtb:inspect`) combine `MAR21` `SBM` + `MAR22` `DRC` + `MAR23` `RRAO` into exact `int64` minor-unit regulatory capital and `12.5x` `TotalRWAMinor`.
   - `MarshalCamt054V08XML` / `ParseCamt054V08XML` (`camt.054.001.08` intraday debit/credit notifications) feed `ComputeBCBS248IntradayLadder` (`08:00`..`17:00` hourly buckets, max/min cumulative net positions, peak liquidity usage, time-specific CLS/central-bank obligations, and Nostro reconciliation: `214.7 µs/op`).
2. **Basel III `MAR21` `FRTB-SBM` Sensitivity Engine (`v0.9.0` — `319.4 µs/op`) & Stateful `pacs.004.001.09` Payment Returns (`216.9 µs/op`)**:
   - Aggregates `FX`, `GIRR` (`0.25Y`..`30Y`), and `CSR` (`MAR21.51` buckets `1..16`) Delta, Vega, and Curvature across `LOW`/`MEDIUM`/`HIGH` correlation scenarios over 30-digit `math/big` fixed-point arithmetic, alongside idempotent `ExecutePaymentReturnPacs004` reversals and `ChrgsInf` fee journals.
3. **Basel III `CRE52` `SA-CCR`, `MAR50` `BA-CVA` & `camt.052` Intraday Liquidity Sweeps (`v0.8.0`)**:
   - `ComputeSACCRNettingSet` & `ComputeBACVACapital` (`156.6 µs/op`) pull live CSA VM + UMR SIMM `NICA` to compute counterparty `EAD` and CVA capital; `ExecuteIntradayLiquiditySweep` (`350.9 µs/op`) sweeps Nostro target bands with `pacs.009` + `camt.052.001.08` XML.
4. **CLS Atomic FX PvP (`pacs.009`), Multilateral Netting, ISDA/CSA VM (`colr.003`/`004`), UMR SIMM IM, `camt.056`/`029` Recalls, NACHA ACH, FedNow/RTP & SCRA `6.00%`**:
   - Zero-Herstatt-exposure atomic PvP (`193.7 µs/op`), 6-bank multilateral compression (`65.4 µs/op`), bankruptcy-remote UMR SIMM (`166.6 µs/op`, `RehypothecationProhibited: true`), `camt.053`/`054` 3-way reconciliation, and `50 U.S.C. § 3937` `6.00%` retroactive interest forgiveness.

```go
// Unified Basel III FRTB Pillar-1 Capital (SBM + DRC + RRAO) + BCBS 248 Intraday Liquidity Ladder
pillar1, err := desk.EvaluateDeskFRTBPillar1Capital("DESK-G10-FX", "USD", sbmSensitivities, drcPositions, rraoPositions)
if err != nil {
	return err
}
// pillar1.TotalPillar1CapitalMinor == SBMCapitalMinor + DRCCapitalMinor + RRAOCapitalMinor!

ladder, err := ledger.ComputeBCBS248IntradayLadder("NOSTRO-USD-FED", openingMinor, camt054Notifications)
_, _ = pillar1, ladder
```

---

## 5.4 Multiprotocol `primitives/unified` (`v0.11.0`) & `primitives/quic` (`v0.3.0` Migration, `0-RTT` & WebTransport Datagrams)

`github.com/ericsonweah/rawgo/primitives/unified` (`v0.11.0`) and `github.com/ericsonweah/rawgo/primitives/quic` (`v0.3.0`) multiplex **HTTP/1.1, HTTP/2, HTTP/3, WebSocket, WebTransport, custom framed TCP (`0 B/op`, `0 allocs/op` at `19.8 µs/op`), and UDP** with end-to-end mobility and tail-latency protection:

1. **QUIC Connection Migration, `0-RTT` Anti-Replay & HTTP/3 WebTransport Datagrams (`primitives/quic` `v0.3.0`)**:
   - **RFC 9000 §9 Connection Migration**: Cryptographically random 8-byte `PATH_CHALLENGE` (`0x1a`) / `PATH_RESPONSE` (`0x1b`) path validation (`PathValidationManager`) enforcing the strict **`3x` anti-amplification budget** (`ErrAntiAmplificationLimit`) on unvalidated client addresses before promoting migrated peer endpoints (`(*Conn).MigrateClientAddress`).
   - **RFC 9001 `0-RTT` Early Data + Strike Register**: `AES-256-GCM` `ZeroRTTTicketStore` (`27.2 µs/op`), 64-shard time-windowed `AntiReplayStrikeRegister` (**`19.9 µs/op`, `0 allocs/op`**) rejecting duplicate `(ticket_nonce, client_hello_hash)` tuples, and RFC 8470 safe-method gating (`GET`/`HEAD`/`OPTIONS`) returning `425 Too Early` on non-idempotent `0-RTT` mutations.
   - **RFC 9221 Unreliable `DATAGRAM` (`0x30`/`0x31`) & RFC 9297 WebTransport Datagrams**: Negotiates `max_datagram_frame_size` (`0x20`) and multiplexes Quarter-Stream-ID (`sessionStreamID / 4`) WebTransport datagrams (`SendWebTransportDatagram` / `RecvWebTransportDatagram`, `98.8 ns/op` codec) without head-of-line retransmission stalls.
2. **Tail-Tolerant Outbound Hedging & Concurrency-Aware `AdaptiveCircuitBreaker` (`unified` `v0.11.0`)**:
   - `HedgedExecutor[T]` (`2.25 µs/op`) and `HedgedRoundTripper` (`3.53 µs/op`) hedge only idempotent or `Idempotency-Key`-guarded requests under a lock-free **`10%` `HedgeBudgetBucket`**, paired with `AdaptiveCircuitBreaker` (`380.7 ns/op`) via `NewResilientOutboundTransport`.
3. **Virtual-Finish-Time `TenantFairQueueScheduler` (`120.1 ns/op`), `DeadlineBudgetController` (`783.3 ns/op`), `DrainController` (`46.61 ns/op`, `0 allocs`), `SCM_RIGHTS` Hitless Handoff (`169.0 µs/op`) & `cgroup v2` `SubprocessExecutionPool`**.

---

## 5.5 Multi-Region Placement, Fencing Leases & Fleet Rollouts (`primitives/deploy` `v0.6.0`)

`github.com/ericsonweah/rawgo/primitives/deploy` (`v0.6.0`) coordinates multi-region topology safety, split-brain fencing, and quorum-safe upgrades:

- **Multi-Region Failure-Domain Anti-Affinity Placement (`v0.6.0`, `12.45 µs/op`)**: `PlanFailureDomainPlacement` and minimal-move `RebalanceFailureDomainPlacement` spread replicas across `Region > Zone > Rack > Node` to certify `QuorumSafeUnderRegionLoss` and `QuorumSafeUnderZoneLoss`.
- **Monotonic Ed25519 Epoch Fencing-Token Leases (`v0.6.0`, `78.16 µs/op`)**: `FencingLeaseCoordinator` and `FencedResourceGuard` advance monotonic epoch high-water marks so superseded zombie coordinators fail closed with `ErrStaleFencingToken` even before wall-clock TTL expiry (`QuorumRolloutCoordinator.WithFencingLease`).
- **`QuorumRolloutCoordinator` (`163.5 µs/op`), `DynamicCertRotator` (`0.72 ns/op`, `0 allocs`) & Signed Ops Bundles (`rawgo deploy-bundle`)**: Executes multi-shard canary waves with deterministic fleet-wide rollback on any single-shard SLO breach, zero-downtime TLS 1.3 / mTLS rotation, and Ed25519-signed `systemd` / `launchd` production bundles.
