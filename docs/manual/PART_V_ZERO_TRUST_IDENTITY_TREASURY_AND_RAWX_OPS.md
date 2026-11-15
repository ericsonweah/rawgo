# Part V — Zero-Trust Identity (Composite PQ `MLDSA65-Ed25519`, `HPKE`, `SCIM 2.0`, `SSF/RISC` & `GNAP`), Post-Quantum / `ORAM` / `RDP` & Threshold Custody, Basel III `IRRBB / LCR / NSFR` & `FRTB` Treasury, L3 `CLOB` / Auctions & QUIC / RawX Ops

[← Part IV: SQLite `v0.14.0`, Lakehouse, CDC, Raft `v0.3.0` & Wasm/WASI](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part VI — Philosophical, Quant & SciComp Frontiers →](PART_VI_PHILOSOPHICAL_QUANTITATIVE_AND_SCICOMP_FRONTIERS.md)

High-assurance financial, healthcare, sovereign cloud, and defense workloads require standards-compliant enterprise provisioning and continuous risk signaling, sender-constrained and post-quantum-authenticated identity, oblivious memory and Rényi differential privacy, threshold custody and confidential multiparty/homomorphic risk computation, zero-knowledge reserve proofs, institutional L3 orderbook/auction microstructure, exact minor-unit double-entry accounting with unified Basel III `IRRBB`, `LCR`, `NSFR`, and `FRTB` Pillar-1 regulatory capital, 0-RTT/migrating QUIC + tail-tolerant multiprotocol isolation, and fenced rolling upgrades. Part V details how RawGo delivers these capabilities natively in `primitives/auth` (`v0.13.0`), `primitives/pqc` (`v0.2.0`), `primitives/oram` (`v0.2.0`), `primitives/privacy` (`v0.2.0`), `primitives/dkg` (`v0.2.0`), `primitives/mpc` (`v0.2.0`), `primitives/fhe` (`v0.2.0`), `primitives/ipa` (`v0.2.0`), `primitives/zkp` (`v0.2.0`), `primitives/ledger` (`v0.11.0`), `primitives/orderbook` (`v0.2.0`), `primitives/auction` (`v0.2.0`), `primitives/quic` (`v0.3.0`), `primitives/unified` (`v0.11.0`), and `primitives/deploy` (`v0.6.0`).

---

## 5.1 Zero-Trust Composite PQ `MLDSA65-Ed25519` JWT/JWKS, PQ-`DPoP`, RFC 9180 `HPKE`, `SCIM 2.0`, `SSF`/`RISC` & `GNAP` (`primitives/auth` `v0.13.0` & `@rawgo/frontend` `v1.12.0`)

`github.com/ericsonweah/rawgo/primitives/auth` (`v0.13.0`) and `@rawgo/frontend` (`v1.12.0`, `46` package entrypoints, `33` `#imports` aliases) implement IETF JOSE Composite Hybrid Post-Quantum JWT/JWS & JWKS (`MLDSA65-Ed25519`), PQ-bound RFC 9449 `DPoP`, RFC 9180 `crypto/hpke` confidential token envelopes, RFC 7643/7644 `SCIM 2.0` provisioning, OpenID Shared Signals Framework (`SSF` / `RISC` RFC 8417/8935/8936), RFC 9635 `GNAP`, NIST FIPS 203 `X25519MLKEM768`, FAPI 2.0 OAuth2/OIDC, OpenID4VCI/VP, CAEP 1.0, and ISO 18013-5 mobile credentials with zero third-party packages:

