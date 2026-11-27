# Part III — Zero-Dependency Browser Runtime (`@rawgo/frontend` `v1.16.0`), Isomorphic Blade, Browser `COSE`/`CWT-PoP`/`JARM` & `MLS` `TreeKEM`, `PrivacyPass`/`DBSC` & PQ RFC 9421, Browser `PRF` Vault & `OPFS` WAL, Resumable Islands, 5-Tier State & Heliosphere Live UI

[← Part II: Core MVC & Domain Packs](PART_II_CORE_MVC_AND_DOMAIN_PACKS.md) | [Portal (`INDEX.md`)](INDEX.md) | [Next: Part IV — SQLite, Wire SQL/NoSQL & Distributed Systems →](PART_IV_SQLITE_PERSISTENCE_AND_DISTRIBUTED_SYSTEMS.md)

Modern web applications often suffer from a costly false dichotomy: either ship megabytes of third-party npm bundler output that duplicates server templates and silently truncates 64-bit financial integers into IEEE-754 `Number`s, or settle for full-page reloads without rich client interactivity.

RawGo resolves both problems from first principles with **`@rawgo/frontend` (`v1.16.0`)** and **`@rawgo/reactive` (`v2.2.0`)**—a bundler-free, `eval`-free vanilla ES module runtime paired with Go's `primitives/view`, `primitives/sdspa`, `primitives/nexosjs` (`v0.2.0`), `primitives/live`, `primitives/auth` (`v0.16.0`), `primitives/jwt` (`v0.2.0`), `primitives/crypto` (`v0.2.0`), `primitives/admin` (`v0.4.0`), `primitives/sbom` (`v0.2.0`), and `primitives/crdt` (`v0.3.0`).

---

## 3.1 Bundler-Free ESM Architecture & Import Maps

Both `frontend/package.json` (`@rawgo/frontend` `v1.16.0` — `53` exact package entrypoints and `40` `#imports` aliases) and `frontend/reactive/package.json` (`@rawgo/reactive` `v2.2.0` — `37` exact package entrypoints) ship directly to evergreen browsers as native ES modules (`<script type="module">`) with **zero `dependencies`**, **zero `node_modules`**, **zero build-step transpilers**, and **strict CSP compatibility** (zero `eval()` and zero `new Function()`).

