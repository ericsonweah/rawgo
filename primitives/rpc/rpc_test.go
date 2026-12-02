package rpc_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

type CreateOrderReq struct {
	CustomerID string `json:"customer_id"`
	SKU        string `json:"sku"`
	Quantity   int    `json:"quantity"`
	CouponCode string `json:"coupon_code,omitempty"` // Additive field in v1.1+
}

func (r CreateOrderReq) Validate() error {
	if strings.TrimSpace(r.CustomerID) == "" {
		return errors.New("customer_id is required")
	}
	if strings.TrimSpace(r.SKU) == "" {
		return errors.New("sku is required")
	}
	if r.Quantity <= 0 {
		return errors.New("quantity must be > 0")
	}
	return nil
}

type CreateOrderResp struct {
	OrderID           string `json:"order_id"`
	TotalCents        int64  `json:"total_cents"`
	AppliedDiscount   int64  `json:"applied_discount,omitempty"`
	HandledByVersion  string `json:"handled_by_version"`
}

func startTestFrameServer(t *testing.T, cfg rpc.ServerConfig, setup func(s *rpc.Server)) (*rpc.Server, string) {
	t.Helper()
	srv, err := rpc.NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if setup != nil {
		setup(srv)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
		<-done
	})
	return srv, ln.Addr().String()
}

// ----------------------------------------------------------------------------
// 1. Registration, Validation, Versioned Contracts & Interceptors
// ----------------------------------------------------------------------------

func TestRegistrationValidationAndVersionedContracts(t *testing.T) {
	reg := rpc.NewRegistry()

	// Invalid service/method/version names must be rejected
	if err := rpc.RegisterMethod(reg, rpc.MethodSpec{Service: "bad/slash", Method: "M"}, func(ctx context.Context, r CreateOrderReq) (CreateOrderResp, error) {
		return CreateOrderResp{}, nil
	}); !errors.Is(err, rpc.ErrInvalidRegistration) {
		t.Fatalf("expected ErrInvalidRegistration for slash in service, got %v", err)
	}
	if err := rpc.RegisterMethod(reg, rpc.MethodSpec{Service: "orders.OrderService", Method: "CreateOrder", Version: "1.0"}, func(ctx context.Context, r CreateOrderReq) (CreateOrderResp, error) {
		return CreateOrderResp{}, nil
	}); !errors.Is(err, rpc.ErrInvalidRegistration) {
		t.Fatalf("expected ErrInvalidRegistration for version without 'v', got %v", err)
	}

	// Unsupported Go contract type (struct containing a channel) must be rejected BEFORE serving
	type BadChanReq struct {
		Ch chan int `json:"ch"`
	}
	if err := rpc.RegisterMethod(reg, rpc.MethodSpec{Service: "orders.OrderService", Method: "BadChan"}, func(ctx context.Context, r BadChanReq) (CreateOrderResp, error) {
		return CreateOrderResp{}, nil
	}); !errors.Is(err, rpc.ErrInvalidContractType) {
		t.Fatalf("expected ErrInvalidContractType for struct with chan field, got %v", err)
	}

	// Register v1.2 with MinCompatibleVersion v1.0 (covers v1, v1.0, v1.1, v1.2) and deprecated notice
	err := rpc.RegisterMethod(reg, rpc.MethodSpec{
		Service:              "orders.OrderService",
		Method:               "CreateOrder",
		Version:              "v1.2",
		MinCompatibleVersion: "v1.0",
		Deprecated:           true,
		DeprecationNotice:    "migrate to v2 by 2027-01-01",
	}, func(ctx context.Context, req CreateOrderReq) (CreateOrderResp, error) {
		info, _ := rpc.CallInfoFromContext(ctx)
		_ = rpc.SetResponseHeader(ctx, "x-custom-stage", "v1-compat")
		discount := int64(0)
		if req.CouponCode == "SAVE10" {
			discount = 100
		}
		return CreateOrderResp{
			OrderID:          "ORD-V1-" + req.CustomerID,
			TotalCents:       int64(req.Quantity)*1000 - discount,
			AppliedDiscount:  discount,
			HandledByVersion: info.NegotiatedVersion + " (requested " + info.RequestedVersion + ")",
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterMethod v1.2: %v", err)
	}

	// Duplicate registration on overlapping compatible version ("v1.1") must fail with ErrDuplicateMethod
	err = rpc.RegisterMethod(reg, rpc.MethodSpec{
		Service: "orders.OrderService",
		Method:  "CreateOrder",
		Version: "v1.1",
	}, func(ctx context.Context, req CreateOrderReq) (CreateOrderResp, error) {
		return CreateOrderResp{}, nil
	})
	if !errors.Is(err, rpc.ErrDuplicateMethod) {
		t.Fatalf("expected ErrDuplicateMethod on overlapping version v1.1, got %v", err)
	}

	// Register breaking major version v2
	err = rpc.RegisterMethod(reg, rpc.MethodSpec{
		Service: "orders.OrderService",
		Method:  "CreateOrder",
		Version: "v2",
	}, func(ctx context.Context, req CreateOrderReq) (CreateOrderResp, error) {
		return CreateOrderResp{
			OrderID:          "ORD-V2-" + req.CustomerID,
			TotalCents:       int64(req.Quantity) * 950,
			HandledByVersion: "v2",
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterMethod v2: %v", err)
	}

	// Freeze registry and verify subsequent registrations fail with ErrRegistrationFrozen
	reg.Freeze()
	if err := rpc.RegisterMethod(reg, rpc.MethodSpec{Service: "orders.OrderService", Method: "CancelOrder"}, func(ctx context.Context, r CreateOrderReq) (CreateOrderResp, error) {
		return CreateOrderResp{}, nil
	}); !errors.Is(err, rpc.ErrRegistrationFrozen) {
		t.Fatalf("expected ErrRegistrationFrozen, got %v", err)
	}

	// Verify interceptor ordering (C1 -> C2 -> S1 -> S2 -> Handler -> S2 -> S1 -> C2 -> C1)
	var traceMu sync.Mutex
	var order []string
	recordStep := func(s string) {
		traceMu.Lock()
		order = append(order, s)
		traceMu.Unlock()
	}

	srvCfg := rpc.DefaultServerConfig()
	srvCfg.Registry = reg
	srvCfg.Interceptors = []rpc.UnaryServerInterceptor{
		func(ctx context.Context, call *rpc.InboundCall, next rpc.UnaryServerHandler) (*rpc.OutboundResponse, error) {
			recordStep("S1:pre")
			resp, err := next(ctx, call)
			recordStep("S1:post")
			return resp, err
		},
		func(ctx context.Context, call *rpc.InboundCall, next rpc.UnaryServerHandler) (*rpc.OutboundResponse, error) {
			recordStep("S2:pre")
			resp, err := next(ctx, call)
			recordStep("S2:post")
			return resp, err
		},
	}

	_, addr := startTestFrameServer(t, srvCfg, nil)

	cliCfg := rpc.DefaultClientConfig(addr)
	cliCfg.Interceptors = []rpc.UnaryClientInterceptor{
		func(ctx context.Context, call *rpc.OutboundCall, next rpc.UnaryClientInvoker) (*rpc.InboundResponse, error) {
			recordStep("C1:pre")
			resp, err := next(ctx, call)
			recordStep("C1:post")
			return resp, err
		},
		func(ctx context.Context, call *rpc.OutboundCall, next rpc.UnaryClientInvoker) (*rpc.InboundResponse, error) {
			recordStep("C2:pre")
			resp, err := next(ctx, call)
			recordStep("C2:post")
			return resp, err
		},
	}
	cli, err := rpc.NewClient(cliCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	// 1. Call requesting "v1.0" (negotiates to "v1.2" and carries deprecation metadata)
	ctx := context.Background()
	rawResp, err := cli.Invoke(ctx, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "cust-42",
		SKU:        "PRO-PLAN",
		Quantity:   2,
		CouponCode: "SAVE10",
	}, rpc.CallOptions{Version: "v1.0", CompressGzip: true})
	if err != nil {
		t.Fatalf("Invoke v1.0: %v", err)
	}
	if rawResp.NegotiatedVersion != "v1.2" {
		t.Fatalf("expected NegotiatedVersion=v1.2, got %q", rawResp.NegotiatedVersion)
	}
	if !rawResp.Deprecated || rawResp.DeprecationNotice != "migrate to v2 by 2027-01-01" {
		t.Fatalf("expected deprecation metadata, got deprecated=%v notice=%q", rawResp.Deprecated, rawResp.DeprecationNotice)
	}
	if rawResp.Metadata["x-custom-stage"] != "v1-compat" {
		t.Fatalf("expected response metadata x-custom-stage=v1-compat, got %+v", rawResp.Metadata)
	}

	wantOrder := "C1:pre,C2:pre,S1:pre,S2:pre,S2:post,S1:post,C2:post,C1:post"
	if got := strings.Join(order, ","); got != wantOrder {
		t.Fatalf("interceptor order mismatch: got %q, want %q", got, wantOrder)
	}

	// 2. Call requesting "v2"
	v2Resp, err := rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "cust-99",
		SKU:        "PRO-PLAN",
		Quantity:   3,
	}, rpc.CallOptions{Version: "v2"})
	if err != nil {
		t.Fatalf("CallTyped v2: %v", err)
	}
	if v2Resp.OrderID != "ORD-V2-cust-99" || v2Resp.TotalCents != 2850 {
		t.Fatalf("unexpected v2 response: %+v", v2Resp)
	}

	// 3. Call requesting unsupported version "v9" -> deterministic CodeUnsupportedVersion + SupportedVersions
	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "cust-99",
		SKU:        "PRO-PLAN",
		Quantity:   1,
	}, rpc.CallOptions{Version: "v9"})
	if !errors.Is(err, rpc.ErrUnsupportedVersion) || !rpc.IsNotDispatched(err) {
		t.Fatalf("expected ErrUnsupportedVersion + OutcomeNotDispatched, got %v", err)
	}
	var rpcErr *rpc.RPCError
	if !errors.As(err, &rpcErr) || len(rpcErr.SupportedVersions) == 0 {
		t.Fatalf("expected SupportedVersions on RPCError, got %+v", rpcErr)
	}

	// 4. Call requesting unknown method -> CodeUnknownMethod
	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "orders.OrderService", "NonExistent", CreateOrderReq{
		CustomerID: "cust-99",
		SKU:        "PRO-PLAN",
		Quantity:   1,
	})
	if !errors.Is(err, rpc.ErrUnknownMethod) || !rpc.IsNotDispatched(err) {
		t.Fatalf("expected ErrUnknownMethod + OutcomeNotDispatched, got %v", err)
	}

	// 5. Validation error -> CodeInvalidArgument
	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "",
		SKU:        "PRO-PLAN",
		Quantity:   0,
	})
	if !errors.Is(err, rpc.ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid request, got %v", err)
	}
}