| Standard / Specification | Server (`primitives/auth` `v0.13.0`) & Browser (`@rawgo/frontend@1.12.0`) Capabilities | Quiescent Benchmark Median |
| :--- | :--- | :--- |
| **IETF JOSE Composite PQ `MLDSA65-Ed25519` JWT/JWKS, PQ-`DPoP` & RFC 9180 `HPKE` (`v0.13.0`)** | `GenerateCompositePQKeyPair`, `SignCompositePQJWT`, `VerifyCompositePQJWT` (fails closed if *either* NIST FIPS 204 `ML-DSA-65` or `Ed25519` half fails), RFC 9864 `kty: "AKP"` `ExportCompositePQJWK`/`ParseCompositePQJWK`, RFC 7638 `ComputeCompositePQJWKThumbprint` (`cnf.jkt`), PQ-bound RFC 9449 `CreatePQDPoPProof`/`VerifyPQDPoPProof`, RFC 9180 `crypto/hpke` (`MLKEM768X25519` default + `MLKEM768`/`MLKEM1024P384`/`DHKEM`: `SealHPKETokenEnvelope`/`OpenHPKETokenEnvelope`, `hpke1...` wire codec), and `pqc_hybrid.js` (`44,868 B` raw / **`12,318 B` `gzip -9`**: pure-ESM FIPS 204 `ML-DSA-65` 256-point Montgomery NTT `verifyMLDSA65`/`signMLDSA65Deterministic` + WebCrypto Ed25519 + `CompositePQJWTInspector` + `PQDPoPClientHelper`). | FIPS 204 `ML-DSA-65` + `Ed25519` dual verification & stdlib `crypto/hpke` `MLKEM768X25519` sealing |
| **RFC 7643/7644 `SCIM 2.0` & OpenID `SSF`/`RISC` (`v0.12.0`)** | `SCIMServer` (`/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups,Bulk}`, recursive-descent `ParseSCIMFilter`/`EvaluateSCIMFilter` with `valuePath` `emails[type eq "work"]`, `ApplySCIMPatchOp` `add`/`replace`/`remove`, weak `ETag` `W/"..."` + `If-Match` `412`), `SSFStreamServer` (RFC 8417 `secevent+jwt` Push RFC 8935 & Poll RFC 8936, auto-emitting `account-disabled`/`session-revoked`/`account-purged` SETs on SCIM deactivation/delete), and `scim_ssf.js` (`38,455 B` raw / **`8,690 B` `gzip -9`**: `SCIMDirectoryClient`, `SCIMFilterBuilder`, `SCIMPatchBuilder`, `SSFReceiverClient`). | **`21.6 µs/op`** (`SCIMFilterAndPatchOp`, `7,451 B/op`, `132 allocs`); **`259.6 µs/op`** (`SSFSETSignVerifyAndPoll`) |
| **RFC 9635 `GNAP` (`v0.11.0`)** | `GNAPServer` (`/gnap/tx`, `/gnap/continue/{id}`, `/gnap/token/rotate`, `/gnap/token/revoke`, `/gnap/introspect`), structured `AccessRight` arrays, interactive redirect/`user_code` SHA-256 `interact_ref` binding (`ComputeGNAPInteractHash`/`VerifyGNAPInteractHash`), single-use continuation rotation (grant-wide replay revocation), key-bound `httpsig` & `jwsd` (`gnap_pqhybrid.js`: `21,813 B` raw / **`5,047 B` `gzip -9`**). | `269.6 µs/op` (`GNAPInteractiveGrantAndRotate`, `36,757 B/op`, `329 allocs`) |
| **NIST FIPS 203 `X25519MLKEM768` PQ-Hybrid (`v0.11.0`)** | Go 1.27 stdlib `crypto/mlkem` (`ML-KEM-768`) + `crypto/ecdh` (`X25519`) + `crypto/hkdf` (`SHA-256`) + `AES-256-GCM` (`GenerateX25519MLKEM768KeyPair`, `SealHybridPQEnvelope`, `OpenHybridPQEnvelope`, `IssuePQHybridConfidentialToken`, `VerifyPQHybridConfidentialToken`, `pqh1.*` compact wire format). | `310.3 µs/op` (`SealOpen`, `66 allocs`); `444.9 µs/op` (`ConfidentialToken`) |
| **OpenID4VCI 1.0, RFC 8693 & OpenID CAEP 1.0 (`v0.10.0`)** | `CreateCredentialOffer` (`pre-authorized_code` + `tx_code`), `/oauth/vci/{nonce,credential,batch_credential,deferred_credential}` (`dc+sd-jwt` & `mso_mdoc`), RFC 8693 `ExchangeToken` (`may_act` + nested `act`), `CAEPStreamHub` `secevent+jwt` (`/oauth/ssf/{streams,poll,push}` + `CAEPMiddleware`, `openid4vci_tokenexchange_caep.js`). | `224.4 µs/op` (`VCI`); `47.2 µs/op` (`RFC8693`); `80.7 µs/op` (`CAEP`) |
| **ISO/IEC 18013-5 `mso_mdoc`, `statuslist+jwt` & RFC 9470 (`v0.9.0`)** | CBOR Tag `24` `IssuerSignedItem` digests, ES256 `COSE_Sign1` `MSO`, `OpenID4VPHandover` `SessionTranscript`, 1/2-bit zlib `statuslist+jwt`, and RFC 9470 `StepUpAuthMiddleware` (`mdoc_statuslist_stepup.js`). | **`27.40 ns/op`, `0 B/op`, `0 allocs`** (100k status lookup) |
| **OpenID4VP 1.0 (`DCQL`), `SD-JWT` & RFC 9421 HTTP Signatures** | `dc+sd-jwt` + `kb+jwt`, encrypted `direct_post.jwt` `DCQLQuery`, and RFC 9421 + RFC 9530 `Content-Digest` (`ecdsa-p256-sha256`, `ed25519`). | `446.9 µs/op` (`OpenID4VP`); `126.7 µs/op` (`RFC9421`) |
| **FAPI 2.0 `DPoP`, `mTLS`, `PAR`, `JWS-in-JWE` `JAR`, `RAR`, `CIBA` & Passkeys** | Hardware-attested Passkeys + CTAP2 `prf`, `cnf.jkt` (`dpop.js`), `cnf.x5t#S256` (`mTLS`), `ECDH-ES+A256KW` `JAR`, `RequireRARMatch`, and `CIBA` (`ciba.js`, `rar_jar.js`, `jwe_sdjwt_passkey.js`). | `83.98 µs/op` (`DPoP`); `245.9 µs/op` (`Attestation`) |