### 21 Subsystems in `@rawgo/frontend` (`v1.16.0`)
| Subsystem Export | Responsibility |
| :--- | :--- |
| `./reactive` (`@rawgo/reactive` `v2.2.0`) | Fine-grained signals, computed memos, keyed DOM morphing, `IsomorphicBladeEngine`, `PortableValues`, `StatePrecedence`. |
| `./view` & `./view/studio` | Universal view manifest client (`/_view/manifest`, `/_view/artifacts`) and interactive template inspector. |
| `./live` & `./live/studio` | Heliosphere server-authoritative LiveProtocol v2 client, `LiveReactiveAdapter`, `LiveTabCoordinator`, and devtools. |
| `./sdspa` | Epoch-scoped Server-Driven Single-Page Application router (`SdspaRuntime`), prefetching, and stream/tunnel bypass. |
| `./auth` (`cose-cwt-jarm` / `cose_cwt_jarm.js`, `privacy-pass-dbsc` / `privacy_pass_dbsc.js`, `prf-stepup-rar` / `prf_stepup_rar.js`, `pqc-hybrid` / `pqc_hybrid.js`, `scim`, `ssf`, `gnap`, `pqhybrid`, `openid4vci`, `token-exchange`, `caep`, `mdoc`, `stepup`, `openid4vp`, `httpsig`, `jwe-sdjwt-passkey`, `rar_jar`, `ciba`, `dpop`) | RFC 8949 §4.2.1 Deterministic CBOR (`encodeDeterministicCBOR`, `decodeCBOR`), RFC 9052/9053/9679 `COSE_Sign1` (`signCOSESign1ES256`, `verifyCOSESign1ES256`, `computeCOSEKeyThumbprint`), RFC 8392/8747 `CWT-PoP` (`createCWTPoPPresentation`), and OAuth 2.0 / FAPI 2.0 `JARM` (`extractJARMTokenFromLocation`, `verifyJARMResponseJWT`, `JARMReplayCache`) in `cose_cwt_jarm.js` (paired bit-for-bit with Go `auth v0.16.0` & `jwt v0.2.0`); RFC 9380/9497/9577 unlinkable `PrivacyPassWallet` & W3C `DBSCClient` (`privacy_pass_dbsc.js`); WebAuthn L3 `prf` Envelope Vault & JCS `RAR` (`prf_stepup_rar.js`); Composite PQ `MLDSA65-Ed25519` (`pqc_hybrid.js`); `SCIM 2.0` + `SSF`/`RISC`; RFC 9635 `GNAP` + `pqh1.*`; OpenID4VCI/VP, `mso_mdoc`, `statuslist+jwt`, RFC 9470 Step-Up, and FAPI 2.0. |
| `./crypto/mls-treekem-ratchet` (`#crypto/mls-treekem-ratchet`, `mls_treekem_ratchet.js`) | RFC 9420 Appendix C left-balanced binary ratchet tree geometry (`treeKEMDirectPath`, `treeKEMCopath`, `treeKEMResolution`), RFC 9420 §7.4 & §8 MLS `TreeKEM` path-secret ratchet & epoch key schedule (`deriveTreeKEMPathSecrets`, `deriveMLSEpochSecrets`), and forward-secret WebCrypto `DoubleRatchetClient` (P-256 ECDH + HKDF-SHA256 + AES-256-GCM with bounded skipped-key ring, header AAD, and immediate key zeroization, paired with Go `primitives/crypto` `v0.2.0`). |
| `./security/http-sig-content-digest` (`#security/http-sig-content-digest`, `http_sig_content_digest.js`) | RFC 9530 `computeContentDigestHeader`/`verifyContentDigestHeader` (`sha-256=:<base64>:`), RFC 9421 Canonical HTTP Message Signatures (`ed25519`, `ecdsa-p256-sha256`, and PQ-Composite `mldsa65-ed25519` with bounded replay-window nonces), and W3C Trusted Types & CSP Nonce Guard (`installRawGoTrustedTypesPolicy`, `CSPNonceGuard`). |
| `./admin` (`#admin`, `admin/index.js`) | Sovereign Back-Office & Block Studio (`AdminBlockComposerState`, `AdminPrivacyBeaconClient`, `AdminDeliveryClient` ETag/`304` cache, `AdminCollaborativeStudioSession` `PeritextDoc`+`MoveTree`, `AdminBulkSelectionModel`, `AdminCommandPaletteController`) paired with Go `primitives/admin` `v0.4.0`. |
| `./storage/opfs-wal-sync` (`#storage/opfs-wal-sync`, `opfs_wal_sync.js`) | Append-only binary Write-Ahead Log (`OPFSWALJournal` backed by Browser Origin Private File System `OPFSDirectoryWALDriver` or deterministic `MemoryWALDriver`) with 20-byte `RGWL` IEEE 802.3 CRC-32 frames and RFC 9162 §2.1.1 SHA-256 Merkle Tree Hashes (`computeRFC9162MerkleTreeHash`) wire-compatible bit-for-bit with Go `primitives/sbom` `v0.2.0`. |
| `./nexos` & `./nexos/resumable_transitions.js` (`#nexos/resumable-transitions`) | Resumable island closure verification (`nxrs1` WebCrypto HMAC-SHA256 `verifyResumableSnapshotSeal`), 5-strategy selective hydration (`ResumableIslandController`: `eager`/`visible`/`idle`/`interaction`/`media` + `budgetJSBytes` demotion), and W3C View Transitions (`ViewTransitionNavigator`, `sanitizeViewTransitionName`, `validateDOMPatchOp`) paired with Go `primitives/nexosjs` `v0.2.0`. |
| `./crdt` & `./crdt/peritext_movetree.js` (`#crdt`) | Local-first `PeritextDoc` (Fugue non-interleaving character tree + boundary-anchored Peritext rich-text inline mark spans `toAnnotatedRuns()`) and Kleppmann cycle-free `MoveTree` (`moveNode` undo-do-redo causal hierarchy) verified for deterministic cross-engine parity with Go `primitives/crdt` `v0.3.0`. |
| `./events`, `./ws-client`, `./pwa`, `./push` | Cross-tab event fabric, auto-reconnecting WebSocket MVC client, Service Worker PWA cache, and RFC 8291 Web Push. |
| `./editor`, `./highlighter`, `./components`, `./ai`, `./i18n`, `./feature`, `./helpers` | Rich collaborative block/code editor, syntax highlighter, WCAG 2.2 AA UI primitives, SSE AI stream reader, BCP 47 `i18n`, feature flags, and client helpers. |