// ----------------------------------------------------------------------------
// 2. Cancellation, Deadlines, Ignored Cancellation & Uncertain Outcomes
// ----------------------------------------------------------------------------

func TestCancellationDeadlinesIgnoredCancelAndUncertainOutcomes(t *testing.T) {
	var handlerStarted atomic.Int32
	var handlerObservedCancel atomic.Int32
	stubbornRelease := make(chan struct{})

	srvCfg := rpc.DefaultServerConfig()
	srvCfg.Limits.MaxConcurrentCalls = 2
	srvCfg.Limits.MaxAdmissionQueue = 1
	srvCfg.Limits.MaxAdmissionWait = 80 * time.Millisecond
	srvCfg.IgnoredCancelGracePeriod = 30 * time.Millisecond
	srvCfg.WriteEarlyCancelResponse = true

	srv, addr := startTestFrameServer(t, srvCfg, func(s *rpc.Server) {
		// Cooperative handler that respects ctx.Done()
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service: "work.Worker",
			Method:  "CooperativeSleep",
		}, func(ctx context.Context, sleepMs int) (string, error) {
			handlerStarted.Add(1)
			select {
			case <-time.After(time.Duration(sleepMs) * time.Millisecond):
				return "completed", nil
			case <-ctx.Done():
				handlerObservedCancel.Add(1)
				return "", ctx.Err()
			}
		})

		// Stubborn handler that ignores ctx.Done() until stubbornRelease is closed
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service: "work.Worker",
			Method:  "StubbornWork",
		}, func(ctx context.Context, _ int) (string, error) {
			<-stubbornRelease
			return "stubborn_done", nil
		})
	})

	cli, err := rpc.NewClient(rpc.DefaultClientConfig(addr))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	// Case A: Caller context already canceled BEFORE dispatch -> OutcomeNotDispatched
	preCanceledCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	_, err = rpc.CallTyped[int, string](preCanceledCtx, cli, "work.Worker", "CooperativeSleep", 10)
	if !errors.Is(err, rpc.ErrCanceled) || !errors.Is(err, context.Canceled) || !rpc.IsNotDispatched(err) {
		t.Fatalf("expected pre-canceled call to return ErrCanceled + OutcomeNotDispatched, got %v (outcome=%s)", err, rpc.OutcomeOf(err))
	}
	if handlerStarted.Load() != 0 {
		t.Fatalf("handler must not execute when caller context is already canceled")
	}

	// Case B: Caller cancels while handler is executing -> FrameCancel propagated to server,
	// sibling concurrent calls on the SAME connection succeed without interference, and
	// canceled call reports OutcomeUncertain!
	cancelCtx, cancelFn := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancelFn()
	}()
	siblingDone := make(chan error, 1)
	go func() {
		res, sErr := rpc.CallTyped[int, string](context.Background(), cli, "work.Worker", "CooperativeSleep", 60)
		if sErr == nil && res != "completed" {
			sErr = fmt.Errorf("unexpected sibling result %q", res)
		}
		siblingDone <- sErr
	}()

	_, err = rpc.CallTyped[int, string](cancelCtx, cli, "work.Worker", "CooperativeSleep", 500)
	if !errors.Is(err, rpc.ErrCanceled) || !errors.Is(err, rpc.ErrUncertainOutcome) || !rpc.IsUncertainOutcome(err) {
		t.Fatalf("expected in-flight canceled call to return ErrCanceled + ErrUncertainOutcome, got %v", err)
	}
	if sErr := <-siblingDone; sErr != nil {
		t.Fatalf("sibling concurrent call on shared connection failed: %v", sErr)
	}

	// Wait briefly for FrameCancel to arrive at server and wake CooperativeSleep
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && handlerObservedCancel.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if handlerObservedCancel.Load() == 0 {
		t.Fatalf("expected server handler to observe remote context cancellation via FrameCancel")
	}
	if srv.Metrics().Snapshot().RemoteCancelsReceived == 0 {
		t.Fatalf("expected ServerMetrics.RemoteCancelsReceived > 0")
	}

	// Case C: Handler ignores cancellation -> Server returns early timeout response, increments
	// IgnoredCancelHandlers, and KEEPS the admission concurrency slot occupied until handler exits!
	shortCtx1, cancel1 := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel1()
	_, err1 := rpc.CallTyped[int, string](shortCtx1, cli, "work.Worker", "StubbornWork", 1)
	if !errors.Is(err1, rpc.ErrDeadlineExceeded) {
		t.Fatalf("expected ErrDeadlineExceeded on StubbornWork 1, got %v", err1)
	}

	shortCtx2, cancel2 := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel2()
	_, err2 := rpc.CallTyped[int, string](shortCtx2, cli, "work.Worker", "StubbornWork", 2)
	if !errors.Is(err2, rpc.ErrDeadlineExceeded) {
		t.Fatalf("expected ErrDeadlineExceeded on StubbornWork 2, got %v", err2)
	}

	// Wait for server IgnoredCancelGracePeriod so IgnoredCancelHandlers is recorded
	time.Sleep(50 * time.Millisecond)
	snap := srv.Metrics().Snapshot()
	if snap.ActiveHandlers != 2 {
		t.Fatalf("expected ActiveHandlers=2 while 2 stubborn handlers are still running, got %d", snap.ActiveHandlers)
	}
	if snap.IgnoredCancelHandlers == 0 {
		t.Fatalf("expected IgnoredCancelHandlers > 0, got 0")
	}

	// Because MaxConcurrentCalls=2 and both stubborn handlers still hold their admission slots,
	// a new call whose timeout is shorter than admission wait must fail with CodeResourceExhausted / CodeDeadlineExceeded (OutcomeNotDispatched)!
	_, errBlocked := rpc.CallTyped[int, string](context.Background(), cli, "work.Worker", "CooperativeSleep", 5)
	if !errors.Is(errBlocked, rpc.ErrResourceExhausted) && !errors.Is(errBlocked, rpc.ErrDeadlineExceeded) {
		t.Fatalf("expected overload/admission rejection while stubborn handlers occupy slots, got %v", errBlocked)
	}
	if !rpc.IsNotDispatched(errBlocked) {
		t.Fatalf("expected rejected call to report OutcomeNotDispatched, got %s", rpc.OutcomeOf(errBlocked))
	}

	// Now release the stubborn handlers and verify ActiveHandlers returns to 0 and new calls succeed!
	close(stubbornRelease)
	deadline = time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && srv.Metrics().Snapshot().ActiveHandlers != 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := srv.Metrics().Snapshot().ActiveHandlers; got != 0 {
		t.Fatalf("expected ActiveHandlers=0 after stubborn handlers exit, got %d", got)
	}
	res, err := rpc.CallTyped[int, string](context.Background(), cli, "work.Worker", "CooperativeSleep", 5)
	if err != nil || res != "completed" {
		t.Fatalf("expected call after stubborn release to succeed, got res=%q err=%v", res, err)
	}
}

