package observe

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SyntheticProbeTarget describes an HTTP, HTTPS, or raw TCP uptime and TLS-expiry probe.
type SyntheticProbeTarget struct {
	ID                string
	Kind              string // "http", "https", or "tcp"
	Target            string // Full URL for http/https or host:port for tcp
	Method            string // Default GET
	ServerName        string // Optional TLS SNI override
	ExpectedStatusMin int    // Default 200
	ExpectedStatusMax int    // Default 399
	ExpectSubstring   string // Optional body substring check
	TLSWarnDays       int    // Default 14 days
	Timeout           time.Duration
	RootCAs           *x509.CertPool
}

// SyntheticProbeResult captures the outcome, latency, HTTP status, and leaf X.509 expiry of a probe run.
type SyntheticProbeResult struct {
	ProbeID          string    `json:"probe_id"`
	CheckedAt        time.Time `json:"checked_at"`
	Healthy          bool      `json:"healthy"`
	StatusCode       int       `json:"status_code,omitempty"`
	LatencyMS        float64   `json:"latency_ms"`
	TLSObserved      bool      `json:"tls_observed,omitempty"`
	TLSNotAfter      time.Time `json:"tls_not_after,omitempty"`
	TLSExpiresInDays float64   `json:"tls_expires_in_days,omitempty"`
	TLSExpiringSoon  bool      `json:"tls_expiring_soon,omitempty"`
	FailureReason    string    `json:"failure_reason,omitempty"`
}

// RunSyntheticProbe executes a single bounded synthetic check against target.
func RunSyntheticProbe(ctx context.Context, target SyntheticProbeTarget) SyntheticProbeResult {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().UTC()
	res := SyntheticProbeResult{
		ProbeID:   target.ID,
		CheckedAt: now,
	}
	timeout := target.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	warnDays := target.TLSWarnDays
	if warnDays <= 0 {
		warnDays = 14
	}
	kind := strings.ToLower(strings.TrimSpace(target.Kind))
	rawTarget := strings.TrimSpace(target.Target)
	if kind == "" {
		if strings.HasPrefix(strings.ToLower(rawTarget), "https://") {
			kind = "https"
		} else if strings.HasPrefix(strings.ToLower(rawTarget), "http://") {
			kind = "http"
		} else {
			kind = "tcp"
		}
	}

	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()

	if kind == "tcp" {
		var d net.Dialer
		conn, err := d.DialContext(pctx, "tcp", rawTarget)
		res.LatencyMS = float64(time.Since(started).Microseconds()) / 1000.0
		if err != nil {
			res.FailureReason = fmt.Sprintf("tcp connect failed: %v", err)
			return res
		}
		_ = conn.Close()
		res.Healthy = true
		return res
	}

	u, err := url.Parse(rawTarget)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		res.FailureReason = fmt.Sprintf("invalid HTTP/HTTPS probe URL %q", rawTarget)
		return res
	}
	method := strings.ToUpper(strings.TrimSpace(target.Method))
	if method == "" {
		method = http.MethodGet
	}
	minStatus := target.ExpectedStatusMin
	maxStatus := target.ExpectedStatusMax
	if minStatus <= 0 {
		minStatus = 200
	}
	if maxStatus <= 0 {
		maxStatus = 399
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    target.RootCAs,
	}
	if sni := strings.TrimSpace(target.ServerName); sni != "" {
		tlsCfg.ServerName = sni
	}
	tr := &http.Transport{
		TLSClientConfig:   tlsCfg,
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(pctx, method, u.String(), nil)
	if err != nil {
		res.FailureReason = fmt.Sprintf("build probe request: %v", err)
		return res
	}
	if sni := strings.TrimSpace(target.ServerName); sni != "" {
		req.Host = sni
	}
	req.Header.Set("User-Agent", "RawGo-SyntheticProbe/1.0")

	resp, err := client.Do(req)
	res.LatencyMS = float64(time.Since(started).Microseconds()) / 1000.0
	if err != nil {
		res.FailureReason = fmt.Sprintf("http request failed: %v", err)
		return res
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	res.StatusCode = resp.StatusCode

	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		leaf := resp.TLS.PeerCertificates[0]
		res.TLSObserved = true
		res.TLSNotAfter = leaf.NotAfter.UTC()
		daysLeft := leaf.NotAfter.Sub(now).Hours() / 24.0
		res.TLSExpiresInDays = math.Round(daysLeft*100) / 100
		if daysLeft <= float64(warnDays) {
			res.TLSExpiringSoon = true
		}
	}

	if resp.StatusCode < minStatus || resp.StatusCode > maxStatus {
		res.FailureReason = fmt.Sprintf("unexpected status %d (expected %d..%d)", resp.StatusCode, minStatus, maxStatus)
		return res
	}
	if want := target.ExpectSubstring; want != "" && !strings.Contains(string(bodyBytes), want) {
		res.FailureReason = fmt.Sprintf("response body missing expected substring %q", want)
		return res
	}
	res.Healthy = true
	return res
}