```go
// Server-side Composite PQ MLDSA65-Ed25519 JWT + PQ-DPoP + RFC 9180 HPKE Envelope (auth v0.13.0)
issuerPQ, _ := auth.GenerateCompositePQKeyPair("issuer-pq-01")
clientPQ, _ := auth.GenerateCompositePQKeyPair("dealer-dpop-01")
claims := auth.BindCompositePQConfirmationJKT(map[string]any{
	"iss": "https://id.acme.example",
	"sub": "dealer-ny-01",
	"aud": "https://treasury.acme.example/api",
	"exp": time.Now().Add(15 * time.Minute).Unix(),
}, clientPQ.Public())

jwtTok, _ := auth.SignCompositePQJWT(issuerPQ, claims)
hpkePub, hpkePriv, _ := auth.GenerateHPKERecipientKeyPair(auth.HPKESuiteMLKEM768X25519, "treasury-hpke-01")
sealed, _ := auth.SealHPKETokenEnvelope(hpkePub, []byte(jwtTok), auth.HPKETokenMetadata{
	Issuer: "https://id.acme.example", Audience: "https://treasury.acme.example/api", Suite: auth.HPKESuiteMLKEM768X25519,
})
openedJWT, _ := auth.OpenHPKETokenEnvelope(hpkePriv, sealed, auth.HPKETokenMetadata{
	Issuer: "https://id.acme.example", Audience: "https://treasury.acme.example/api", Suite: auth.HPKESuiteMLKEM768X25519,
})
verifiedClaims, err := auth.VerifyCompositePQJWT(string(openedJWT), issuerPQ.Public(), auth.CompositePQJWTVerifyOptions{
	ExpectedIssuer: "https://id.acme.example", ExpectedAudience: "https://treasury.acme.example/api",
})
_, _ = verifiedClaims, err
```

