package observe

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSyntheticProbeTLSExpiryAndAuthenticatedOpenMetrics(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	}))
	defer tlsSrv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(tlsSrv.Certificate())

	res := RunSyntheticProbe(context.Background(), SyntheticProbeTarget{
		ID:              "prb_edge_api",
		Kind:            "https",
		Target:          tlsSrv.URL + "/healthz",
		ExpectSubstring: `"ready"`,
		TLSWarnDays:     14,
		Timeout:         3 * time.Second,
		RootCAs:         pool,
	})
	if !res.Healthy || !res.TLSObserved || res.StatusCode != http.StatusOK {
		t.Fatalf("expected healthy HTTPS probe with TLS cert inspection, got %+v", res)
	}

	reg := NewMetricsRegistry()
	RecordSyntheticProbeMetrics(reg, "prb_edge_api", res)

	rawToken := "rfm_live_scrape_token_01"
	sum := sha256.Sum256([]byte(rawToken))
	h := OpenMetricsHandler(reg, ConstantTimeSHA256TokenVerifier([]string{hex.EncodeToString(sum[:])}))

	// Unauthenticated -> 401
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", w1.Code)
	}

	// Authenticated -> 200 OpenMetrics with # EOF
	r2 := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r2.Header.Set("Authorization", "Bearer "+rawToken)
	r2.Header.Set("Accept", "application/openmetrics-text")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", w2.Code)
	}
	body := w2.Body.String()
	if !strings.Contains(body, "synthetic_probe_up_prb_edge_api 1") || !strings.HasSuffix(body, "# EOF\n") {
		t.Fatalf("unexpected OpenMetrics output:\n%s", body)
	}
}
