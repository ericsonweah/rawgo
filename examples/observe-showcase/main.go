package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
)

func runObserveShowcase() (string, error) {
	var logOut bytes.Buffer
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:         &logOut,
		JSONFormat:     true,
		RingCapacity:   16,
		MaxRecordBytes: 512,
	})
	for i := 0; i < 32; i++ {
		logger.InfoContext(context.Background(), "gateway.dispatch", "req_id", i, "token", "secret-bearer-token")
	}
	if bytes.Contains(logOut.Bytes(), []byte("secret-bearer-token")) {
		return "", fmt.Errorf("redaction failed")
	}
	lStats := logger.Stats()

	metrics := observe.NewBoundedMetricsRegistry(observe.MetricsOptions{MaxSeries: 8})
	hist := metrics.Histogram("gateway_duration_seconds", 0.005, 0.01, 0.05, 0.1)
	for i := 1; i <= 100; i++ {
		hist.Observe(float64(i) * 0.001)
	}
	for i := 0; i < 20; i++ {
		metrics.Counter(fmt.Sprintf("tenant_series_%d", i)).Inc()
	}
	hSnap := hist.Snapshot()

	hc := observe.NewHealthChecker(500 * time.Millisecond)
	hc.RegisterLiveness("runtime", func(_ context.Context) error { return nil })
	hc.RegisterReadiness("storage", func(_ context.Context) error { return nil })

	hc.SetDraining(true)
	liveRec := httptest.NewRecorder()
	hc.LivenessHandler().ServeHTTP(liveRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	readyRec := httptest.NewRecorder()
	hc.ReadinessHandler().ServeHTTP(readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if liveRec.Code != http.StatusOK || readyRec.Code != http.StatusServiceUnavailable {
		return "", fmt.Errorf("unexpected drain codes: live=%d ready=%d", liveRec.Code, readyRec.Code)
	}

	return fmt.Sprintf("ringEvicted=%d overflowSeries=%d p95=%.3fs livez=%d readyz=%d",
		lStats.RingEvictedTotal, metrics.OverflowSeriesTotal(), hSnap.P95, liveRec.Code, readyRec.Code), nil
}

func main() {
	out, err := runObserveShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
}