```js
// Zero-dependency Browser ESM (@rawgo/frontend@1.12.0 ./auth/pqc-hybrid & ./auth/scim):
import { CompositePQJWTInspector, PQDPoPClientHelper, computeCompositePQJWKThumbprint } from '/_frontend/auth/pqc_hybrid.js';
import { SCIMDirectoryClient, SCIMFilterBuilder } from '/_frontend/auth/scim_ssf.js';

// Full in-browser NIST FIPS 204 ML-DSA-65 NTT + WebCrypto Ed25519 dual verification!
const inspector = new CompositePQJWTInspector({ issuerPublicJWK: compositePublicJWK, expectedIssuer: 'https://id.acme.example' });
const verified = await inspector.verify(compositeJwtString);
const jkt = await computeCompositePQJWKThumbprint(clientCompositePublicJWK);

const dpop = new PQDPoPClientHelper({ keyPair: clientCompositeKeyPair });
const proof = await dpop.createProof({ htm: 'POST', htu: 'https://treasury.acme.example/api/pvp', accessToken: compositeJwtString });

const scim = new SCIMDirectoryClient({ baseUrl: '/scim/v2', bearerToken: compositeJwtString });
const page = await scim.listUsers({ filter: new SCIMFilterBuilder().eq('active', true).build(), count: 25 });
void verified; void jkt; void proof; void page;
```

> [!NOTE]
> **Post-Quantum Browser vs. Server Scope Disclosure**: Server-side Go (`primitives/auth` `v0.13.0`) executes full NIST FIPS 204 `ML-DSA-65` + `Ed25519` composite signatures, NIST FIPS 203 `ML-KEM-768` + `X25519` hybrid KEMs, and RFC 9180 `crypto/hpke` (`MLKEM768X25519`) natively via Go 1.27 stdlib packages. In the browser (`0` npm dependencies), `frontend/auth/pqc_hybrid.js` (`12,318 B` `gzip -9`) executes **full pure-ESM NIST FIPS 204 `ML-DSA-65` 256-point Montgomery NTT key derivation, deterministic signing, and signature verification** alongside WebCrypto `Ed25519` and SHA-256 RFC 7638 `AKP` JWK thumbprints, while `frontend/auth/gnap_pqhybrid.js` delegates FIPS 203 `ML-KEM-768` lattice KEM encapsulation/decapsulation to pluggable hooks or the Go backend until browsers ship native WebCrypto `ML-KEM`.

---

## 5.2 Post-Quantum Signatures (`FIPS 204/205`), Recursive `Path-ORAM`, Rényi Differential Privacy & Threshold / ZK Custody (`pqc`, `oram`, `privacy`, `dkg`, `mpc`, `fhe`, `ipa`, `zkp` `v0.2.0`)

RawGo `mvc/v1.7.0` unites post-quantum lattice/stateless-hash signatures, oblivious RAM, formal Rényi differential privacy, and five zero-trusted-setup multiparty/ZK primitives (inspectable via `rawgo pqc-oram-inspect --self-test`, `rawgo frost-mpc-inspect --self-test`, and `rawgo zkp-inspect --self-test`):