// ----------------------------------------------------------------------------
// 3. Disconnect After Dispatch, Safe Retry Semantics & Idempotency Engine
// ----------------------------------------------------------------------------

func TestDisconnectUncertainOutcomeSafeRetriesAndIdempotency(t *testing.T) {
	// 1. Server that drops the TCP connection right after receiving the first request frame
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer rawLn.Close()

	var dropCount atomic.Int32
	go func() {
		for {
			conn, aerr := rawLn.Accept()
			if aerr != nil {
				return
			}
			dropCount.Add(1)
			go func(c net.Conn) {
				_, _ = rpc.ReadWireFrame(c, rpc.DefaultLimits(), 4<<20)
				_ = c.Close() // Abruptly close socket after reading request without sending response!
			}(conn)
		}
	}()

	// Configure client with RetryPolicy enabled, and verify a NON-IDEMPOTENT call is NEVER retried on uncertain disconnect!
	cliCfg := rpc.DefaultClientConfig(rawLn.Addr().String())
	cliCfg.RetryPolicy = rpc.DefaultIdempotentRetryPolicy()
	dropCli, err := rpc.NewClient(cliCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer dropCli.Close()

	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](context.Background(), dropCli, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "cust-1",
		SKU:        "ITEM-1",
		Quantity:   1,
	}, rpc.CallOptions{Idempotent: false})
	if !rpc.IsUncertainOutcome(err) || !errors.Is(err, rpc.ErrUncertainOutcome) {
		t.Fatalf("expected ErrUncertainOutcome on connection drop after dispatch, got %v", err)
	}
	if dropCount.Load() != 1 {
		t.Fatalf("non-idempotent uncertain call MUST NOT be retried; expected 1 attempt, got %d", dropCount.Load())
	}

	// 2. Now test Server Idempotency Engine: deduplication, payload conflict, and concurrent coalescing
	var executionCount atomic.Int32
	inFlightBarrier := make(chan struct{})

	_, srvAddr := startTestFrameServer(t, rpc.DefaultServerConfig(), func(s *rpc.Server) {
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service:    "payments.PaymentService",
			Method:     "ChargeCard",
			Idempotent: true,
		}, func(ctx context.Context, req CreateOrderReq) (CreateOrderResp, error) {
			if req.CouponCode == "HOLD" {
				<-inFlightBarrier
			}
			seq := executionCount.Add(1)
			return CreateOrderResp{
				OrderID:          fmt.Sprintf("CHG-%d", seq),
				TotalCents:       int64(req.Quantity) * 500,
				HandledByVersion: "v1",
			}, nil
		})
	})

	cli, err := rpc.NewClient(rpc.DefaultClientConfig(srvAddr))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	ctx := context.Background()
	reqA := CreateOrderReq{CustomerID: "c1", SKU: "PRO", Quantity: 2}

	// First execution with IdempotencyKey "idem-key-100"
	resp1, err := rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "payments.PaymentService", "ChargeCard", reqA, rpc.CallOptions{
		IdempotencyKey: "idem-key-100",
	})
	if err != nil {
		t.Fatalf("first ChargeCard failed: %v", err)
	}

	// Second execution with SAME IdempotencyKey and SAME payload -> replayed without re-running handler
	rawReplay, err := cli.Invoke(ctx, "payments.PaymentService", "ChargeCard", reqA, rpc.CallOptions{
		IdempotencyKey: "idem-key-100",
	})
	if err != nil {
		t.Fatalf("replay ChargeCard failed: %v", err)
	}
	if rawReplay.Metadata[rpc.MetaKeyIdempotentReplay] != "true" {
		t.Fatalf("expected rpc-idempotent-replayed=true header on replay, got %+v", rawReplay.Metadata)
	}
	if executionCount.Load() != 1 {
		t.Fatalf("expected handler executionCount=1 after idempotent replay, got %d", executionCount.Load())
	}
	var resp2 CreateOrderResp
	_ = json.Unmarshal(rawReplay.RawPayload, &resp2)
	if resp2.OrderID != resp1.OrderID {
		t.Fatalf("replayed OrderID=%q does not match original %q", resp2.OrderID, resp1.OrderID)
	}

	// Third call with SAME IdempotencyKey "idem-key-100" but DIFFERENT payload -> ErrIdempotencyConflict!
	reqDifferent := CreateOrderReq{CustomerID: "c1", SKU: "PRO", Quantity: 99}
	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "payments.PaymentService", "ChargeCard", reqDifferent, rpc.CallOptions{
		IdempotencyKey: "idem-key-100",
	})
	if !errors.Is(err, rpc.ErrConflict) || !errors.Is(err, rpc.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrConflict + ErrIdempotencyConflict on payload mismatch, got %v", err)
	}

	// Concurrent duplicate calls with the same IdempotencyKey ("idem-concurrent-1") coalesce onto 1 execution!
	reqHold := CreateOrderReq{CustomerID: "c2", SKU: "ENT", Quantity: 4, CouponCode: "HOLD"}
	var wg sync.WaitGroup
	results := make([]CreateOrderResp, 4)
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = rpc.CallTyped[CreateOrderReq, CreateOrderResp](ctx, cli, "payments.PaymentService", "ChargeCard", reqHold, rpc.CallOptions{
				IdempotencyKey: "idem-concurrent-1",
			})
		}(i)
	}
	time.Sleep(30 * time.Millisecond)
	close(inFlightBarrier)
	wg.Wait()

	for i := 0; i < 4; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent coalesced call %d failed: %v", i, errs[i])
		}
		if results[i].OrderID != "CHG-2" {
			t.Fatalf("expected all coalesced callers to receive CHG-2, caller %d got %q", i, results[i].OrderID)
		}
	}
	if executionCount.Load() != 2 {
		t.Fatalf("expected total handler executions=2 after 4 concurrent duplicates, got %d", executionCount.Load())
	}
}