### Native `<script type="importmap">` + Strict CSP Hash
`primitives/view` generates the deterministic browser import map (`view.FrontendImportMap`) along with its exact SHA-256 Content-Security-Policy hash (`view.FrontendImportMapCSPHash`) so `security` headers enforce `script-src 'self' 'sha256-...'` without `'unsafe-inline'` or `'unsafe-eval'`.

### Measured Isomorphic Browser Footprint (`gzip -9`)
| Browser ESM Module | Raw Bytes | Gzipped (`level=9`) | Quiescent 3-Run Median Throughput |
| :--- | ---: | ---: | :--- |
| `IsomorphicBladeEngine.js` | `138,586 B` | `26.61 KB` (`25.98 KiB`) | `3,240 ops/s` cold / `5,843 ops/s` warm (`p50 = 163.9 µs`) |
| `frontend/sdspa/index.js` | `56,479 B` | `13.04 KB` (`12.74 KiB`) | Sub-millisecond cached outlet swap |
| `MarkdownRenderer.js` | `25,131 B` | `6.03 KB` (`5.89 KiB`) | `11,314 ops/s` (`p50 = 77.95 µs`) |
| `hydrateBladeView.js` | `18,358 B` | `4.93 KB` (`4.81 KiB`) | `2,034 ops/s` full DOM hydration (`p50 = 439.7 µs`) |
| `StatePrecedence.js` | `5,586 B` | `1.98 KB` (`1.93 KiB`) | `171,881 ops/s` (`p50 = 4.23 µs` w/ `PortableValues`) |
| `PortableValues.js` | `6,853 B` | `1.88 KB` (`1.83 KiB`) | Lossless `BigInt` & `PortableMoney` revival |
| **Total Isomorphic Core (6 Modules)** | **`250,993 B`** | **`54,458 B` (`53.18 KiB`)** | **Zero external dependencies** |
| `frontend/auth/cose_cwt_jarm.js` (`v1.16.0` Opt-In) | `49,846 B` | **`12,080 B` (`11.80 KiB`)** | RFC 8949 Deterministic CBOR, RFC 9052/9679 `COSE_Sign1`, RFC 8747 `CWT-PoP` & FAPI 2.0 `JARM` |
| `frontend/crypto/mls_treekem_ratchet.js` (`v1.16.0` Opt-In) | `38,384 B` | **`9,174 B` (`8.96 KiB`)** | RFC 9420 `MLS` `TreeKEM` left-balanced ratchet geometry/key schedule & forward-secret `DoubleRatchetClient` |
| `frontend/auth/privacy_pass_dbsc.js` (`v1.14.0` Opt-In) | `39,441 B` | `10,585 B` (`10.34 KiB`) | RFC 9380/9497 `VOPRF` + RFC 9577 unlinkable `PrivacyPassWallet` & W3C `DBSCClient` (`dbsc+jwt`) |
| `frontend/security/http_sig_content_digest.js` (`v1.14.0` Opt-In) | `43,264 B` | `11,480 B` (`11.21 KiB`) | PQ-Composite `MLDSA65-Ed25519` RFC 9421 HTTP Signatures, RFC 9530 `Content-Digest` & Trusted Types |
| `frontend/auth/prf_stepup_rar.js` (`v1.13.0` Opt-In) | `31,719 B` | `8,361 B` (`8.17 KiB`) | WebCrypto WebAuthn L3 `prf` DEK envelope vault, JCS `RAR` SHA-256 & RFC 9470 Step-Up |
| `frontend/storage/opfs_wal_sync.js` (`v1.13.0` Opt-In) | `24,395 B` | `6,439 B` (`6.29 KiB`) | `OPFS` `RGWL` CRC-32 append-only binary WAL & RFC 9162 SHA-256 Merkle root sync |
| `frontend/auth/pqc_hybrid.js` (`v1.13.0` Opt-In) | `44,868 B` | `12,318 B` (`12.03 KiB`) | Pure-ESM FIPS 204 `ML-DSA-65` NTT + Ed25519 Composite PQ JWT/JWKS & PQ-DPoP |
| `frontend/nexos/resumable_transitions.js` (`v1.13.0` Opt-In) | `39,339 B` | `10,245 B` (`10.00 KiB`) | `nxrs1` HMAC-SHA256 resumable islands, 5-strategy hydration & View Transitions |
| `frontend/auth/scim_ssf.js` (`v1.11.0` Opt-In) | `38,455 B` | `8,690 B` (`8.49 KiB`) | RFC 7643/7644 `SCIM 2.0` directory/filter/patch + `SSF`/`RISC` SET client |
| `frontend/crdt/peritext_movetree.js` (`v1.11.0` Opt-In) | `29,484 B` | `7,829 B` (`7.65 KiB`) | Fugue + Peritext rich-text spans & Kleppmann cycle-free `MoveTree` |

