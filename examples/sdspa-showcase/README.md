# `sdspa-showcase` — Ordinary Go `net/http` Application with `rawgo-sdspa`

`examples/sdspa-showcase` demonstrates `rawgo-sdspa` (`github.com/ericsonweah/rawgo/primitives/sdspa`) integrated directly into a standard-library Go `net/http` + `html/template` application—**without RawGo MVC, `primitives/view`, or any third-party packages**.

## Capabilities Demonstrated

1. **Persistent Shell + Multi-Outlet Partial Navigation**:
   - Persistent `#global-brand` (`data-sdspa-permanent="brand"`) survives across `/`, `/catalog`, and `/incidents` navigations without full-document reloads, while updating `main` and `sidebar` outlets and `<title>`.
2. **Progressive Forms, `422` Validation & Multipart File Uploads**:
   - Submitting `/incidents` validates input on the server, returning `422 Unprocessable Entity` with accessible focus routing to `[data-sdspa-error-summary]` on error, or `303 See Other` + multipart log upload + out-of-band `#incident-badge` update on success.
3. **Keep-Alive Subtrees & Page-Specific External Assets**:
   - `/catalog` preserves client filter state via `data-sdspa-keep-alive="catalog-panel"`.
   - `/analytics` dynamically loads `/static/analytics-widget.js` on navigation and initializes client behavior cleanly.
4. **Deterministic Asset-Failure Fallback**:
   - `/broken-asset-page` references a missing `404` required script (`/static/missing-required-bundle.js`); `client.js` aborts the partial swap and falls back cleanly to standard browser navigation so the user still receives the server-rendered HTML baseline.
5. **Authentication Epoch Cache Purge & Optional SSE OOB Updates**:
   - `/login` and `/logout` rotate `X-RawGo-SPA-Epoch` and enforce `X-RawGo-SPA-Cache: no-store` on authenticated views.
   - `POST /api/broadcast-oob` pushes live HTML updates over `/_sdspa/events`.
6. **Full Non-JS Baseline**:
   - Verified in Headless Chrome 156 with `--disable-javascript` as well as `--enable-javascript`.

## Running Locally

```sh
cd examples/sdspa-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go run ./cmd/sdspa-showcase
```

## Running Tests (HTTP + Real Headless Chrome)

```sh
cd examples/sdspa-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
```
