package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/resilience"
)

// ShowcaseReport summarizes the verified scenarios executed by the standalone resilience showcase.
type ShowcaseReport struct {
	UncertainPaymentAttempts       int                        `json:"uncertain_payment_attempts"`
	UncertainPaymentPreserved      bool                       `json:"uncertain_payment_preserved"`
	UncertainReconciliationHint    string                     `json:"uncertain_reconciliation_hint"`
	DeduplicatedPaymentAttempts    int                        `json:"deduplicated_payment_attempts"`
	DeduplicatedPaymentSucceeded   bool                       `json:"deduplicated_payment_succeeded"`
	BulkheadInFlightDuringBackoff  int                        `json:"bulkhead_in_flight_during_backoff"`
	HTTPAttemptsWithRetryAfter     int32                      `json:"http_attempts_with_retry_after"`
	HTTPDiscardedBytesDrained      uint64                     `json:"http_discarded_bytes_drained"`
	InboundTenantFloodProtected    bool                       `json:"inbound_tenant_flood_protected"`
	PipelineSnapshot               resilience.PipelineSnapshot `json:"pipeline_snapshot"`
}

// RunShowcase executes all standalone verification scenarios using a deterministic virtual clock.
func RunShowcase() (*ShowcaseReport, error) {
	clk := resilience.NewFakeClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	clk.SetAutoAdvance(true)

	report := &ShowcaseReport{
		BulkheadInFlightDuringBackoff: -1,
	}

	// 1. Scenario A: Non-idempotent payment capture loses response after commit -> refuses automatic replay!
	payCfg := resilience.DefaultRetryConfig("payment-capture")
	payCfg.MaxAttempts = 3
	payCfg.BaseDelay = 25 * time.Millisecond
	payCfg.Clock = clk
	payCfg.Rand = resilience.NewDeterministicRand(7)
	payRetryer, err := resilience.NewRetryer(payCfg)
	if err != nil {
		return nil, fmt.Errorf("new payment retryer: %w", err)
	}

	payErr := payRetryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		report.UncertainPaymentAttempts++
		resilience.RecordAttemptDispatched(attemptCtx, "GET /v1/payments/pay_801/status")
		return io.ErrUnexpectedEOF
	}, resilience.WithOperationName("payment.capture"))

	var outErr *resilience.OutcomeError
	if errors.Is(payErr, resilience.ErrUncertainOutcome) &&
		errors.Is(payErr, resilience.ErrUnsafeReplay) &&
		errors.As(payErr, &outErr) {
		report.UncertainPaymentPreserved = outErr.Uncertain()
		report.UncertainReconciliationHint = outErr.ReconciliationHint
	}

	// 2. Scenario B: Verified external deduplication contract authorizes safe replay and converges
	dedupErr := payRetryer.Execute(context.Background(), func(attemptCtx context.Context) error {
		report.DeduplicatedPaymentAttempts++
		resilience.RecordAttemptDispatched(attemptCtx, "GET /v1/payments/pay_802/status")
		if report.DeduplicatedPaymentAttempts < 3 {
			return io.ErrUnexpectedEOF
		}
		return nil
	}, resilience.WithDeduplicationContract(resilience.DeduplicationContract{
		Key:                    "idem-pay-802",
		Scope:                  "merchant:m_1:payments",
		VerifiedServerContract: true,
	}))
	report.DeduplicatedPaymentSucceeded = (dedupErr == nil && report.DeduplicatedPaymentAttempts == 3)

	// 3. Scenario C: Composed Pipeline (Retry -> CircuitBreaker -> RateLimiter -> Bulkhead) + HTTP Client
	bh, err := resilience.NewBulkhead(resilience.BulkheadConfig{
		Name:          "inventory-bh",
		MaxConcurrent: 2,
		MaxWaiters:    2,
		Clock:         clk,
	})
	if err != nil {
		return nil, err
	}

	cbCfg := resilience.DefaultCircuitBreakerConfig("inventory-cb")
	cbCfg.ConsecutiveFailureThreshold = 4
	cbCfg.Clock = clk
	cb, err := resilience.NewCircuitBreaker(cbCfg)
	if err != nil {
		return nil, err
	}

	rlCfg := resilience.DefaultRateLimiterConfig("inventory-rl")
	rlCfg.Rate = 100
	rlCfg.Burst = 10
	rlCfg.Clock = clk
	rl, err := resilience.NewRateLimiter(rlCfg)
	if err != nil {
		return nil, err
	}

	pipeRetryCfg := resilience.DefaultRetryConfig("inventory-retry")
	pipeRetryCfg.MaxAttempts = 3
	pipeRetryCfg.BaseDelay = 20 * time.Millisecond
	pipeRetryCfg.Jitter = resilience.JitterNone
	pipeRetryCfg.DefaultReplay = resilience.ReplayIdempotent
	pipeRetryCfg.Clock = clk
	pipeRetryCfg.Hooks = resilience.Hooks{
		OnRetryDelay: func(_ resilience.RetryDelayEvent) {
			report.BulkheadInFlightDuringBackoff = bh.Snapshot().InFlight
		},
	}
	pipeRetryer, err := resilience.NewRetryer(pipeRetryCfg)
	if err != nil {
		return nil, err
	}

	pipe, err := resilience.NewPipeline(resilience.PipelineConfig{
		Name:           "inventory-pipeline",
		Order:          resilience.OrderStandard,
		Retryer:        pipeRetryer,
		CircuitBreaker: cb,
		RateLimiter:    rl,
		Bulkhead:       bh,
		Clock:          clk,
	})
	if err != nil {
		return nil, err
	}

	// Inbound protection on test HTTP server using KeyedRateLimiter
	keyedRL, err := resilience.NewKeyedRateLimiter(resilience.KeyedRateLimiterConfig{
		MaxKeys:        4,
		IdleTTL:        time.Minute,
		OverflowPolicy: resilience.OverflowSharedPolicy,
		Template: resilience.RateLimiterConfig{
			Name:  "inbound-tenant-rl",
			Rate:  1.0,
			Burst: 2,
			Clock: clk,
		},
	})
	if err != nil {
		return nil, err
	}

	// Exhaust tenant-alpha's burst and flood 50 untrusted keys; verify tenant-alpha stays rate-limited
	_ = keyedRL.Allow("tenant-alpha")
	_ = keyedRL.Allow("tenant-alpha")
	for i := 0; i < 50; i++ {
		_ = keyedRL.Allow(fmt.Sprintf("spoofed-%d", i))
	}
	report.InboundTenantFloodProtected = !keyedRL.Allow("tenant-alpha")

	// Advance clock by 5s so the spoofed burst window expires before the legitimate HTTP checkout test
	clk.Advance(5 * time.Second)

	var upstreamHits atomic.Int32
	baseMux := http.NewServeMux()
	baseMux.HandleFunc("/v1/reserve", func(w http.ResponseWriter, r *http.Request) {
		hit := upstreamHits.Add(1)
		if hit == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write(bytes.Repeat([]byte("E"), 8192))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"reserved":true}`)
	})

	mw := resilience.HTTPAdmissionMiddleware(resilience.HTTPAdmissionConfig{
		KeyedRateLimiter: keyedRL,
		KeyExtractor: func(r *http.Request) string {
			if t := r.Header.Get("X-Tenant-ID"); t != "" {
				return t
			}
			return "default-tenant"
		},
	})
	protectedHandler := mw(baseMux)

	srv := httptest.NewServer(protectedHandler)
	defer srv.Close()

	httpCfg := resilience.DefaultHTTPConfig(pipe)
	httpCfg.MaxDiscardDrainBytes = 2048
	httpCfg.Clock = clk
	client, rt, err := resilience.NewHTTPClient(httpCfg)
	if err != nil {
		return nil, err
	}

	dedupCtx := resilience.WithHTTPDeduplicationContract(context.Background(), resilience.DeduplicationContract{
		Key:                    "reserve-sku-99-ord-1",
		Scope:                  "inventory.reserve",
		VerifiedServerContract: true,
	}, "GET /v1/reservations/reserve-sku-99-ord-1")
	req, err := http.NewRequestWithContext(dedupCtx, http.MethodPost, srv.URL+"/v1/reserve", bytes.NewReader([]byte(`{"sku":"sku-99","qty":1}`)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Tenant-ID", "legit-checkout")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("HTTP Do failed: %w", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	report.HTTPAttemptsWithRetryAfter = upstreamHits.Load()
	report.HTTPDiscardedBytesDrained = rt.Snapshot().DiscardedBytesDrained
	report.PipelineSnapshot = pipe.Snapshot()

	return report, nil
}

func main() {
	rep, err := RunShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "resilience-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
