# RawDesk — AI-Native Issue & Knowledge Workspace (`mvc/core`)

`github.com/ericsonweah/rawgo/examples/rawdesk` is a reference full-stack application built on RawGo's lean **`mvc/core`** kernel (`20` foundational primitives) plus all three opt-in domain packs (`30` active primitives total, vs. `292` in kitchen-sink `github.com/ericsonweah/rawgo/mvc`):

- **`github.com/ericsonweah/rawgo/mvc/packs/data`** — Pure-Go `sqlite` (`rawgo-sqlite` file-format 3 B-Tree + rollback journal), `sql` query builder (`deskSQLiteDialect`), and `search` (`BM25F` + positional phrase slop + Reciprocal Rank Fusion).
- **`github.com/ericsonweah/rawgo/mvc/packs/ai`** — Deterministic `ai` synthesis, `vector` (`16`-dim HNSW Cosine nearest-neighbor index), and Streamable HTTP + SSE **`mcp`** (`/_mcp`) exposing typed tools (`desk.search_kb`, `desk.create_ticket`, `desk.triage_ticket`, `desk.list_tickets`), RFC 6570 resource templates (`rawdesk://tickets/{code}`, `rawdesk://kb/{code}`), and prompt `triage-incident`.
- **`github.com/ericsonweah/rawgo/mvc/packs/protocol`** — Wire-standard TLS 1.3 **`quic` `v0.2.0`** HTTP/3 & Extended `CONNECT` WebTransport UDP datagrams (`/wt/live`), `rpc` (`/_rpc`), `ws`, and `unified`.
- **Compiler & Language Tooling DX** — Ahead-of-time Go + Vanilla JS ESM `@typedef` contracts generated via `rawgo typegen --strict` (`contracts.gen.go` + `static/rawdesk-contracts.gen.js`), plus zero-diagnostic template/route/`.env.example` validation via `primitives/lsp`.

## Seeded Local Accounts

| Role | Email | Password | Capabilities |
| :--- | :--- | :--- | :--- |
| **Admin / SRE Agent** | `ada@rawdesk.local` | `ada-admin-2026` | Create/triage/resolve tickets, publish KB runbooks, view audit trail |
| **Requester** | `linus@rawdesk.local` | `linus-req-2026` | Create tickets, run hybrid BM25F + HNSW search (`403` on resolve/publish) |

## Quick Commands

```sh
# 1. Run end-to-end self-check (SQLite + Queue AI RAG Triage + MCP + HTTP/3 UDP)
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go run . selfcheck

# 2. Start interactive web UI + MCP (/ _mcp) + TLS 1.3 HTTP/3 UDP listener
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go run . serve -addr 127.0.0.1:8094

# 3. Regenerate Go & Vanilla JS JSDoc contracts with strict template-route validation
(cd ../../mvc && GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go run ./cmd/rawgo typegen \
  -dir ../examples/rawdesk -pkg main \
  -out-go ../examples/rawdesk/contracts.gen.go \
  -out-js ../examples/rawdesk/static/rawdesk-contracts.gen.js \
  -strict)

# 4. Run full race-enabled test suite (CSRF, RBAC, Queue RAG, SSE, MCP, HTTP/3, SQLite3 CLI, LSP)
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -race -count=1 -v ./...
```
