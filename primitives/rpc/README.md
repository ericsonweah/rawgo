# `rawgo-rpc` (`github.com/ericsonweah/rawgo/primitives/rpc`)

`rawgo-rpc` (`package rpc`, `v0.1.0`) is RawGo's standalone, 100% zero-third-party-dependency Remote Procedure Call (RPC) primitive for Go applications and the RawGo ecosystem.

It provides ergonomic, context-aware service/method registration, versioned contracts, multiplexed binary framing (**RawGo-RPC Wire Protocol v1**), standard `net/http` `http.Handler` and HTTP client transport, in-process execution, precise deadline budget propagation, wire-level cooperative cancellation (`FrameCancel`), explicit execution outcome classification (`OutcomeNotDispatched`, `OutcomeAcknowledged`, `OutcomeUncertain`), replay-safe retries, payload-verified idempotency deduplication, client/server unary interceptor chains, TLS/mTLS peer identity verification, authentication/authorization hooks, panic containment, and cardinality-bounded observability.

---

## 1. Architectural Identity & Zero-Dependency Guarantee

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/rpc` (local pre-publication candidate; public module path pending repository owner namespace assignment).
- **Package Name**: `rpc`
- **Dependencies**: 100% Go standard library (`bufio`, `bytes`, `compress/gzip`, `context`, `crypto/ed25519`, `crypto/hmac`, `crypto/rand`, `crypto/sha256`, `crypto/subtle`, `crypto/tls`, `crypto/x509`, `encoding`, `encoding/binary`, `encoding/hex`, `encoding/json`, `encoding/pem`, `errors`, `fmt`, `hash/crc32`, `io`, `math`, `math/big`, `net`, `net/http`, `reflect`, `sort`, `strconv`, `strings`, `sync`, `sync/atomic`, `time`, `unicode/utf8`).
- **Strict Isolation**: Zero third-party packages, zero `golang.org/x/...` packages, zero CGo libraries, and zero sibling RawGo primitive imports.
- **No Side Effects on Import**: Importing `github.com/ericsonweah/rawgo/primitives/rpc` starts zero goroutines, opens zero sockets, and registers zero global services.

---

## 2. Why `rawgo-rpc` Instead of `net/rpc`?

Go's standard `net/rpc` package is frozen and lacks essential capabilities required for modern production services:
1. **`context.Context` & Deadline Propagation**: `net/rpc` handler signatures do not accept `context.Context`. `rawgo-rpc` propagates remaining microsecond timeout budgets (`TimeoutMicros`) across the wire (immune to wall-clock skew), subtracts client dial and server queue wait times before handler entry, and transmits cooperative `FrameCancel` frames when callers cancel in-flight calls.
2. **Explicit Contract Exposure & Pre-Serve Validation**: `net/rpc` uses reflection over all exported methods of a struct. `rawgo-rpc` exposes only explicitly registered `(Service, Method, Version)` contracts and validates that request/response types are serializable at registration time (`ErrInvalidContractType`).
3. **Structured Error Taxonomy & Uncertain Outcome Classification**: `net/rpc` returns flat error strings. `rawgo-rpc` provides 16 machine-readable `ErrorCode` categories, `errors.Is`/`errors.As` compatibility, and explicit `CallOutcome` tracking (`OutcomeNotDispatched`, `OutcomeAcknowledged`, `OutcomeUncertain` / `ErrUncertainOutcome`).
4. **Bounded Pre-Allocation Parsing**: Every frame length (`HeaderBlockLen`, `PayloadLen`, and `DecompressGzipBounded`) is validated against `Limits` before memory allocation.

---

## 3. Quick Start (Standalone)

```go
package main

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

type CreateOrderReq struct {
	CustomerID string `json:"customer_id"`
	SKU        string `json:"sku"`
	Quantity   int    `json:"quantity"`
}

type CreateOrderResp struct {
	OrderID    string `json:"order_id"`
	TotalCents int64  `json:"total_cents"`
}

