package rpc_test

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

type QuoteRequest struct {
	Symbol   string `json:"symbol"`
	Quantity int    `json:"quantity"`
}

type QuoteResponse struct {
	Symbol     string `json:"symbol"`
	TotalCents int64  `json:"total_cents"`
	Version    string `json:"version"`
}

func ExampleServer_unaryTypedRPC() {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())

	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "trading.QuoteService",
		Method:  "GetQuote",
		Version: "v1",
	}, func(ctx context.Context, req QuoteRequest) (QuoteResponse, error) {
		info, _ := rpc.CallInfoFromContext(ctx)
		return QuoteResponse{
			Symbol:     req.Symbol,
			TotalCents: int64(req.Quantity) * 1250,
			Version:    info.NegotiatedVersion,
		}, nil
	})

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() { _ = srv.Serve(ctx, ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(ln.Addr().String()))
	defer cli.Close()

	resp, err := rpc.CallTyped[QuoteRequest, QuoteResponse](ctx, cli, "trading.QuoteService", "GetQuote", QuoteRequest{
		Symbol:   "RAWGO",
		Quantity: 4,
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Printf("%s total=%d version=%s\n", resp.Symbol, resp.TotalCents, resp.Version)
	// Output:
	// RAWGO total=5000 version=v1
}

func ExampleServer_ServeHTTP() {
	ctx := context.Background()
	srv, _ := rpc.NewServer(rpc.DefaultServerConfig())

	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service:    "ledger.AccountService",
		Method:     "Credit",
		Version:    "v1",
		Idempotent: true,
	}, func(ctx context.Context, amount int64) (int64, error) {
		return 1000 + amount, nil
	})

	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()

	cli, _ := rpc.NewClient(rpc.DefaultClientConfig(httpServer.URL))
	defer cli.Close()

	balance, err := rpc.CallTyped[int64, int64](ctx, cli, "ledger.AccountService", "Credit", 250, rpc.CallOptions{
		IdempotencyKey: "credit-op-001",
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Printf("new_balance=%d\n", balance)
	// Output:
	// new_balance=1250
}
