package unified

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"rawgo.local/primitives/unified/uhttp"
	"rawgo.local/primitives/unified/utcp"
	"rawgo.local/primitives/unified/uudp"
	"rawgo.local/primitives/unified/uws"
)

// DiagnosticEventType identifies a lifecycle, classification, security, or shutdown event.
type DiagnosticEventType string

const (
	EventServerStarting       DiagnosticEventType = "unified.server.starting"
	EventServerReady          DiagnosticEventType = "unified.server.ready"
	EventServerStartupRollback DiagnosticEventType = "unified.server.startup_rollback"
	EventServerDraining       DiagnosticEventType = "unified.server.draining"
	EventServerStopped        DiagnosticEventType = "unified.server.stopped"
	EventConnAccepted         DiagnosticEventType = "unified.conn.accepted"
	EventConnRejected         DiagnosticEventType = "unified.conn.rejected"
	EventConnClassified       DiagnosticEventType = "unified.conn.classified"
	EventClassifyFailed       DiagnosticEventType = "unified.conn.classify_failed"
	EventTLSHandshakeFailed   DiagnosticEventType = "unified.tls.handshake_failed"
	EventSecurityRejected     DiagnosticEventType = "unified.security.rejected"
)

// DiagnosticEvent captures structured telemetry for unified server operations.
type DiagnosticEvent struct {
	Timestamp  time.Time           `json:"timestamp"`
	Type       DiagnosticEventType `json:"type"`
	Transport  string              `json:"transport,omitempty"`
	Protocol   string              `json:"protocol,omitempty"`
	LocalAddr  string              `json:"local_addr,omitempty"`
	RemoteAddr string              `json:"remote_addr,omitempty"`
	Duration   time.Duration       `json:"duration_ns,omitempty"`
	ErrorCode  ErrorCode           `json:"error_code,omitempty"`
	Error      string              `json:"error,omitempty"`
	Meta       map[string]string   `json:"meta,omitempty"`
}

