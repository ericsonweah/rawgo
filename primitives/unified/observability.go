package unified

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified/uhttp"
	"github.com/ericsonweah/rawgo/primitives/unified/utcp"
	"github.com/ericsonweah/rawgo/primitives/unified/uudp"
	"github.com/ericsonweah/rawgo/primitives/unified/uws"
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
	AcceptedTCPConns                 atomic.Uint64
	ActiveTCPConns                   atomic.Int64
	RejectedTCPConnsOverload         atomic.Uint64
	RejectedTCPConnsPerIP            atomic.Uint64
	PendingClassifications           atomic.Int64
	TLSHandshakeSuccesses            atomic.Uint64
	TLSHandshakeFailures             atomic.Uint64
	ClientIdentityRejections         atomic.Uint64
	PlaintextRejections              atomic.Uint64
	UnexpectedTLSRejections          atomic.Uint64
	ClassifiedHTTP1Conns             atomic.Uint64
	ClassifiedH2Conns                atomic.Uint64
	ClassifiedH2CConns               atomic.Uint64
	ClassifiedTCPEnvelopeConns       atomic.Uint64
	ClassifiedCustomTCPConns         atomic.Uint64
	RejectedCustomTCPServiceOverload atomic.Uint64
	CustomTCPIdleTimeouts            atomic.Uint64
	UnknownProtocolRejections        atomic.Uint64
	AmbiguousProtocolRejections      atomic.Uint64
	SilentClientRejections           atomic.Uint64
	ClassificationTimeouts           atomic.Uint64
	TruncatedHandshakes              atomic.Uint64
	CustomUDPPacketsHandled          atomic.Uint64
	CustomUDPTruncatedDropped        atomic.Uint64
	CustomUDPOverloadDropped         atomic.Uint64
	CustomUDPAmplificationBlocked    atomic.Uint64
	CustomUDPPanicsRecovered         atomic.Uint64
	DiagnosticsAuthorizedRequests    atomic.Uint64
	DiagnosticsRejectedRequests      atomic.Uint64
	ProxyAcceptedConns               atomic.Uint64
	ProxyRejectedConns               atomic.Uint64
	QUICPacketsHandled               atomic.Uint64
	ShutdownCount                    atomic.Uint64
	ShutdownTimeouts                 atomic.Uint64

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
	BoundAddr                        string                `json:"bound_addr"`
	BoundPort                        int                   `json:"bound_port"`
	Ready                            bool                  `json:"ready"`
	Draining                         bool                  `json:"draining"`
	AcceptedTCPConns                 uint64                `json:"accepted_tcp_conns"`
	ActiveTCPConns                   int64                 `json:"active_tcp_conns"`
	RejectedTCPConnsOverload         uint64                `json:"rejected_tcp_conns_overload"`
	RejectedTCPConnsPerIP            uint64                `json:"rejected_tcp_conns_per_ip"`
	PendingClassifications           int64                 `json:"pending_classifications"`
	TLSHandshakeSuccesses            uint64                `json:"tls_handshake_successes"`
	TLSHandshakeFailures             uint64                `json:"tls_handshake_failures"`
	ClientIdentityRejections         uint64                `json:"client_identity_rejections"`
	PlaintextRejections              uint64                `json:"plaintext_rejections"`
	UnexpectedTLSRejections          uint64                `json:"unexpected_tls_rejections"`
	ClassifiedHTTP1Conns             uint64                `json:"classified_http1_conns"`
	ClassifiedH2Conns                uint64                `json:"classified_h2_conns"`
	ClassifiedH2CConns               uint64                `json:"classified_h2c_conns"`
	ClassifiedTCPEnvelopeConns       uint64                `json:"classified_tcp_envelope_conns"`
	ClassifiedCustomTCPConns         uint64                `json:"classified_custom_tcp_conns"`
	RejectedCustomTCPServiceOverload uint64                `json:"rejected_custom_tcp_service_overload"`
	CustomTCPIdleTimeouts            uint64                `json:"custom_tcp_idle_timeouts"`
	UnknownProtocolRejections        uint64                `json:"unknown_protocol_rejections"`
	AmbiguousProtocolRejections      uint64                `json:"ambiguous_protocol_rejections"`
	SilentClientRejections           uint64                `json:"silent_client_rejections"`
	ClassificationTimeouts           uint64                `json:"classification_timeouts"`
	TruncatedHandshakes              uint64                `json:"truncated_handshakes"`
	ClassificationLatencyP50Micros   int64                 `json:"classification_latency_p50_us"`
	ClassificationLatencyP95Micros   int64                 `json:"classification_latency_p95_us"`
	ClassificationLatencyP99Micros   int64                 `json:"classification_latency_p99_us"`
	CustomUDPPacketsHandled          uint64                `json:"custom_udp_packets_handled"`
	CustomUDPTruncatedDropped        uint64                `json:"custom_udp_truncated_dropped"`
	CustomUDPOverloadDropped         uint64                `json:"custom_udp_overload_dropped"`
	CustomUDPAmplificationBlocked    uint64                `json:"custom_udp_amplification_blocked"`
	CustomUDPPanicsRecovered         uint64                `json:"custom_udp_panics_recovered"`
	DiagnosticsAuthorizedRequests    uint64                `json:"diagnostics_authorized_requests"`
	DiagnosticsRejectedRequests      uint64                `json:"diagnostics_rejected_requests"`
	ProxyAcceptedConns               uint64                `json:"proxy_accepted_conns"`
	ProxyRejectedConns               uint64                `json:"proxy_rejected_conns"`
	QUICPacketsHandled               uint64                `json:"quic_packets_handled"`
	ActiveCPU                        int64                 `json:"active_cpu"`
	QueuedCPU                        int64                 `json:"queued_cpu"`
	CompletedCPU                     uint64                `json:"completed_cpu"`
	RejectedCPU                      uint64                `json:"rejected_cpu"`
	CancelledCPU                     uint64                `json:"cancelled_cpu"`
	ShutdownCount                    uint64                `json:"shutdown_count"`
	ShutdownTimeouts                 uint64                `json:"shutdown_timeouts"`
	HTTP                             uhttp.MetricsSnapshot `json:"http"`
	WS                               uws.MetricsSnapshot   `json:"ws"`
	TCP                              utcp.MetricsSnapshot  `json:"tcp"`
	UDP                              uudp.MetricsSnapshot  `json:"udp"`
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