1. **NIST FIPS 204 `ML-DSA` & Pure-Go NIST FIPS 205 `SLH-DSA` (`primitives/pqc` `v0.2.0`)**:
   - Full NIST FIPS 204 `ML-DSA-44`, `ML-DSA-65`, and `ML-DSA-87` signing/verification (`crypto/mldsa`, `ML-DSA-65` Sign+Verify: **`2.08 ms/op`**, `2 allocs/op`) paired with explicit algebraic $\mathbb{Z}_{8380417}[X]/(X^{256}+1)$ Dilithium ring machinery (`MLDSANTT256` / `MLDSAInvNTT256`: **`16.6 µs/op`, `0 B/op`, `0 allocs/op`**, `MLDSAPower2Round`, `MLDSADecompose`, `MLDSAMakeHint`/`MLDSAUseHint`), plus pure-Go NIST FIPS 205 stateless hash-based signatures `SLH-DSA-SHA2-128s` and `SLH-DSA-SHA2-128f` (`FORS` + hypertree `XMSS` + `WOTS+`, `128s` Verify: **`3.26 ms/op`**).
2. **Stefanov et al. Recursive `Path-ORAM` & Trace Indistinguishability (`primitives/oram` `v0.2.0`)**:
   - Eliminates $O(N)$ client position maps via a multi-level hierarchy of position-map ORAMs down to an $O(1)$ client root map (`RecursivePathORAM`, `AES-256-GCM` per-bucket encryption binding `(level, nodeIdx, epoch)` into GCM AAD, stash watermark bounds: **`82.8 µs/op`** on $N=256$) plus `AuditORAMIndistinguishability` ($\chi^2$ / Total-Variation empirical physical access-trace indistinguishability across concentrated hotspot vs. sequential scan schedules).
3. **Mironov Rényi Differential Privacy (`RDP`) & Exact `crypto/rand` Discrete Noise (`primitives/privacy` `v0.2.0`)**:
   - Tracks multi-order $(\alpha, \varepsilon(\alpha))$-RDP composition across $\alpha > 1$ with tight Balle–Barthe–Gaboardi `ConvertToApproxDP` (`RDPAccountant`: **`124.1 µs/op`**) and eliminates IEEE-754 floating-point side channels via Canonne–Kamath–Steinke exact rational `crypto/rand` `SampleDiscreteLaplace` and `SampleDiscreteGaussian` (**`12.9 µs/op`**), powering `ReleaseDPInt64Sum` and `ReleaseDPQuantileExponential` (**`96.5 µs/op`**).
4. **RFC 9591 2-Round `(t, n)` `FROST` Threshold Schnorr (`primitives/dkg` `v0.2.0`)**:
   - Distributed Pedersen+Feldman KeyGen with rogue-key `FROSTSchnorrPoK` (`RunFROSTKeyGen`: `16.81 ms/op` for 3-of-5 over NIST P-256), 2-round threshold signing (`FROSTRound1Commit`, `FROSTRound2SignShare`, `FROSTAggregate`: `1.57 ms/op`, `FROSTVerify`: `82.5 µs/op`) isolating malicious signers via `*FROSTAbortError`, and proactive zero-sum `FROSTRefreshShares` (`10.38 ms/op`).
5. **Maliciously-Secure `SPDZ` & Commutative `ECDH-PSI` (`primitives/mpc` `v0.2.0`)**:
   - Active-security `SPDZEngine` over $\mathbb{F}_{2^{127}-1}$ (`SPDZMultiply` + Commit-then-Open `SPDZMACCheck`: **`9.17 µs/op`** across 4 parties), `ComputeConfidentialNetExposureSPDZ` (`218.0 µs/op`), and P-256 `RunECDHPrivateSetIntersection` (`12.93 ms/op`).
6. **Ring-LWE `BFV` Homomorphic Encryption (`primitives/fhe` `v0.2.0`)**:
   - Power-of-two cyclotomic Ring-LWE over $\mathbb{Z}_q[X]/(X^N+1)$ ($N=256/512$) with negacyclic `NTTForward`/`NTTInverse` (`52.5 µs/op`), CRT SIMD batching, 192-bit Garner CRT `BFVMulRelin` (`2.30 ms/op`), and Galois `BFVEncryptedInnerProduct` (`7.22 ms/op`).