// ----------------------------------------------------------------------------
// 4. Independent Wire-Protocol Peer Interoperability, Late Responses & Faults
// ----------------------------------------------------------------------------

func TestIndependentWirePeerInteroperabilityAndProtocolFaults(t *testing.T) {
	srv, addr := startTestFrameServer(t, rpc.DefaultServerConfig(), func(s *rpc.Server) {
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service: "math.Calc",
			Method:  "Multiply",
			Version: "v1",
		}, func(ctx context.Context, nums [2]int) (int, error) {
			return nums[0] * nums[1], nil
		})
	})

	// 1. Build a raw binary frame from scratch WITHOUT using rpc.Client (acting as an independent compatible client)
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("net.Dial: %v", err)
	}
	defer conn.Close()

	// Manually construct HeaderBlock: Service="math.Calc", Method="Multiply", Version="v1", MetaCount=1 ("correlation-id": "indep-42")
	var hdrBlock bytes.Buffer
	svcStr := "math.Calc"
	mthStr := "Multiply"
	verStr := "v1"
	hdrBlock.WriteByte(uint8(len(svcStr)))
	hdrBlock.WriteString(svcStr)
	hdrBlock.WriteByte(uint8(len(mthStr)))
	hdrBlock.WriteString(mthStr)
	hdrBlock.WriteByte(uint8(len(verStr)))
	hdrBlock.WriteString(verStr)
	_ = binary.Write(&hdrBlock, binary.BigEndian, uint16(1)) // 1 metadata entry
	metaK := "correlation-id"
	metaV := "indep-42"
	_ = binary.Write(&hdrBlock, binary.BigEndian, uint16(len(metaK)))
	hdrBlock.WriteString(metaK)
	_ = binary.Write(&hdrBlock, binary.BigEndian, uint16(len(metaV)))
	hdrBlock.WriteString(metaV)

	payloadBytes := []byte("[6,7]")
	var rawFrame [36]byte
	rawFrame[0] = 0x52 // 'R'
	rawFrame[1] = 0x52 // 'R'
	rawFrame[2] = 0x01 // WireVersion 1
	rawFrame[3] = 0x01 // FrameRequest
	rawFrame[4] = 0x10 // FlagDeadlineSet
	rawFrame[5] = 0x01 // CodecIDJSON
	binary.BigEndian.PutUint16(rawFrame[6:8], 0)
	binary.BigEndian.PutUint64(rawFrame[8:16], 777)          // CallID = 777
	binary.BigEndian.PutUint64(rawFrame[16:24], 5_000_000)   // 5s in us
	binary.BigEndian.PutUint16(rawFrame[24:26], uint16(hdrBlock.Len()))
	binary.BigEndian.PutUint16(rawFrame[26:28], 0)
	binary.BigEndian.PutUint32(rawFrame[28:32], uint32(len(payloadBytes)))

	castTable := crc32.MakeTable(crc32.Castagnoli)
	crc := crc32.Update(0, castTable, rawFrame[0:32])
	crc = crc32.Update(crc, castTable, hdrBlock.Bytes())
	crc = crc32.Update(crc, castTable, payloadBytes)
	binary.BigEndian.PutUint32(rawFrame[32:36], crc)

	if _, err := conn.Write(rawFrame[:]); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if _, err := conn.Write(hdrBlock.Bytes()); err != nil {
		t.Fatalf("write hdrBlock: %v", err)
	}
	if _, err := conn.Write(payloadBytes); err != nil {
		t.Fatalf("write payload: %v", err)
	}

	respFrame, err := rpc.ReadWireFrame(conn, rpc.DefaultLimits(), 1<<20)
	if err != nil {
		t.Fatalf("ReadWireFrame from server: %v", err)
	}
	if respFrame.CallID != 777 || respFrame.StatusCode != rpc.CodeOK || string(respFrame.Payload) != "42" {
		t.Fatalf("unexpected response frame from server: %+v payload=%s", respFrame, string(respFrame.Payload))
	}

	// 2. Test malformed frames: invalid magic, unsupported wire version, oversized payload header, CRC mismatch
	testProtocolRejection := func(name string, mutate func(b []byte)) {
		t.Helper()
		c, derr := net.DialTimeout("tcp", addr, time.Second)
		if derr != nil {
			t.Fatalf("%s dial: %v", name, derr)
		}
		defer c.Close()

		validFrame, _ := rpc.EncodeWireFrame(rpc.WireFrame{
			WireVersion: rpc.WireVersion1,
			FrameType:   rpc.FrameRequest,
			CodecID:     rpc.CodecIDJSON,
			CallID:      1,
			Service:     "math.Calc",
			Method:      "Multiply",
			Version:     "v1",
			Payload:     []byte("[2,3]"),
		}, rpc.DefaultLimits(), 1<<20)
		mutate(validFrame)
		_, _ = c.Write(validFrame)
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		rf, rerr := rpc.ReadWireFrame(c, rpc.DefaultLimits(), 1<<20)
		if rerr == nil && rf.StatusCode == rpc.CodeOK {
			t.Fatalf("%s: expected server to reject malformed frame, got OK", name)
		}
	}

	testProtocolRejection("BadMagic", func(b []byte) { b[0] = 'X' })
	testProtocolRejection("UnsupportedWireVersion", func(b []byte) { b[2] = 99 })
	testProtocolRejection("InvalidFlags", func(b []byte) { b[4] = 0x80 })
	testProtocolRejection("OversizedPayloadLen", func(b []byte) {
		binary.BigEndian.PutUint32(b[28:32], 100<<20) // 100 MiB > 4 MiB limit
	})
	testProtocolRejection("CRCMismatch", func(b []byte) {
		b[len(b)-1] ^= 0xFF
	})

	if srv.Metrics().Snapshot().ProtocolErrors < 5 {
		t.Fatalf("expected ProtocolErrors >= 5, got %d", srv.Metrics().Snapshot().ProtocolErrors)
	}
}