---

## 3.2 Unified Server/Browser `IsomorphicBladeEngine`

Templates live **once** under `resources/views/` (e.g., `resources/views/treasury/blotter.blade.html` and `resources/views/components/fx-ticket.blade.html`) and render identically to normalized DOM trees in both Go (`view.Engine` — `43.0 µs/op` warm preparsed AST) and browser JavaScript (`IsomorphicBladeEngine` — `163.9 µs/op` warm):

- **Expressive Blade Directives & Expressions**: `@extends`, `@section`/`@yield`, `@if`/`@elseif`/`@else`, `@foreach` (`$loop->index`, `$loop->first`), `<x-fx-ticket :trade="$trade" />` component slots/props, PHP/Laravel-style property access (`$user->name`), null-safe chains (`$desk->chiefDealer?->name ?? 'Unassigned'`), and sanitized CommonMark `@markdown($notes)` (blocking `javascript:`, `data:text/html`, and inline event handlers identically in Go and JS).
- **Strict Server-Only Template Fence**: Any template matching `*.server.blade.html`, `admin/*`, `emails/*`, `_private/*`, or `views.MarkServerOnly(name, true)` renders exclusively on the Go server. It is omitted from `/_view/manifest` and returns **`403 Forbidden`** on `/_view/artifacts`.
- **Atomic SHA-256 Revision Concurrency**: Every compiled browser artifact carries a content-addressed `source_revision`. If a template updates during deployment, requesting a stale `?rev=` returns `409 RAWGO_VIEW_REVISION_MISMATCH`, triggering clean manifest refresh.

---

## 3.3 Lossless `PortableMoney` & `BigInt` Wire Serialization

Standard `JSON.parse()` converts numbers above `Number.MAX_SAFE_INTEGER` ($2^{53}-1 = 9{,}007{,}199{,}254{,}740{,}991$) into rounded IEEE-754 floats—silently corrupting `int64` ledger sequence IDs, cryptographic nonces, and high-value minor-unit balances (`9007199254740993` becomes `9007199254740992`!).

RawGo's `view.EncodePortableState` (Go) and `revivePortableState` (`PortableValues.js`) preserve exact precision end-to-end:

```go
// Go Server: lossless portable state encoding
state := map[string]any{
	"settlementSeq": int64(9007199254740993),            // > 2^53 - 1
	"notional":      view.NewPortableMoney(125099, "USD", 2), // $1,250.99 (125099 cents)
	"jpyLeg":        view.NewPortableMoney(18500000, "JPY", 0), // ¥18,500,000 (0 decimals)
}
wireJSON, err := view.EncodePortableState(state)
// Wire representation:
// {
//   "jpyLeg":        {"$rawgo_type":"money","amount_minor":"18500000","currency":"JPY","scale":0},
//   "notional":      {"$rawgo_type":"money","amount_minor":"125099","currency":"USD","scale":2},
//   "settlementSeq": {"$rawgo_type":"int64","value":"9007199254740993"}
// }
```

