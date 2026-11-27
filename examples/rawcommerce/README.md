# RawCommerce — Sovereign Multi-Currency Commerce, Ledger & Fulfillment Platform

**RawCommerce** is a 100% zero-third-party-dependency full-stack commerce, double-audit ledger, and multi-currency fulfillment application built on RawGo's lean Core MVC Kernel (`github.com/ericsonweah/rawgo/mvc/core`) + **4 opt-in domain packs** (`data`, `commerce`, `observability`, `ai` = **33 active primitives**).

## Active Architecture (33 Primitives)

- **`github.com/ericsonweah/rawgo/mvc/core` (20 primitives)**: Router, HTTP/1.1+2 server, Sessions, CSRF, CSP Security Headers, Argon2id/PBKDF2 Passwords, RBAC `Gate`, Struct `Validator`, Template `Views`, `Queue`, `Scheduler`, `Events`, `Cache`, `Store`, `Config`, `DotEnv`, `JWT`, `Access`, `Observe`, `Console`.
- **`github.com/ericsonweah/rawgo/mvc/packs/data` (3 primitives)**: Pure-Go `sqlite` (`v0.3.0` WAL, `FTS5` Porter stemmer + `bm25` + `snippet`, `CREATE TRIGGER` zero-oversell & ledger audit guards, `ATTACH DATABASE` cross-DB settlement archiving), `sql` query builder, `search`.
- **`github.com/ericsonweah/rawgo/mvc/packs/commerce` (4 primitives)**: `payment` (idempotent card capture, refunds, constant-time HMAC-SHA256 webhooks), `pdf` (ISO 32000-1 `%PDF-1.7` localized invoices), `i18n` (`en-US`, `fr-FR`, `es-ES` CLDR currency formatting & bundles), `feature` (`vip-instant-rebate` progressive rollout).
- **`github.com/ericsonweah/rawgo/mvc/packs/observability` (3 primitives)**: `waf` (BPF + OWASP CRS anomaly scoring blocking `/.env` and SQLi/XSS), `telemetry` (W3C `traceparent` propagation + OTLP JSON export), `monitor` (dimensional time-series + `http_availability` SLOs).
- **`github.com/ericsonweah/rawgo/mvc/packs/ai` (3 primitives)**: `mcp` (Streamable HTTP + SSE server at `/_mcp` exposing `commerce.search_catalog`, `commerce.checkout`, `commerce.archive_settled`, `commerce.stats`, and `rawcommerce://orders/{code}`), `ai`, `vector`.

## Seeded Local Accounts

| Role | Email | Password | Capabilities |
| :--- | :--- | :--- | :--- |
| Merchant Admin (`admin`) | `merchant@rawcommerce.local` | `merchant-admin-2026` | Full storefront, catalog SKU creation, order fulfillment/refunds, feature flag toggles, `ATTACH DATABASE` settlement archive export |
| Global Buyer (`buyer`) | `buyer@rawcommerce.local` | `buyer-shop-2026` | FTS5 catalog search, multi-currency checkout (`USD`, `EUR`, `GBP`), localized PDF 1.7 invoice downloads |

## CLI Workflow

```bash
# Run built-in end-to-end self-verification (SQLite v0.3.0, WAF, OTLP, MCP, IntegrityCheck)
go run . selfcheck --json

# Launch interactive Storefront & Merchant Ledger Console on http://127.0.0.1:8090
go run . serve -addr 127.0.0.1:8090 -data-dir ./var/rawcommerce

# Execute a CLI checkout against an on-disk SQLite directory
go run . checkout -data-dir ./var/rawcommerce -sku SKU-HSM-01 -qty 1 -currency EUR

# Export settled paid orders to settlement_archive.sqlite via ATTACH DATABASE + cross-DB JOIN
go run . archive-settled -data-dir ./var/rawcommerce

# Inspect live operational telemetry & ledger counts
go run . stats -data-dir ./var/rawcommerce -json
```

## Regenerating Typed Contracts & Running Tests

```bash
(cd ../../mvc && go run ./cmd/rawgo typegen -dir ../examples/rawcommerce -pkg main -out-go ../examples/rawcommerce/contracts.gen.go -out-js ../examples/rawcommerce/static/rawcommerce-contracts.gen.js -strict)
go test -race -count=1 -v ./...
```