// RedactSensitiveMap returns a copy of meta with sensitive credentials/tokens redacted.
func RedactSensitiveMap(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		kl := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(kl, "secret") ||
			strings.Contains(kl, "token") ||
			strings.Contains(kl, "password") ||
			strings.Contains(kl, "authorization") ||
			strings.Contains(kl, "cookie") ||
			strings.Contains(kl, "api_key") ||
			strings.Contains(kl, "apikey") ||
			strings.Contains(kl, "private_key") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

var classifyBucketBoundsMicros = [9]int64{10, 25, 50, 100, 250, 500, 1000, 5000, 25000}

// UnifiedMetrics collects lock-free atomic counters and classification latency histograms.
type UnifiedMetrics struct {
	AcceptedTCPConns            atomic.Uint64
	ActiveTCPConns              atomic.Int64
	RejectedTCPConnsOverload    atomic.Uint64
	RejectedTCPConnsPerIP       atomic.Uint64
	PendingClassifications      atomic.Int64
	TLSHandshakeSuccesses       atomic.Uint64
	TLSHandshakeFailures        atomic.Uint64
	PlaintextRejections         atomic.Uint64
	UnexpectedTLSRejections     atomic.Uint64
	ClassifiedHTTP1Conns        atomic.Uint64
	ClassifiedH2Conns           atomic.Uint64
	ClassifiedH2CConns          atomic.Uint64
	ClassifiedTCPEnvelopeConns  atomic.Uint64
	ClassifiedCustomTCPConns    atomic.Uint64
	UnknownProtocolRejections   atomic.Uint64
	AmbiguousProtocolRejections atomic.Uint64
	SilentClientRejections      atomic.Uint64
	ClassificationTimeouts      atomic.Uint64
	TruncatedHandshakes         atomic.Uint64
	CustomUDPPacketsHandled     atomic.Uint64
	ShutdownCount               atomic.Uint64
	ShutdownTimeouts            atomic.Uint64

	latencySamples atomic.Uint64
	latencyBuckets [10]atomic.Uint64
}

// RecordClassificationLatency records a TCP protocol classification duration.
func (m *UnifiedMetrics) RecordClassificationLatency(d time.Duration) {
	if m == nil {
		return
	}
	us := d.Microseconds()
	if us < 0 {
		us = 0
	}
	m.latencySamples.Add(1)
	for i, bound := range classifyBucketBoundsMicros {
		if us <= bound {
			m.latencyBuckets[i].Add(1)
			return
		}
	}
	m.latencyBuckets[9].Add(1)
}

func (m *UnifiedMetrics) percentileMicros(p float64) int64 {
	total := m.latencySamples.Load()
	if total == 0 {
		return 0
	}
	target := uint64(float64(total) * p)
	if target == 0 {
		target = 1
	}
	var cum uint64
	for i := 0; i < 9; i++ {
		cum += m.latencyBuckets[i].Load()
		if cum >= target {
			return classifyBucketBoundsMicros[i]
		}
	}
	return classifyBucketBoundsMicros[8] * 2
}

// UnifiedMetricsSnapshot is an immutable point-in-time snapshot of all unified server metrics.
type UnifiedMetricsSnapshot struct {
	BoundAddr                      string                `json:"bound_addr"`
	BoundPort                      int                   `json:"bound_port"`
	Ready                          bool                  `json:"ready"`
	Draining                       bool                  `json:"draining"`
	AcceptedTCPConns               uint64                `json:"accepted_tcp_conns"`
	ActiveTCPConns                 int64                 `json:"active_tcp_conns"`
	RejectedTCPConnsOverload       uint64                `json:"rejected_tcp_conns_overload"`
	RejectedTCPConnsPerIP          uint64                `json:"rejected_tcp_conns_per_ip"`
	PendingClassifications         int64                 `json:"pending_classifications"`
	TLSHandshakeSuccesses          uint64                `json:"tls_handshake_successes"`
	TLSHandshakeFailures           uint64                `json:"tls_handshake_failures"`
	PlaintextRejections            uint64                `json:"plaintext_rejections"`
	UnexpectedTLSRejections        uint64                `json:"unexpected_tls_rejections"`
	ClassifiedHTTP1Conns           uint64                `json:"classified_http1_conns"`
	ClassifiedH2Conns              uint64                `json:"classified_h2_conns"`
	ClassifiedH2CConns             uint64                `json:"classified_h2c_conns"`
	ClassifiedTCPEnvelopeConns     uint64                `json:"classified_tcp_envelope_conns"`
	ClassifiedCustomTCPConns       uint64                `json:"classified_custom_tcp_conns"`
	UnknownProtocolRejections      uint64                `json:"unknown_protocol_rejections"`
	AmbiguousProtocolRejections    uint64                `json:"ambiguous_protocol_rejections"`
	SilentClientRejections         uint64                `json:"silent_client_rejections"`
	ClassificationTimeouts         uint64                `json:"classification_timeouts"`
	TruncatedHandshakes            uint64                `json:"truncated_handshakes"`
	ClassificationLatencyP50Micros int64                 `json:"classification_latency_p50_us"`
	ClassificationLatencyP95Micros int64                 `json:"classification_latency_p95_us"`
	ClassificationLatencyP99Micros int64                 `json:"classification_latency_p99_us"`
	CustomUDPPacketsHandled        uint64                `json:"custom_udp_packets_handled"`
	ShutdownCount                  uint64                `json:"shutdown_count"`
	ShutdownTimeouts               uint64                `json:"shutdown_timeouts"`
	HTTP                           uhttp.MetricsSnapshot `json:"http"`
	WS                             uws.MetricsSnapshot   `json:"ws"`
	TCP                            utcp.MetricsSnapshot  `json:"tcp"`
	UDP                            uudp.MetricsSnapshot  `json:"udp"`
}

func (s *Server) emitDiagnostic(ev DiagnosticEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if len(ev.Meta) > 0 {
		ev.Meta = RedactSensitiveMap(ev.Meta)
	}
	if s.cfg.Logger != nil {
		attrs := []slog.Attr{
			slog.String("event_type", string(ev.Type)),
		}
		if ev.Transport != "" {
			attrs = append(attrs, slog.String("transport", ev.Transport))
		}
		if ev.Protocol != "" {
			attrs = append(attrs, slog.String("protocol", ev.Protocol))
		}
		if ev.LocalAddr != "" {
			attrs = append(attrs, slog.String("local_addr", ev.LocalAddr))
		}
		if ev.RemoteAddr != "" {
			attrs = append(attrs, slog.String("remote_addr", ev.RemoteAddr))
		}
		if ev.Duration > 0 {
			attrs = append(attrs, slog.Duration("duration", ev.Duration))
		}
		if ev.ErrorCode != "" {
			attrs = append(attrs, slog.String("error_code", string(ev.ErrorCode)))
		}
		if ev.Error != "" {
			attrs = append(attrs, slog.String("error", ev.Error))
		}
		level := slog.LevelInfo
		if ev.ErrorCode != "" || ev.Error != "" {
			level = slog.LevelWarn
		}
		s.cfg.Logger.LogAttrs(context.Background(), level, string(ev.Type), attrs...)
	}
	if s.cfg.EventHook != nil {
		s.cfg.EventHook(ev)
	}
}

// HealthHandler returns an HTTP handler reporting server liveness.
func (s *Server) HealthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = uhttp.JSON(w, http.StatusOK, map[string]any{
			"status": "ok",
			"addr":   s.Addr(),
			"port":   s.Port(),
		})
	}
}

// ReadinessHandler returns an HTTP handler reporting 200 OK only when all configured
// transports (TCP and UDP) are bound and actively serving, and 503 when not ready or draining.
func (s *Server) ReadinessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if !s.Ready() || s.IsDraining() {
			w.Header().Set("Retry-After", "2")
			_ = uhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{
				"status":   "not_ready",
				"ready":    s.Ready(),
				"draining": s.IsDraining(),
			})
			return
		}
		_ = uhttp.JSON(w, http.StatusOK, map[string]any{
			"status":   "ready",
			"ready":    true,
			"draining": false,
			"addr":     s.Addr(),
			"port":     s.Port(),
		})
	}
}

// MetricsHandler returns an HTTP handler that serializes the full UnifiedMetricsSnapshot as JSON.
func (s *Server) MetricsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = uhttp.JSON(w, http.StatusOK, s.MetricsSnapshot())
	}
}

// ProtocolsHandler returns an HTTP handler reporting the unified protocol support matrix
// and active services on the shared port.
func (s *Server) ProtocolsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = uhttp.JSON(w, http.StatusOK, map[string]any{
			"addr":         s.Addr(),
			"port":         s.Port(),
			"tls_mode":     s.cfg.TLSMode.String(),
			"http_enabled": s.cfg.EnableHTTP,
			"ws_enabled":   s.cfg.EnableWS,
			"ws_path":      s.cfg.WSPath,
			"tcp_enabled":  s.cfg.EnableTCP,
			"udp_enabled":  s.cfg.EnableUDP,
			"tcp_services": s.RegisteredTCPServiceNames(),
			"udp_services": s.RegisteredUDPServiceNames(),
			"matrix":       ProtocolSupportMatrix(),
		})
	}
}