func sanitizeMetricSuffix(raw string) string {
	var sb strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('_')
		}
	}
	out := strings.Trim(sb.String(), "_")
	if out == "" {
		return "default"
	}
	return out
}

// RecordSyntheticProbeMetrics updates gauges, counters, and latency histograms in reg for res.
func RecordSyntheticProbeMetrics(reg *MetricsRegistry, probeID string, res SyntheticProbeResult) {
	if reg == nil {
		return
	}
	sfx := sanitizeMetricSuffix(probeID)
	reg.Counter("synthetic_probes_runs_total").Inc()
	if res.Healthy {
		reg.Gauge("synthetic_probe_up_" + sfx).Set(1)
	} else {
		reg.Gauge("synthetic_probe_up_" + sfx).Set(0)
		reg.Counter("synthetic_probes_failures_total").Inc()
	}
	reg.Histogram("synthetic_probe_latency_ms", 5, 10, 25, 50, 100, 250, 500, 1000, 2500).Observe(res.LatencyMS)
	if res.TLSObserved {
		reg.Gauge("synthetic_probe_tls_days_remaining_" + sfx).Set(int64(math.Floor(res.TLSExpiresInDays)))
	}
}

// OpenMetricsText renders all metrics in reg in OpenMetrics 1.0 text format terminated with "# EOF\n".
func (m *MetricsRegistry) OpenMetricsText() string {
	base := m.PrometheusText()
	if !strings.HasSuffix(base, "\n") && base != "" {
		base += "\n"
	}
	return base + "# EOF\n"
}

// ConstantTimeSHA256TokenVerifier returns a bearer-token predicate comparing SHA-256 digests in constant time.
func ConstantTimeSHA256TokenVerifier(validDigestsHex []string) func(rawToken string) bool {
	decoded := make([][32]byte, 0, len(validDigestsHex))
	for _, h := range validDigestsHex {
		clean := strings.ToLower(strings.TrimSpace(h))
		if len(clean) != 64 {
			continue
		}
		var digest [32]byte
		ok := true
		for i := 0; i < 32; i++ {
			hi, ok1 := hexNibble(clean[i*2])
			lo, ok2 := hexNibble(clean[i*2+1])
			if !ok1 || !ok2 {
				ok = false
				break
			}
			digest[i] = (hi << 4) | lo
		}
		if ok {
			decoded = append(decoded, digest)
		}
	}
	return func(rawToken string) bool {
		tok := strings.TrimSpace(rawToken)
		if tok == "" || len(decoded) == 0 {
			return false
		}
		got := sha256.Sum256([]byte(tok))
		matched := 0
		for _, want := range decoded {
			matched |= subtle.ConstantTimeCompare(got[:], want[:])
		}
		return matched == 1
	}
}

func hexNibble(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	default:
		return 0, false
	}
}

// OpenMetricsHandler serves bearer-token-protected OpenMetrics 1.0 / Prometheus 0.0.4 metrics from reg.
func OpenMetricsHandler(reg *MetricsRegistry, verifyBearer func(rawToken string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reg == nil {
			http.Error(w, "metrics registry unavailable", http.StatusServiceUnavailable)
			return
		}
		if verifyBearer != nil {
			authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
			const pfx = "Bearer "
			if !strings.HasPrefix(authHdr, pfx) || !verifyBearer(strings.TrimSpace(authHdr[len(pfx):])) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
				http.Error(w, "unauthorized metrics scrape", http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		if strings.Contains(r.Header.Get("Accept"), "application/openmetrics-text") {
			w.Header().Set("Content-Type", "application/openmetrics-text; version=1.0.0; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		}
		_, _ = io.WriteString(w, reg.OpenMetricsText())
	})
}