// ----------------------------------------------------------------------------
// 5. Late/Duplicate/Out-of-Order Responses on Multiplexed Client
// ----------------------------------------------------------------------------

func TestMultiplexedOutOfOrderAndLateDuplicateResponses(t *testing.T) {
	// Custom raw server that sends:
	//   1) An unexpected/unsolicited response for CallID=999999
	//   2) Out-of-order responses for CallID=2 then CallID=1
	//   3) A duplicate response for CallID=1
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()

		f1, err1 := rpc.ReadWireFrame(conn, rpc.DefaultLimits(), 1<<20)
		f2, err2 := rpc.ReadWireFrame(conn, rpc.DefaultLimits(), 1<<20)
		if err1 != nil || err2 != nil {
			return
		}

		writeResp := func(callID uint64, body string) {
			raw, _ := rpc.EncodeWireFrame(rpc.WireFrame{
				WireVersion: rpc.WireVersion1,
				FrameType:   rpc.FrameResponse,
				CodecID:     rpc.CodecIDJSON,
				StatusCode:  rpc.CodeOK,
				CallID:      callID,
				Payload:     []byte(body),
			}, rpc.DefaultLimits(), 1<<20)
			_, _ = conn.Write(raw)
		}

		// 1. Send unsolicited response for CallID=999999
		writeResp(999999, `"unsolicited"`)
		// 2. Send response for second request (f2) BEFORE first request (f1)
		writeResp(f2.CallID, `"second"`)
		// 3. Send duplicate response for f2
		writeResp(f2.CallID, `"second-duplicate"`)
		// 4. Send response for first request (f1)
		writeResp(f1.CallID, `"first"`)
	}()

	cliCfg := rpc.DefaultClientConfig(ln.Addr().String())
	cliCfg.Limits.MaxConnsPerEndpoint = 1
	cli, err := rpc.NewClient(cliCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	var wg sync.WaitGroup
	var res1, res2 string
	var err1, err2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		res1, err1 = rpc.CallTyped[int, string](context.Background(), cli, "svc.Test", "Echo", 1)
	}()
	time.Sleep(15 * time.Millisecond)
	go func() {
		defer wg.Done()
		res2, err2 = rpc.CallTyped[int, string](context.Background(), cli, "svc.Test", "Echo", 2)
	}()
	wg.Wait()

	if err1 != nil || err2 != nil {
		t.Fatalf("out-of-order calls failed: err1=%v err2=%v", err1, err2)
	}
	if ! ((res1 == "first" && res2 == "second") || (res1 == "second" && res2 == "first")) {
		t.Fatalf("unexpected correlated results: res1=%q res2=%q", res1, res2)
	}
	if cli.Metrics().Snapshot().LateResponsesDiscarded < 2 {
		t.Fatalf("expected LateResponsesDiscarded >= 2 (unsolicited + duplicate), got %d", cli.Metrics().Snapshot().LateResponsesDiscarded)
	}
}