// ProtocolsHandler returns an HTTP handler reporting the unified protocol support matrix,
// platform/address-family matrix, independent UDP delivery semantics, and active services on the shared port.
func (s *Server) ProtocolsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_ = uhttp.JSON(w, http.StatusOK, map[string]any{
			"version":           Version,
			"addr":              s.Addr(),
			"port":              s.Port(),
			"tls_mode":          s.cfg.TLSMode.String(),
			"http_enabled":      s.cfg.EnableHTTP,
			"ws_enabled":        s.cfg.EnableWS,
			"ws_path":           s.cfg.WSPath,
			"tcp_enabled":       s.cfg.EnableTCP,
			"udp_enabled":       s.cfg.EnableUDP,
			"tcp_services":      s.RegisteredTCPServiceNames(),
			"udp_services":      s.RegisteredUDPServiceNames(),
			"matrix":            ProtocolSupportMatrix(),
			"platform_matrix":   PlatformSupportMatrix(),
			"udp_semantics":     DefaultUDPDeliverySemantics(),
		})
	}
}

// AuthorizeDiagnostics wraps next in an opt-in, separately authorized diagnostic guard enforcing
// DiagnosticsConfig (constant-time BearerToken/HeaderName verification, CIDR allowlist, mTLS client cert,
// and custom Authorizer).
func (s *Server) AuthorizeDiagnostics(cfg DiagnosticsConfig, next http.HandlerFunc) http.HandlerFunc {
	var parsedCIDRs []*net.IPNet
	var parsedIPs []net.IP
	for _, raw := range cfg.AllowedCIDRs {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, cidr, err := net.ParseCIDR(clean); err == nil && cidr != nil {
			parsedCIDRs = append(parsedCIDRs, cidr)
		} else if ip := net.ParseIP(clean); ip != nil {
			parsedIPs = append(parsedIPs, ip)
		}
	}

	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !cfg.Enabled {
			s.metrics.DiagnosticsRejectedRequests.Add(1)
			_ = uhttp.JSON(w, http.StatusNotFound, map[string]any{
				"error": ErrDiagnosticsDisabled.Error(),
				"code":  string(ErrCodeDiagnosticsDisabled),
			})
			return
		}

		// Check CIDR / IP allowlist if configured.
		if len(parsedCIDRs) > 0 || len(parsedIPs) > 0 {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				host = r.RemoteAddr
			}
			peerIP := net.ParseIP(strings.Trim(host, "[]"))
			allowed := false
			if peerIP != nil {
				for _, ip := range parsedIPs {
					if ip.Equal(peerIP) {
						allowed = true
						break
					}
				}
				if !allowed {
					for _, cidr := range parsedCIDRs {
						if cidr.Contains(peerIP) {
							allowed = true
							break
						}
					}
				}
			}
			if !allowed {
				s.metrics.DiagnosticsRejectedRequests.Add(1)
				s.emitDiagnostic(DiagnosticEvent{
					Type:       EventSecurityRejected,
					Transport:  "http",
					Protocol:   "diagnostics",
					RemoteAddr: r.RemoteAddr,
					ErrorCode:  ErrCodeDiagnosticsUnauthorized,
					Error:      "remote IP outside DiagnosticsConfig.AllowedCIDRs",
				})
				_ = uhttp.JSON(w, http.StatusForbidden, map[string]any{
					"error": ErrDiagnosticsUnauthorized.Error(),
					"code":  string(ErrCodeDiagnosticsUnauthorized),
				})
				return
			}
		}

		// Check mTLS client certificate if required.
		if cfg.RequireMTLSClientCert {
			if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
				s.metrics.DiagnosticsRejectedRequests.Add(1)
				_ = uhttp.JSON(w, http.StatusForbidden, map[string]any{
					"error": "mTLS client certificate required for diagnostics",
					"code":  string(ErrCodeDiagnosticsUnauthorized),
				})
				return
			}
		}

		// Check constant-time BearerToken / custom header token if configured.
		if cfg.BearerToken != "" {
			candidate := ""
			if cfg.HeaderName != "" {
				candidate = strings.TrimSpace(r.Header.Get(cfg.HeaderName))
			}
			if candidate == "" {
				authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
				if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
					candidate = strings.TrimSpace(authHdr[len("bearer "):])
				}
			}
			if len(candidate) == 0 || subtle.ConstantTimeCompare([]byte(candidate), []byte(cfg.BearerToken)) != 1 {
				s.metrics.DiagnosticsRejectedRequests.Add(1)
				w.Header().Set("WWW-Authenticate", `Bearer realm="rawgo-unified-diagnostics"`)
				s.emitDiagnostic(DiagnosticEvent{
					Type:       EventSecurityRejected,
					Transport:  "http",
					Protocol:   "diagnostics",
					RemoteAddr: r.RemoteAddr,
					ErrorCode:  ErrCodeDiagnosticsUnauthorized,
					Error:      "missing or invalid diagnostic bearer token",
				})
				_ = uhttp.JSON(w, http.StatusUnauthorized, map[string]any{
					"error": ErrDiagnosticsUnauthorized.Error(),
					"code":  string(ErrCodeDiagnosticsUnauthorized),
				})
				return
			}
		}

		if cfg.Authorizer != nil && !cfg.Authorizer(r) {
			s.metrics.DiagnosticsRejectedRequests.Add(1)
			_ = uhttp.JSON(w, http.StatusForbidden, map[string]any{
				"error": ErrDiagnosticsUnauthorized.Error(),
				"code":  string(ErrCodeDiagnosticsUnauthorized),
			})
			return
		}

		s.metrics.DiagnosticsAuthorizedRequests.Add(1)
		next(w, r)
	}
}