7. **Halo Polynomial Commitment Folding & Accumulation (`primitives/ipa` `v0.2.0`)**:
   - Zero-trusted-setup Inner-Product Argument folding over P-256 (`ProveOpeningWithSuccinctChallengePoly`: `1.26 ms/op`, `AccumulateIPAInstances`, `VerifyAccumulatedIPA`: **`1.63x` faster** than separate verifiers).
8. **Multilinear `LFKN`/`GKR` & Confidential Proof-of-Solvency (`primitives/zkp` `v0.2.0`)**:
   - Fiat–Shamir `ProveGKR`/`VerifyGKR` over $\mathbb{F}_{2^{127}-1}$ plus P-256 Pedersen commitments and $\Sigma$-OR `ProveConfidentialSolvency`/`VerifyConfidentialSolvency` (`165.7 ms/op`) with `VerifyCustomerLiabilityInclusion`.

> [!NOTE]
> **Cryptographic & Oblivious Scope Disclosure**: `pqc` (`v0.2.0`) uses Go 1.27 stdlib `crypto/mldsa` for constant-time FIPS 204 signing/verification alongside pure-Go FIPS 205 `SLH-DSA-SHA2-128s/128f`; `oram` (`v0.2.0`) hides physical block-store address patterns against an honest-but-curious storage observer (network packet-timing side channels require fixed-cadence transport padding); `dkg`, `mpc`, `fhe`, `ipa`, and `zkp` (`v0.2.0`) operate with **zero trusted setup and zero bilinear pairings**.

---

## 5.3 Regulated Multi-Currency Treasury, Basel III `IRRBB / LCR / NSFR` & `FRTB` Pillar-1 Capital, L3 `CLOB` & Frequent Batch / Treasury Auctions (`ledger` `v0.11.0`, `orderbook` `v0.2.0`, `auction` `v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/ledger` (`v0.11.0`), `primitives/orderbook` (`v0.2.0`), and `primitives/auction` (`v0.2.0`) combine exact `int64` minor-unit double-entry accounting ($\sum \text{Debits} \equiv \sum \text{Credits}$ per currency) with full Basel III Banking-Book / Liquidity / Trading-Book regulatory capital, institutional L3 matching, and welfare-verified auctions (`rawgo orderbook-irrbb-inspect --self-test` and `rawgo frtb:inspect`):

1. **Basel III `SRP31` Standardized `IRRBB`, `BCP40` `LCR`, `NSF30` `NSFR` & ISO 20022 `pacs.009.001.10` FI Credit Transfers (`primitives/ledger` `v0.11.0`)**:
   - `ComputeIRRBBStandardized` (`3.12 ms/op`, `663.5 KB/op`) slots banking-book cashflows across all **19 BCBS `SRP31` maturity buckets** (`Overnight` `0.0028Y` through `>20Y`), evaluates all **6 BCBS rate-shock scenarios** (`ParallelUp/Down`, `Steepener`, `Flattener`, `ShortRatesUp/Down` with currency-specific shocks e.g. USD `200/300/150 bps`, JPY `100 bps`), incorporates Behavioral Option Risk (`KAO` CPR/TDR multipliers) & Automatic Option Risk, computes $\Delta\text{EVE}$ and 1-year $\Delta\text{NII}$, and enforces the **15% Tier-1 Capital Supervisory Outlier Test**.
   - `ComputeBaselLCR` (`BCP40` Level 1 + `85%` Level 2A w/ `40%` cap + `50%/75%` Level 2B w/ `15%` cap and `75%` inflow cap) & `ComputeBaselNSFR` (`NSF30` `ASF / RSF >= 100%`) execute over exact `int64`/`math/big` minor units (**`38.5 µs/op`**).
   - `MarshalPacs009V10XML` / `ParsePacs009V10XML` / `SettlePacs009V10FITransfer` (**`205.7 µs/op`**) clear ISO 20022 `pacs.009.001.10` Financial Institution Credit Transfers including CBPR+ `UndrlygCstmrCdtTrf` (`COVE`) cover-payment double-entry journals.