// ----------------------------------------------------------------------------
// 6. Panic Containment, Graceful Draining, Shutdown & Resource Ownership
// ----------------------------------------------------------------------------

func TestPanicContainmentGracefulDrainAndResourceOwnership(t *testing.T) {
	inFlightEntered := make(chan struct{})
	inFlightProceed := make(chan struct{})

	srvCfg := rpc.DefaultServerConfig()
	srvCfg.LeaveListenerOpenOnShutdown = true // Caller owns the listener!
	srv, err := rpc.NewServer(srvCfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "ops.Service",
		Method:  "PanicNow",
	}, func(ctx context.Context, _ int) (string, error) {
		panic("simulated catastrophic nil-pointer dereference with secret=supersecret")
	})

	_ = rpc.RegisterServerMethod(srv, rpc.MethodSpec{
		Service: "ops.Service",
		Method:  "SlowOp",
	}, func(ctx context.Context, _ int) (string, error) {
		close(inFlightEntered)
		<-inFlightProceed
		return "slow_finished", nil
	})

	callerLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer callerLn.Close()

	go func() {
		_ = srv.Serve(context.Background(), callerLn)
	}()

	cli, err := rpc.NewClient(rpc.DefaultClientConfig(callerLn.Addr().String()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	// 1. Invoke panicking handler -> server recovers, hides internal panic details on wire, and stays healthy!
	_, err = rpc.CallTyped[int, string](context.Background(), cli, "ops.Service", "PanicNow", 1)
	if !errors.Is(err, rpc.ErrInternal) {
		t.Fatalf("expected ErrInternal on handler panic, got %v", err)
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("wire error message leaked internal panic string: %v", err)
	}
	if srv.Metrics().Snapshot().PanicsRecovered != 1 {
		t.Fatalf("expected PanicsRecovered=1, got %d", srv.Metrics().Snapshot().PanicsRecovered)
	}

	// 2. Start an in-flight SlowOp, then trigger srv.Drain() -> verify new calls are rejected with
	// CodeUnavailable (OutcomeNotDispatched) while the in-flight SlowOp completes cleanly!
	slowDone := make(chan error, 1)
	go func() {
		res, sErr := rpc.CallTyped[int, string](context.Background(), cli, "ops.Service", "SlowOp", 1)
		if sErr == nil && res != "slow_finished" {
			sErr = fmt.Errorf("unexpected slow result %q", res)
		}
		slowDone <- sErr
	}()

	<-inFlightEntered
	srv.Drain()

	// New call during Drain must be rejected with ErrUnavailable + OutcomeNotDispatched
	_, errDuringDrain := rpc.CallTyped[int, string](context.Background(), cli, "ops.Service", "PanicNow", 1)
	if !errors.Is(errDuringDrain, rpc.ErrUnavailable) || !rpc.IsNotDispatched(errDuringDrain) {
		t.Fatalf("expected ErrUnavailable + OutcomeNotDispatched during drain, got %v", errDuringDrain)
	}

	// Allow in-flight SlowOp to complete and call Shutdown
	close(inFlightProceed)
	if sErr := <-slowDone; sErr != nil {
		t.Fatalf("in-flight SlowOp failed during graceful drain: %v", sErr)
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// Repeated Shutdown must be idempotent
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("second Shutdown must be idempotent, got %v", err)
	}

	// Because LeaveListenerOpenOnShutdown=true, callerLn must NOT have been closed by srv.Shutdown!
	probeConn, dialErr := net.DialTimeout("tcp", callerLn.Addr().String(), 200*time.Millisecond)
	if dialErr != nil {
		t.Fatalf("expected caller-owned listener to remain open after Server.Shutdown, got %v", dialErr)
	}
	_ = probeConn.Close()
}

// ----------------------------------------------------------------------------
// 7. Mutual TLS, Peer Identity Separation, HMAC Auth, HTTP Handler & OriginPolicy
// ----------------------------------------------------------------------------

func TestMutualTLSHMACAuthAndHTTPTransportWithOriginPolicy(t *testing.T) {
	serverCert, serverPool, _, err := rpc.GenerateSelfSignedCert("orders-rpc.internal", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		t.Fatalf("GenerateSelfSignedCert server: %v", err)
	}
	clientCert, clientPool, _, err := rpc.GenerateSelfSignedCert("billing-caller.internal", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, time.Hour)
	if err != nil {
		t.Fatalf("GenerateSelfSignedCert client: %v", err)
	}

	hmacAuth := rpc.NewHMACAuthenticator(rpc.HMACConfig{
		MaxClockSkew: time.Minute,
		MaxNonces:    1024,
	})
	hmacAuth.RegisterKey("billing-key-1", []byte("super-secret-hmac-key-2026"), rpc.Principal{
		ID:    "svc:billing",
		Roles: []string{"orders:write"},
	})

	srvCfg := rpc.DefaultServerConfig()
	srvCfg.ProductionMode = true
	srvCfg.AllowInsecurePlaintext = false
	srvCfg.TLSConfig = rpc.BuildServerTLSConfig(serverCert, clientPool, true)
	srvCfg.Authenticator = hmacAuth
	srvCfg.EnableHTTPIntrospection = true
	srvCfg.OriginPolicy = rpc.OriginPolicy{
		AllowBrowserOrigins: false,
		AllowedOrigins:      []string{"https://console.rawgo.local"},
	}

	srv, addr := startTestFrameServer(t, srvCfg, func(s *rpc.Server) {
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service:       "orders.OrderService",
			Method:        "CreateOrder",
			RequireAuth:   true,
			RequiredRoles: []string{"orders:write"},
		}, func(ctx context.Context, req CreateOrderReq) (CreateOrderResp, error) {
			peer, ok := rpc.VerifiedPeerFromContext(ctx)
			princ, _ := rpc.PrincipalFromContext(ctx)
			cn := "none"
			if ok && peer.ClientCertVerified {
				cn = peer.SubjectCommonName
			}
			return CreateOrderResp{
				OrderID:          "MTLS-" + princ.ID + "-" + cn,
				TotalCents:       int64(req.Quantity) * 100,
				HandledByVersion: "v1",
			}, nil
		})
	})

	// 1. Client without client certificate must fail mTLS handshake
	noCertCliCfg := rpc.DefaultClientConfig(addr)
	noCertCliCfg.TLSConfig = rpc.BuildClientTLSConfig(serverPool, nil, "localhost")
	noCertCli, _ := rpc.NewClient(noCertCliCfg)
	defer noCertCli.Close()
	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](context.Background(), noCertCli, "orders.OrderService", "CreateOrder", CreateOrderReq{
		CustomerID: "c1", SKU: "S1", Quantity: 1,
	})
	if err == nil {
		t.Fatalf("expected mTLS failure when client presents no certificate")
	}

	// 2. Client with valid mTLS client cert AND valid HMAC signature succeeds and exposes VerifiedPeer
	mtlsCliCfg := rpc.DefaultClientConfig(addr)
	mtlsCliCfg.ProductionMode = true
	mtlsCliCfg.AllowInsecurePlaintext = false
	mtlsCliCfg.TLSConfig = rpc.BuildClientTLSConfig(serverPool, &clientCert, "localhost")
	mtlsCli, err := rpc.NewClient(mtlsCliCfg)
	if err != nil {
		t.Fatalf("NewClient mTLS: %v", err)
	}
	defer mtlsCli.Close()

	reqObj := CreateOrderReq{CustomerID: "c1", SKU: "S1", Quantity: 5}
	rawReq, _ := json.Marshal(reqObj)
	md := make(rpc.Metadata)
	if err := hmacAuth.SignMetadata("billing-key-1", "orders.OrderService", "CreateOrder", "v1", rawReq, md); err != nil {
		t.Fatalf("SignMetadata: %v", err)
	}

	resp, err := rpc.CallTyped[CreateOrderReq, CreateOrderResp](context.Background(), mtlsCli, "orders.OrderService", "CreateOrder", reqObj, rpc.CallOptions{
		Metadata: md,
	})
	if err != nil {
		t.Fatalf("mTLS + HMAC CallTyped failed: %v", err)
	}
	if resp.OrderID != "MTLS-svc:billing-billing-caller.internal" {
		t.Fatalf("unexpected OrderID %q", resp.OrderID)
	}

	// 3. Replaying the exact same signed metadata (same Nonce) must fail with ErrReplayDetected (CodePermissionDenied)!
	_, err = rpc.CallTyped[CreateOrderReq, CreateOrderResp](context.Background(), mtlsCli, "orders.OrderService", "CreateOrder", reqObj, rpc.CallOptions{
		Metadata: md,
	})
	if !errors.Is(err, rpc.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on HMAC nonce replay, got %v", err)
	}

	// 4. Verify HTTP Handler mode (ServeHTTP), OriginPolicy, and caller-supplied HTTPClient preservation
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()

	// Disallowed browser Origin must be rejected with 403 Forbidden (CodePermissionDenied)
	badOriginReq, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/rpc/orders.OrderService/CreateOrder", bytes.NewReader(rawReq))
	badOriginReq.Header.Set("Origin", "https://evil.example.com")
	badOriginReq.Header.Set("Content-Type", rpc.ContentTypeRPCJSON)
	badOriginResp, err := http.DefaultClient.Do(badOriginReq)
	if err != nil {
		t.Fatalf("badOriginReq failed: %v", err)
	}
	badOriginResp.Body.Close()
	if badOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for untrusted browser Origin, got %d", badOriginResp.StatusCode)
	}

	// HTTP client invocation using caller-owned *http.Client
	customHTTPClient := &http.Client{Timeout: 5 * time.Second}
	httpRPCCliCfg := rpc.DefaultClientConfig(httpSrv.URL)
	httpRPCCliCfg.HTTPClient = customHTTPClient
	httpRPCCli, err := rpc.NewClient(httpRPCCliCfg)
	if err != nil {
		t.Fatalf("NewClient HTTP: %v", err)
	}

	mdHTTP := make(rpc.Metadata)
	_ = hmacAuth.SignMetadata("billing-key-1", "orders.OrderService", "CreateOrder", "v1", rawReq, mdHTTP)
	httpRes, err := rpc.CallTyped[CreateOrderReq, CreateOrderResp](context.Background(), httpRPCCli, "orders.OrderService", "CreateOrder", reqObj, rpc.CallOptions{
		Metadata:     mdHTTP,
		CompressGzip: true,
	})
	if err != nil {
		t.Fatalf("HTTP CallTyped failed: %v", err)
	}
	if httpRes.TotalCents != 500 {
		t.Fatalf("unexpected HTTP RPC response: %+v", httpRes)
	}
	_ = httpRPCCli.Close()

	// Verify customHTTPClient still works after httpRPCCli.Close()
	healthResp, err := customHTTPClient.Get(httpSrv.URL + "/rpc/_rpc/healthz")
	if err != nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("caller-supplied HTTPClient broken after Client.Close: err=%v status=%v", err, healthResp)
	}
	_ = healthResp.Body.Close()
}