func main() {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())

	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service:    "orders.OrderService",
		Method:     "CreateOrder",
		Version:    "v1",
		Idempotent: true,
	}, func(ctx context.Context, req CreateOrderReq) (CreateOrderResp, error) {
		return CreateOrderResp{
			OrderID:    "ORD-" + req.CustomerID,
			TotalCents: int64(req.Quantity) * 1500,
		}, nil
	})

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go srv.Serve(ctx, ln)
	defer func() {
		shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(ln.Addr().String()))
	defer cli.Close()

	resp, err := rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "cust-42",
		SKU:        "PRO-PLAN",
		Quantity:   2,
	}, rpc.CallOptions{IdempotencyKey: "order-req-001"})
	if err != nil {
		panic(err)
	}
	fmt.Printf("Order=%s Total=%d\n", resp.OrderID, resp.TotalCents)
}
```

---

## 4. Transports, Codecs & Lifecycle Reference

| Capability | API / Type | Behavior |
| :--- | :--- | :--- |
| **Multiplexed Binary Transport** | `Server.ListenAndServe`, `Server.Serve`, `NewClient(DefaultClientConfig("host:port"))` | 36-byte big-endian header + `HeaderBlock` + `Payload` + CRC-32C (Castagnoli). Full-duplex multiplexing over pooled TCP, TLS, or Unix domain sockets (`unix:///path`). |
| **HTTP/1.1 & HTTP/2 Transport** | `Server.ServeHTTP` (`http.Handler`), `NewClient(DefaultClientConfig("https://host"))` | `POST <HTTPBasePath>/<Service>/<Method>` with `X-Rawgo-Rpc-*` headers and `OriginPolicy` browser protection. |
| **In-Process Direct Transport** | `Server.CallLocal`, `CallLocalTyped`, `NewInProcessClient(srv)` | Zero-socket in-process execution through the full contract, auth, bulkhead, deadline, idempotency, and interceptor pipeline. |
| **Versioned Contracts** | `MethodSpec{Version: "v1.2", MinCompatibleVersion: "v1.0", Deprecated: true}` | Exact + compatible minor-version resolution within major line; side-by-side major versions (`v1`, `v2`); deterministic `CodeUnsupportedVersion` with `SupportedVersions`. |
| **Deadlines & Cancellation** | `ComputeRemainingMicros`, `FrameCancel`, `IgnoredCancelGracePeriod` | Propagates remaining microsecond budget; subtracts dial & queue wait times; sends `FrameCancel` on caller cancellation; holds admission slot until stubborn handlers actually exit. |
| **Execution Outcomes & Retries** | `OutcomeNotDispatched`, `OutcomeAcknowledged`, `OutcomeUncertain`, `RetryPolicy` | Automatic retries disabled by default (`DisabledRetryPolicy()`). Non-idempotent calls with `OutcomeUncertain` (`ErrUncertainOutcome`) are **never** replayed. |
| **Idempotency Engine** | `MemoryIdempotencyStore`, `IdempotencyStore` | Scoped by `(CallerID, Service, Method, Version, IdempotencyKey)`. Detects payload SHA-256 conflicts (`ErrIdempotencyConflict`) and coalesces concurrent duplicates. |

---

## 5. Companion Documentation

- [Wire Protocol Specification (`WIRE_SPECIFICATION.md`)](./WIRE_SPECIFICATION.md)
- [Security & Boundary Hardening (`SECURITY.md`)](./SECURITY.md)
- [Performance & Benchmarks (`PERFORMANCE.md`)](./PERFORMANCE.md)
- [Origin & Provenance (`ORIGIN_AND_PROVENANCE.md`)](./ORIGIN_AND_PROVENANCE.md)
- [Publication Checklist (`PUBLICATION_CHECKLIST.md`)](./PUBLICATION_CHECKLIST.md)
- [Changelog (`CHANGELOG.md`)](./CHANGELOG.md)

---

## 6. Verification Commands

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go vet ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -fuzz=^FuzzReadWireFrame$ -fuzztime=2s ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem -run=^$ ./...
```