```js
// Vanilla Browser ESM: exact BigInt & PortableMoney revival + keyed DOM hydration
import {
  hydrateIsomorphicView,
  revivePortableState,
} from '/reactive/isomorphic/hydrateBladeView.js';

const revived = revivePortableState(wireJSON);
console.assert(revived.settlementSeq === 9007199254740993n); // Exact ES2020 BigInt!
console.assert(revived.notional.amountMinor === 125099n && revived.notional.format() === 'USD 1,250.99');

const viewHandle = hydrateIsomorphicView({
  root: document.getElementById('blotter-root'),
  artifact: await (await fetch('/_view/artifacts?name=treasury/blotter')).json(),
  initialState: revived,
  expectedRevision: manifest.views['treasury/blotter'].revision,
});
```

---

## 3.4 The 5-Tier State Precedence Contract (Tiers A–E)

Interactive full-stack apps frequently suffer from race conditions where a background WebSocket broadcast overwrites an operator's half-typed input field, or an optimistic UI mutation leaves ghost data on screen after a server `409 Conflict`.

`StatePrecedenceCoordinator` (`frontend/reactive/isomorphic/StatePrecedence.js`) and `LiveReactiveAdapter` enforce a deterministic **5-Tier State Precedence Contract**:

```mermaid
flowchart TD
    Push["Incoming Server Push (serverRevision)"]
    CheckRev{"push.rev > TierA.serverRevision?"}
    Drop["Reject Stale Out-of-Order Frame"]
    TierA["Tier A: Authoritative Server State (Monotonic serverRevision)"]
    TierB["Tier B: Ephemeral Tab UI State (ui.* — drawers, active tabs, focus, cursor)"]
    TierC["Tier C: Uncommitted User Drafts (draft.* — survives stale pushes & 409 VERSION_CONFLICT)"]
    TierD["Tier D: Persisted NavCache (${sessionEpoch}|${layout}|${url} + source_revision)"]
    TierE["Tier E: Optimistic / Derived Overlay (Rolled back cleanly on 409/5xx)"]
    Render["Keyed DOM Morph (Preserves focused <input> & selectionStart/selectionEnd)"]

    Push --> CheckRev
    CheckRev -->|"No"| Drop
    CheckRev -->|"Yes"| TierA
    TierA --> TierD
    TierA & TierB & TierC & TierE --> Render
```

| Tier | Scope & Lifetime | Conflict & Security Rules |
| :--- | :--- | :--- |
| **Tier A: Authoritative Server State** | Canonical business records guarded by monotonic `serverRevision`. | Out-of-order frames (`rev <= serverRevision`) are discarded immediately. |
| **Tier B: Ephemeral Browser UI State** | Local viewport state (`ui.drawerOpen`, `ui.selectedTab`, focus/selection). | Isolated per browser tab; never transmitted as business mutations or overwritten by Tier A refreshes. |
| **Tier C: Uncommitted User Drafts** | Active form keystrokes (`draft.*`) prior to commit ACK. | **Never clobbered** by background Tier A pushes or `409 VERSION_CONFLICT`; synced across same-profile tabs via `BroadcastChannel` (`LiveTabCoordinator`) while strictly isolated across separate browser profiles/principals. |
| **Tier D: Persisted Browser / NavCache & OPFS WAL** | Cached SDSPA outlets, offline snapshots & `OPFSWALJournal` (`opfs_wal_sync.js`). | Keyed by `${sessionEpoch}\|${layout}\|${url}` and `source_revision` (plus 20-byte `RGWL` CRC-32 frames & RFC 9162 SHA-256 Merkle roots for local-first OPFS journals); wiped atomically on logout or `all_devices` session-epoch rotation so a subsequent user never flashes cached private HTML. |
| **Tier E: Optimistic / Derived Overlay** | Speculative pending mutations (`optimistic.*`). | Automatically rolled back on `409` / `422` / transport error while surfacing server conflict metadata into Tier A so the user can merge Tier C drafts safely. |

---

## 3.5 Coherent `rawgo-sdspa` Epoch-Keyed Navigation, Resumable Islands & View Transitions (`nexosjs` `v0.2.0`)