2. **Institutional L3 Price-Time `CLOB` & Frequent Batch / Treasury / VCG Auctions (`primitives/orderbook` `v0.2.0` & `primitives/auction` `v0.2.0`)**:
   - `orderbook.L3OrderBook` (**`1.05 µs/op`**, `449 B/op`, `6 allocs/op`) executes deterministic price-time matching across `GTC`/`IOC`/`FOK`/`PostOnly`, FIFO `Iceberg` peak replenishment (`TotalQty`, `DisplayPeakQty`, `HiddenQty`), queue-priority-preserving `ModifyOrder`, 4 Self-Trade Prevention modes (`STPCancelNewest`, `STPCancelOldest`, `STPCancelBoth`, `STPDecrementAndCancel`), `ComputeL3Microstructure` (mid, microprice, multi-level imbalance), and `VWAPExecutionSweep` (`2.60 µs/op`).
   - `auction` (`v0.2.0`) clears Budish–Cramton–Shim discrete-time Frequent Batch Auctions (`ClearFrequentBatchAuction`: **`31.0 µs/op`**), multi-unit sovereign Treasury auctions (`ClearMultiUnitTreasuryAuction`: Uniform/Dutch single-price & Discriminatory pay-as-bid with **35% per-dealer statutory cap** + pro-rata marginal tie-breaking), and `VerifyVCGProperties` (`70.1 µs/op` certifying Individual Rationality & Dominant-Strategy Incentive Compatibility).
3. **Basel III `MAR22` `FRTB-DRC`, `MAR23` `FRTB-RRAO`, Unified Pillar-1 Capital (`SBM + DRC + RRAO`), `camt.054.001.08` & BCBS 248 Intraday Ladder (`v0.10.0`)**:
   - `ComputeFRTBDefaultRiskCharge` (`MAR22` seniority-hierarchy intra-obligor netting + bucketed $WtS$), `ComputeFRTBResidualRiskAddOn` (`MAR23`), and `ComputeFRTBPillar1Capital` (`144.5 µs/op`), alongside `camt.054.001.08` & `ComputeBCBS248IntradayLadder` (`214.7 µs/op`).
4. **Basel III `MAR21` `FRTB-SBM` Sensitivity Engine (`v0.9.0` — `319.4 µs/op`) & Stateful `pacs.004.001.09` Payment Returns (`216.9 µs/op`)**.
5. **Basel III `CRE52` `SA-CCR`, `MAR50` `BA-CVA` & `camt.052` Intraday Liquidity Sweeps (`v0.8.0`)**.
6. **CLS Atomic FX PvP (`pacs.009`), Multilateral Netting, ISDA/CSA VM (`colr.003`/`004`), UMR SIMM IM, `camt.056`/`029` Recalls, NACHA ACH, FedNow/RTP & SCRA `6.00%`**.

```go
// Basel III SRP31 IRRBB (19 Buckets, 6 Shocks, 15% Tier-1 Outlier) + LCR/NSFR + L3 CLOB (v1.7.0)
irrbb, err := ledger.ComputeIRRBBStandardized(irrbbPortfolio) // 6 BCBS shocks + WorstDeltaEVEMinor + OutlierBreached
if err != nil {
	return err
}
lcr, _ := ledger.ComputeBaselLCR(hqlaInputs, cashflowInputs)   // BCP40 HQLA caps & 75% inflow cap
nsfr, _ := ledger.ComputeBaselNSFR(asfItems, rsfItems)         // NSF30 ASF / RSF >= 100%

pillar1, _ := desk.EvaluateDeskFRTBPillar1Capital("DESK-G10-FX", "USD", sbmSensitivities, drcPositions, rraoPositions)
_, _, _, _ = irrbb, lcr, nsfr, pillar1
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