// MountAuthorizedDiagnostics explicitly mounts opt-in, separately authorized administrative and
// diagnostic endpoints (<prefix>/healthz, <prefix>/readyz, <prefix>/metrics, <prefix>/protocols)
// onto the unified HTTP router. Requires cfg.Enabled == true and at least one authorization control
// (BearerToken, AllowedCIDRs, RequireMTLSClientCert, or Authorizer).
func (s *Server) MountAuthorizedDiagnostics(prefix string, cfg DiagnosticsConfig) error {
	if !cfg.Enabled {
		return ErrDiagnosticsDisabled
	}
	if cfg.BearerToken == "" && len(cfg.AllowedCIDRs) == 0 && !cfg.RequireMTLSClientCert && cfg.Authorizer == nil {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "http",
			Message:   "MountAuthorizedDiagnostics requires at least one explicit authorization guard (BearerToken, AllowedCIDRs, RequireMTLSClientCert, or Authorizer)",
		}
	}
	base := "/" + strings.Trim(strings.TrimSpace(prefix), "/")
	if base == "/" {
		base = "/_unified"
	}
	if cfg.AllowPublicLiveness {
		s.HTTP().Get(base+"/healthz", s.HealthHandler())
		s.HTTP().Get(base+"/readyz", s.ReadinessHandler())
	} else {
		s.HTTP().Get(base+"/healthz", s.AuthorizeDiagnostics(cfg, s.HealthHandler()))
		s.HTTP().Get(base+"/readyz", s.AuthorizeDiagnostics(cfg, s.ReadinessHandler()))
	}
	s.HTTP().Get(base+"/metrics", s.AuthorizeDiagnostics(cfg, s.MetricsHandler()))
	s.HTTP().Get(base+"/protocols", s.AuthorizeDiagnostics(cfg, s.ProtocolsHandler()))
	return nil
}