`primitives/sdspa` (`v0.2.0`) and `frontend/sdspa/index.js` (`SdspaRuntime`) upgrade standard server-rendered HTML links and forms into instant layout-preserving outlet transitions, while `primitives/nexosjs` (`v0.2.0`) and `frontend/nexos/resumable_transitions.js` (`39,339 B` raw / `10.25 KB` `gzip -9`) add zero-reexecution resumability, budget-aware selective hydration, and W3C View Transitions:

1. **Session-Epoch Cache Isolation**: `sdspa.Engine` injects `<meta name="sdspa-epoch" content="...">` derived from the authenticated principal's session epoch. Any login, privilege change, or `all_devices` revocation advances the epoch and invalidates prior Tier D outlet caches immediately.
2. **Automatic Stream & Tunnel Bypass**: `sdspa.Engine.Wrap` inspects incoming requests and response headers so `CONNECT` tunnels (RFC 9297 WebTransport), `Connection: Upgrade` handshakes (WebSocket), `text/event-stream` (SSE), and `http.Flusher.Flush()` streams bypass HTML response buffering with zero added latency.
3. **Sequence-Fenced Teardown**: Rapid back/forward or link clicks cancel superseded `AbortController` fetches in sequence order and invoke deterministic component unmount hooks so event listeners never leak.
4. **HMAC-Sealed Resumable Closures & 5-Strategy Selective Hydration (`nexosjs` `v0.2.0` + `resumable_transitions.js`)**:
   - `ResumableSnapshotCodec` seals SSR island closures into canonical `nxrs1.<payload>.<sig>` HMAC-SHA256 tokens with multi-key `kid` rotation, TTL expiry, route binding, and automatic secret-field redaction (`password`, `secret`, `token`, `private_key`), verified client-side via WebCrypto `verifyResumableSnapshotSeal` before hydration.
   - `PlanSelectiveHydration` (Go) and `ResumableIslandController` (ESM) schedule islands across `eager`, `visible` (`IntersectionObserver`), `idle` (`requestIdleCallback`), `interaction` (pointer/focus/keydown capture + deterministic replay), and `media` (`matchMedia`), automatically demoting non-critical `eager` islands when cumulative `budgetJSBytes` is exceeded.
   - `BuildViewTransitionManifest`, `SanitizeViewTransitionName`, and `ViewTransitionNavigator` coordinate `document.startViewTransition()` morphing with `prefers-reduced-motion` accessibility bypass and strict `validateDOMPatchOp` XSS filtering (blocking `<script>`, `<iframe>`, `<object>`, `on*` handlers, and `javascript:`/`vbscript:` URIs).

---

## 3.6 Heliosphere `rawgo-live`, WCAG 2.2 AA Auditing & Scientific Observatories

### Server-Authoritative `rawgo-live` Components (`primitives/live` `v0.2.0`)
`primitives/live` and `mvc/live_mvc.go` (`MVCLiveStore`) execute stateful interactive components on the Go server over WebSocket/SSE (`LiveEnvelope` v2) with crash-durable reliability:
- **Idempotent `ActionLedger` Replay**: Every client action carries a unique action ID. If a mobile or trading desk client loses TCP connectivity *after* the server commits the action to SQLite/`MVCLiveStore` but *before* receiving the WebSocket ACK, reconnecting and retrying the action returns the cached authoritative outcome (`duplicate_ignored`, `replayed: true`) with **zero double-execution**—even across a full Go server restart.
- **Continuous Principal & Room Authorization**: `AuthorizeLiveRoom` and `ValidateLivePrincipal` revalidate session epochs on active WebSocket frames, terminating revoked sessions mid-stream.

### Built-In WCAG 2.2 AA Structural Accessibility (`live.AuditComponentHTML`)
Accessibility is verified directly inside pure-Go unit tests without headless browsers via `live.AuditComponentHTML(componentID, componentName, renderedHTML)`:
- Parses HTML5 trees (properly ignoring raw-text `<script>`, `<style>`, and `<!-- comments -->`) to flag missing `<img alt>`, unlabeled `<input>`/`<select>`/`<textarea>` controls, empty interactive `<button>`/`<a>` accessible names, broken heading hierarchies, duplicate `id`s, and missing ARIA live-region roles on dynamic status alerts.

