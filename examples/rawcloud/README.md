# RawCloud — Sovereign Zero-Trust Cloud Control Plane

`examples/rawcloud` is RawGo's flagship **41-primitive full-stack control plane**, composing the lean [`github.com/ericsonweah/rawgo/mvc/core`](../../mvc/core) kernel with **all 6 opt-in domain packs** (`data`, `ai`, `protocol`, `ops`, `observability`, `commerce`) and **100% zero third-party dependencies** across Go and Vanilla Web ES Modules.

## Active Architecture (41 Primitives, Zero Root `mvc` Import)

| Layer / Domain Pack | Active Primitives | Capabilities in RawCloud |
|---|---|---|
| `mvc/core` (20) | `config`, `dotenv`, `observe`, `security`, `hash`, `jwt`, `auth`, `access`, `session`, `validation`, `router`, `http`, `store`, `cache`, `view`, `assets`, `event`, `queue`, `scheduler`, `console` | Masked CSRF, Argon2id/scrypt auth, Gate RBAC (`sre-admin` vs `auditor`), SSR views, strict CSP (`script-src 'self'`) |
| `mvc/packs/data` (3) | `sqlite` (`v0.3.0`), `sql`, `search` | Pure-Go SQLite3 WAL, `runbooks_fts` FTS5 (`bm25` + `<mark>` `snippet` + Porter stemmer), 4 SQL triggers (`RAISE(ABORT)` immutability + KEK audit), `ATTACH DATABASE` cold compliance archive |
| `mvc/packs/ai` (3) | `ai`, `mcp`, `vector` | HNSW cosine similarity hybrid RRF fusion + Streamable HTTP `/_mcp` SRE tools (`cloud.rotate_secret`, `cloud.advance_rollout`, `cloud.search_runbooks`, `cloud.snapshot_compliance`) |
| `mvc/packs/protocol` (4) | `quic` (`v0.2.0`), `ws`, `rpc`, `unified` | TLS 1.3 QUIC HTTP/3 + Extended CONNECT WebTransport `/wt/events` live streams & datagrams, typed RPC `/_rpc` (`cloud.ControlPlane/GetStats`) |
| `mvc/packs/ops` (4) | `vault`, `deploy`, `pm`, `acme` | GF(2^8) Shamir Vault KMS envelope encryption & KEK rotation (`default-ops-kek`), OCI layers & immutable release staging, Blue-Green/Canary rollouts, RFC 8555 ACME PKI |
| `mvc/packs/observability` (3) | `waf`, `telemetry`, `monitor` | Edge eBPF WAF (`403` on `/.env` and `/.git/config`), W3C `traceparent` spans, OTLP JSON export (`/_packs/observability/traces/otlp`), `http_availability` SLO burn-rate tracking |
| `mvc/packs/commerce` (4) | `feature`, `pdf`, `i18n`, `payment` | `zero-trust-canary-gate` progressive rollout flag, BCP 47 `i18n` formatting, deterministic payment ledger anchor, downloadable ISO 32000-1 `%PDF-1.7` SOC2 Compliance Attestation (`GET /compliance/attestation.pdf`) |

## Seeded Local Accounts

- **SRE Administrator (`sre-admin`)**: `sre@rawcloud.local` / `sre-admin-2026`
- **SOC2 Compliance Auditor (`auditor` read-only)**: `auditor@rawcloud.local` / `auditor-ro-2026`

## Quick Verification & CLI Commands

```bash
cd examples/rawcloud

# Run full race-enabled verification suite across all 6 domain packs & SQLite v0.3.0
go test -race -v -count=1 ./...

# Execute built-in end-to-end self-check (HTTP/1.1 + WAF + MCP + RPC + PDF 1.7 + HTTP/3 WebTransport + SQLite InspectFile)
go run . selfcheck --json

# Rotate Vault KMS KEK & re-wrap secret envelope (triggers trg_secrets_rotation_audit in SQLite)
go run . rotate-secret -data-dir ./var/rawcloud -name prod-postgres-dsn

# Snapshot immutable compliance ledger into cold_compliance.sqlite via ATTACH DATABASE + cross-DB JOIN check
go run . snapshot-compliance -data-dir ./var/rawcloud

# Inspect control-plane stats
go run . stats -data-dir ./var/rawcloud -json

# Start interactive Sovereign Control Plane server (HTTP/1.1 + TLS 1.3 HTTP/3 + WebTransport)
go run . serve -addr 127.0.0.1:8096 -data-dir ./var/rawcloud
```