// ----------------------------------------------------------------------------
// 8. Sustained Concurrent Load, Bounded Metric Cardinality & Goroutine Stability
// ----------------------------------------------------------------------------

func TestSustainedConcurrentLoadGoroutineAndMetricCardinalityBounds(t *testing.T) {
	srvCfg := rpc.DefaultServerConfig()
	srvCfg.Metrics = rpc.NewMetricsCollector(16) // Cap tracked method buckets at 16
	srv, addr := startTestFrameServer(t, srvCfg, func(s *rpc.Server) {
		_ = rpc.RegisterServerMethod(s, rpc.MethodSpec{
			Service: "echo.Service",
			Method:  "Echo",
		}, func(ctx context.Context, msg string) (string, error) {
			return msg, nil
		})
	})

	cli, err := rpc.NewClient(rpc.DefaultClientConfig(addr))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	// Warm up connection pool
	if _, err := rpc.CallTyped[string, string](context.Background(), cli, "echo.Service", "Echo", "warmup"); err != nil {
		t.Fatalf("warmup failed: %v", err)
	}
	baseGoroutines := runtime.NumGoroutine()

	// Send 50 distinct unknown method names to attempt metric cardinality explosion
	for i := 0; i < 50; i++ {
		_, _ = rpc.CallTyped[string, string](context.Background(), cli, "echo.Service", fmt.Sprintf("UnknownMethod%d", i), "x")
	}
	snap := srv.Metrics().Snapshot()
	if len(snap.ByMethod) > 17 { // 16 + "_overflow"
		t.Fatalf("metric cardinality exceeded bound: got %d buckets (max 17)", len(snap.ByMethod))
	}
	if _, hasOverflow := snap.ByMethod["_overflow"]; !hasOverflow {
		t.Fatalf("expected _overflow metric bucket when distinct methods exceed MaxTrackedMethods")
	}

	// Run 400 concurrent RPC calls across 16 goroutines
	const workers = 16
	const callsPerWorker = 25
	var wg sync.WaitGroup
	errCh := make(chan error, workers*callsPerWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < callsPerWorker; j++ {
				want := fmt.Sprintf("msg-%d-%d", id, j)
				got, cerr := rpc.CallTyped[string, string](context.Background(), cli, "echo.Service", "Echo", want)
				if cerr != nil {
					errCh <- cerr
					return
				}
				if got != want {
					errCh <- fmt.Errorf("mismatch: got %q, want %q", got, want)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for cerr := range errCh {
		t.Fatalf("sustained concurrent call error: %v", cerr)
	}

	_ = cli.Close()
	time.Sleep(40 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+12 {
		t.Fatalf("goroutine leak detected after sustained concurrent load: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

// ----------------------------------------------------------------------------
// 9. Zip-Bomb Protection & Binary Codec Verification
// ----------------------------------------------------------------------------

func TestGzipBombDefenseAndBinaryCodec(t *testing.T) {
	srvCfg := rpc.DefaultServerConfig()
	srvCfg.Limits.MaxDecompressedBytes = 4096 // 4 KiB max decompressed payload
	_, addr := startTestFrameServer(t, srvCfg, func(s *rpc.Server) {
		_ = s.Registry().RegisterRawMethod(rpc.MethodSpec{
			Service: "bin.Service",
			Method:  "Reverse",
		}, func(ctx context.Context, req *rpc.RawRequest) (*rpc.RawResponse, error) {
			out := make([]byte, len(req.Payload))
			for i := range req.Payload {
				out[i] = req.Payload[len(req.Payload)-1-i]
			}
			return &rpc.RawResponse{Payload: out}, nil
		})
	})

	cli, err := rpc.NewClient(rpc.DefaultClientConfig(addr))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer cli.Close()

	// 1. Valid binary codec call
	resp, err := cli.CallRaw(context.Background(), "bin.Service", "Reverse", []byte{1, 2, 3, 4}, rpc.CallOptions{
		CodecName: "binary",
	})
	if err != nil || !bytes.Equal(resp.RawPayload, []byte{4, 3, 2, 1}) {
		t.Fatalf("binary codec call failed: err=%v payload=%v", err, resp)
	}

	// 2. Gzip bomb: 32 KiB of zeroes compresses to < 100 bytes on wire, but expands > 4 KiB MaxDecompressedBytes!
	bombPayload := bytes.Repeat([]byte{'A'}, 32*1024)
	_, err = cli.CallRaw(context.Background(), "bin.Service", "Reverse", bombPayload, rpc.CallOptions{
		CodecName:    "binary",
		CompressGzip: true,
	})
	if !errors.Is(err, rpc.ErrMessageTooLarge) {
		t.Fatalf("expected ErrMessageTooLarge for gzip bomb exceeding MaxDecompressedBytes, got %v", err)
	}
	// Verify io.EOF is not leaked as a false positive
	if errors.Is(err, io.EOF) {
		t.Fatalf("unexpected io.EOF in error: %v", err)
	}
}

func TestServeShutdownZeroGoroutineLeakAndCLI(t *testing.T) {
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	sharedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer sharedLn.Close()

	// Exercise 20 repeated Serve/Shutdown cycles on an unowned listener with a non-canceling parent ctx.
	for i := 0; i < 20; i++ {
		cfg := rpc.DefaultServerConfig()
		cfg.LeaveListenerOpenOnShutdown = true
		srv, err := rpc.NewServer(cfg)
		if err != nil {
			t.Fatalf("NewServer(%d): %v", i, err)
		}
		done := make(chan error, 1)
		go func() {
			done <- srv.Serve(context.Background(), sharedLn)
		}()
		// Wait until server enters Running state.
		deadline := time.Now().Add(time.Second)
		for srv.State() != rpc.ServerStateRunning && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := srv.Shutdown(shutCtx); err != nil {
			cancel()
			t.Fatalf("Shutdown(%d): %v", i, err)
		}
		cancel()
		select {
		case sErr := <-done:
			if sErr != nil {
				t.Fatalf("Serve(%d) returned error: %v", i, sErr)
			}
		case <-time.After(time.Second):
			t.Fatalf("Serve(%d) hung on unowned listener Shutdown", i)
		}
	}

	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+3 {
		t.Fatalf("goroutine leak across 20 Serve/Shutdown cycles: before=%d after=%d", baseGoroutines, afterGoroutines)
	}

	var out, errBuf bytes.Buffer
	if code := rpc.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("rpc.RunCLI(self-test --json) code=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected compact ok:true in JSON output, got %s", out.String())
	}
}