### Zero-Dependency SVG & Canvas Scientific Observatories
For operational telemetry, quantitative risk desks, and mathematical laboratories, `primitives/live` renders deterministic, zero-JS-dependency server SVG visualizations hydrated cleanly on the client:
- **Flow & Topology**: `live.RenderSankeySVG(spec)` conservation-checked multi-stage flow diagrams (e.g., multilateral FX netting compression and cash-in-transit clearing).
- **Scalar Fields & PDEs**: Marching-Squares 2D contour/isoline SVG plots (`live/magnetosphere_v11.go`) for Crandall–Lions viscosity HJB/Isaacs value surfaces $V(x,y)$ and Gaussian Process uncertainty surfaces, paired with high-density sparklines and `WorkbenchTabs` / `InspectorPopover` workbenches.
- **Interactive 11-Panel Frontier Observatory (`examples/epistemic-quant-lab`, `mvc/v1.16.0`)**: Combines `EpistemicQuantLiveComponent` (`rawgo-live`), **11 interactive SVG/Canvas panels** at `/lab/observatory` (CCHM/Univalence circle $S^1$ homotopy transport, TDA $H_0..H_2$ persistence barcodes & cellular sheaves, 2D/3D Tetrahedral DEC Hodge arbitrage curl-flow graphs, Lasry–Lions Mean-Field Game & JKO $W_2$ crowd densities, Hénon–Heiles symplectic Poincaré/Lyapunov spectra, Real-Cohesive HoTT / `PDEL` / Rough Bergomi, **Panel VII** Directed Simplicial HoTT / Büchi Lasso / Nodal LGL `DG` / `MGRIT`, **Panel VIII** Homotopy Pushouts $\Sigma\mathbf{2} \simeq S^1$ & Torus $T^2$ Mayer–Vietoris SNF torsion / Timed Automata `ExtraLUPlus` / 3D Octree `FMM` / `ETDRK4` Merton Jump-PIDE / 6D & 10D Tensor-Train `TT-ALS`, **Panel IX** `svg-hopf-spectral-petri` Synthetic Hopf Fibration $S^1 \hookrightarrow S^3 \xrightarrow{\eta} S^2$ ($H(\eta)=1$), James Reduced Product & Serre Spectral Sequence + Karp–Miller / Siphon-Trap Petri Net Atomic PvP + `canvas-amg-wenoz-sod` Ruge–Stüben `AMG` $10^4\times$ jumping-conductivity elliptic PDEs + 5th-order Borges `WENO-Z` 1D Euler Sod Shock-Tube + Faugère $F_4$ `Gröbner`, **Panel X** Freudenthal Suspension $\pi_n(S^n)\cong\mathbb{Z}$ & $\pi_4(S^3)\cong\mathbb{Z}/2\mathbb{Z}$, $K(G,n)$ & Alexander–Whitney Cup-Product Ring $H^*(\mathbb{C}P^2;\mathbb{Z})$ vs. $S^2\vee S^4$ + Knuth–Bendix Completion + Inductive/$A^*$ Process Mining + HKM `SDP` & Correlation Repair + Restarted `PDHG` + 2D MUSCL-HLLC Euler & Audusse Well-Balanced `SWE`, and **Panel XI** Alexander–Whitney Cap-Product & Poincaré Duality certifying $\mathbb{Z}$-orientable $S^n, T^2, \Sigma_2, \mathbb{C}P^2_9$ vs. $\mathbb{F}_2$-only Klein bottle $K$, Postnikov Towers $P_n X$ $k$-invariants & Cellular Whitehead Equivalence + Kearns–Vazirani/Rivest–Schapire $O(\log |w|)$ Active DFA/Mealy Learning + Infinite-State WSTS `VASS` Coverability + Safeguarded Type-II Anderson `AA-ADMM` `4.87x` + Powell-BFGS Filter-`SQP` `8.88e-15` KKT + 2D `D2Q9` BGK/MRT Lattice-Boltzmann Navier–Stokes CFD at `3.24e-13` mass conservation), plus client-side ES2020 `BigInt` conservation verifiers—all with zero external JS libraries.
