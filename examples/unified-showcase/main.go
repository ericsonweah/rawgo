package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified"
)

// DomainOperationRequest is a transport-independent business request reusable across
// HTTP, WebSocket, Custom TCP, and UDP handlers.
type DomainOperationRequest struct {
	Action string `json:"action"`
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
}

// DomainOperationResponse is the transport-independent business result.
type DomainOperationResponse struct {
	Transport string `json:"transport"`
	Action    string `json:"action"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	Seq       uint64 `json:"seq"`
}

// CommandEngine holds shared domain state accessed concurrently across HTTP, WS, TCP, and UDP.
type CommandEngine struct {
	mu    sync.RWMutex
	store map[string]string
	seq   atomic.Uint64
}

func NewCommandEngine() *CommandEngine {
	return &CommandEngine{
		store: map[string]string{
			"cluster.mode": "unified-single-port",
		},
	}
}

func (e *CommandEngine) Execute(transport string, req DomainOperationRequest) DomainOperationResponse {
	seq := e.seq.Add(1)
	action := strings.ToUpper(strings.TrimSpace(req.Action))
	key := strings.TrimSpace(req.Key)
	if key == "" {
		key = "default"
	}

	var outVal string
	switch action {
	case "SET":
		e.mu.Lock()
		e.store[key] = req.Value
		outVal = req.Value
		e.mu.Unlock()
	case "GET":
		e.mu.RLock()
		outVal = e.store[key]
		e.mu.RUnlock()
	default:
		action = "ECHO"
		outVal = req.Value
	}

	return DomainOperationResponse{
		Transport: transport,
		Action:    action,
		Key:       key,
		Value:     outVal,
		Seq:       seq,
	}
}

// ShowcaseApp bundles the unified multiprotocol server and the shared domain engine.
type ShowcaseApp struct {
	Server          *unified.Server
	Engine          *CommandEngine
	BrowserReportCh chan string
}

// NewShowcaseApp builds a unified multiprotocol server serving HTTP, WebSocket, Custom TCP,
// and UDP on the exact same configured local IP and port.
func NewShowcaseApp(addr string) (*ShowcaseApp, error) {
	srv, err := unified.New(
		unified.WithAddr(addr),
		unified.WithClassificationBounds(3*time.Second, 64, 256),
	)
	if err != nil {
		return nil, err
	}

	engine := NewCommandEngine()
	app := &ShowcaseApp{
		Server:          srv,
		Engine:          engine,
		BrowserReportCh: make(chan string, 4),
	}

	if err := app.registerRoutes(); err != nil {
		return nil, err
	}
	return app, nil
}

func (a *ShowcaseApp) registerRoutes() error {
	// 1. Native Go http.Handler interoperability (/stdlib/echo)
	stdlibHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"handler": "net/http.HandlerFunc",
			"path":    r.URL.Path,
			"query":   r.URL.RawQuery,
			"addr":    a.Server.Addr(),
		})
	})
	a.Server.HandleHTTP("/stdlib/echo", stdlibHandler)

	// 2. HTTP routes on the unified port
	a.Server.HTTP().Get("/", a.handleDashboardHTML)
	a.Server.HTTP().Get("/healthz", a.Server.HealthHandler())
	a.Server.HTTP().Get("/readyz", a.Server.ReadinessHandler())
	a.Server.HTTP().Get("/metrics", a.Server.MetricsHandler())
	a.Server.HTTP().Get("/protocols", a.Server.ProtocolsHandler())
	a.Server.HTTP().Post("/api/browser-report", a.handleBrowserReport)

	a.Server.HTTP().Post("/api/op", func(w http.ResponseWriter, r *http.Request) {
		req, err := unified.DecodeJSON[DomainOperationRequest](w, r)
		if err != nil {
			unified.WriteHTTPError(w, r, err)
			return
		}
		res := a.Engine.Execute("http", req)
		// Broadcast update over WebSocket hub room "ops.live"
		if env, err := unified.NewWSEventEnvelope("ops.updated", res); err == nil {
			_, _, _ = a.Server.WSHub().PublishToRoom(r.Context(), nil, "default", "ops.live", env, false)
		}
		_ = unified.JSON(w, http.StatusOK, res)
	})

	// 3. WebSocket Envelope v1 routes on the unified port (/ws)
	a.Server.WS().On("ops.exec", func(c *unified.WSContext) error {
		var req DomainOperationRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyError(400, "BAD_PAYLOAD", err.Error())
		}
		res := a.Engine.Execute("websocket", req)
		if env, err := unified.NewWSEventEnvelope("ops.updated", res); err == nil {
			_, _, _ = a.Server.WSHub().PublishToRoom(c.Context(), nil, "default", "ops.live", env, false)
		}
		return c.Reply(200, res)
	})

	a.Server.WS().On("rooms.join", func(c *unified.WSContext) error {
		var p struct {
			Room string `json:"room"`
		}
		if err := c.Bind(&p); err != nil || p.Room == "" {
			p.Room = "ops.live"
		}
		if err := a.Server.WSHub().JoinRoom(c.Context(), c.Session(), p.Room); err != nil {
			return c.ReplyError(400, "JOIN_FAILED", err.Error())
		}
		return c.Reply(200, map[string]any{"joined": p.Room, "addr": a.Server.Addr()})
	})

	// 4. Custom TCP routes:
	// 4a. RawGo TCP Envelope v1 ("RT\x01" binary multiplexed framing)
	a.Server.TCP().Route("OP.EXEC", func(c *unified.TCPContext) error {
		var req DomainOperationRequest
		if err := c.Bind(&req); err != nil {
			return c.ReplyString(400, err.Error())
		}
		res := a.Engine.Execute("tcp-envelope", req)
		return c.ReplyJSON(200, res)
	})

	// 4b. Custom Line-Framed TCP Service selected by "LINE " prefix on the same TCP listener
	lineRouter := unified.NewTCPRouter()
	lineRouter.Route("LINE SET :key :value", func(c *unified.TCPContext) error {
		res := a.Engine.Execute("tcp-line", DomainOperationRequest{
			Action: "SET",
			Key:    c.Param("key"),
			Value:  c.Param("value"),
		})
		return c.Conn.SendFrame([]byte(fmt.Sprintf("OK transport=%s seq=%d key=%s val=%s", res.Transport, res.Seq, res.Key, res.Value)))
	})
	lineRouter.Route("LINE GET :key", func(c *unified.TCPContext) error {
		res := a.Engine.Execute("tcp-line", DomainOperationRequest{
			Action: "GET",
			Key:    c.Param("key"),
		})
		return c.Conn.SendFrame([]byte(fmt.Sprintf("OK transport=%s seq=%d key=%s val=%s", res.Transport, res.Seq, res.Key, res.Value)))
	})
	err := a.Server.RegisterTCPService(unified.TCPService{
		Name:       "line-kv",
		Prefix:     []byte("LINE "),
		Framer:     unified.NewTCPLineFramer('\n'),
		Classifier: unified.TCPCommandLineClassifier{},
		Router:     lineRouter,
	})
	if err != nil {
		return err
	}

	// 5. UDP routes on the companion UDP socket bound to the exact same IP and port:
	// 5a. RawGo UDP Envelope v1 ("RU" binary correlated datagram RPC)
	a.Server.UDP().Route("OP.EXEC", func(c *unified.UDPContext) error {
		var req DomainOperationRequest
		if err := c.BindJSON(&req); err != nil {
			return c.ReplyError(unified.UDPErrCodeBadRequest, err.Error())
		}
		res := a.Engine.Execute("udp-envelope", req)
		return c.ReplyJSON(unified.UDPStatusOK, res)
	})

	// 5b. Custom Prefix UDP Datagram Service ("DGRAM:<action>:<key>:<val>")
	return a.Server.RegisterUDPService(unified.UDPService{
		Name: "dgram-kv",
		Matcher: func(payload []byte) bool {
			return strings.HasPrefix(string(payload), "DGRAM:")
		},
		Handler: func(_ context.Context, pc net.PacketConn, addr net.Addr, payload []byte) error {
			trimmed := strings.TrimPrefix(string(payload), "DGRAM:")
			parts := strings.SplitN(trimmed, ":", 3)
			req := DomainOperationRequest{Action: "GET", Key: "default"}
			if len(parts) >= 1 {
				req.Action = parts[0]
			}
			if len(parts) >= 2 {
				req.Key = parts[1]
			}
			if len(parts) == 3 {
				req.Value = parts[2]
			}
			res := a.Engine.Execute("udp-dgram", req)
			reply := fmt.Sprintf("DGRAM_ACK:%s:%s:%s:%d", res.Transport, res.Key, res.Value, res.Seq)
			_, err := pc.WriteTo([]byte(reply), addr)
			return err
		},
	})
}

func (a *ShowcaseApp) handleDashboardHTML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>RawGo Unified Multiprotocol Showcase</title>
<style>
  body { font-family: system-ui, sans-serif; margin: 2rem; background: #0f172a; color: #f8fafc; }
  .card { background: #1e293b; border: 1px solid #334155; border-radius: 8px; padding: 1.25rem; margin-bottom: 1rem; }
  button { background: #3b82f6; color: #fff; border: none; padding: 0.5rem 1rem; border-radius: 4px; cursor: pointer; margin-right: 0.5rem; }
  pre { background: #020617; padding: 0.75rem; border-radius: 6px; overflow-x: auto; }
  .badge { display: inline-block; padding: 0.2rem 0.6rem; border-radius: 4px; background: #059669; font-weight: 600; }
</style>
</head>
<body>
  <h1>RawGo Unified Server <span id="endpoint-badge" class="badge">%s</span></h1>
  <div class="card">
    <h2>Interactive Browser Verification (HTTP + WebSocket on Shared Port)</h2>
    <button id="btn-http-op">Run HTTP POST /api/op</button>
    <button id="btn-ws-op">Run WebSocket RPC (ops.exec)</button>
    <button id="btn-refresh-metrics">Refresh Unified Metrics</button>
    <p>WebSocket Status: <strong id="ws-status">connecting...</strong></p>
    <pre id="op-output">Waiting for operations...</pre>
  </div>
  <div class="card">
    <h2>Live Unified Telemetry Snapshot</h2>
    <pre id="metrics-output">Loading...</pre>
  </div>
  <script src="/rawgo-ws.js"></script>
  <script>
    const statusEl = document.getElementById('ws-status');
    const outEl = document.getElementById('op-output');
    const metricsEl = document.getElementById('metrics-output');
    const scheme = location.protocol === 'https:' ? 'wss://' : 'ws://';
    const wsClient = new RawGoWSClient(scheme + location.host + '/ws', { reconnect: false });

    wsClient.on('ops.updated', (payload) => {
      outEl.textContent = 'Event [ops.updated]: ' + JSON.stringify(payload);
    });

    document.getElementById('btn-http-op').addEventListener('click', async () => {
      const resp = await fetch('/api/op', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'SET', key: 'browser.http', value: 'verified-over-http' })
      });
      const data = await resp.json();
      outEl.textContent = 'HTTP Response: ' + JSON.stringify(data);
    });

    document.getElementById('btn-ws-op').addEventListener('click', async () => {
      const res = await wsClient.call('ops.exec', { action: 'SET', key: 'browser.ws', value: 'verified-over-ws' });
      outEl.textContent = 'WS RPC Response: ' + JSON.stringify(res.payload);
    });

    async function refreshMetrics() {
      const resp = await fetch('/metrics');
      const data = await resp.json();
      metricsEl.textContent = JSON.stringify(data, null, 2);
    }
    document.getElementById('btn-refresh-metrics').addEventListener('click', refreshMetrics);

    wsClient.onLifecycle('open', () => {
      statusEl.textContent = 'connected';
    });

    wsClient.connect().then(async () => {
      statusEl.textContent = 'connected';
      await wsClient.call('rooms.join', { room: 'ops.live' });
      const rpcRes = await wsClient.call('ops.exec', { action: 'GET', key: 'browser.check' });
      outEl.textContent = 'WS RPC Verified: ' + JSON.stringify(rpcRes.payload);
      await refreshMetrics();
    }).catch((err) => {
      statusEl.textContent = 'error: ' + (err && err.message ? err.message : 'ws-failed');
    }).finally(() => {
      fetch('/api/browser-report', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dom: document.documentElement.outerHTML })
      }).catch(() => {});
    });
  </script>
</body>
</html>`, a.Server.Addr())
}

func (a *ShowcaseApp) handleBrowserReport(w http.ResponseWriter, r *http.Request) {
	payload, err := unified.DecodeJSON[struct {
		DOM string `json:"dom"`
	}](w, r)
	if err == nil && payload.DOM != "" {
		select {
		case a.BrowserReportCh <- payload.DOM:
		default:
		}
	}
	_ = unified.JSON(w, http.StatusOK, map[string]bool{"recorded": true})
}

// SecureShowcaseBundle holds a TLS-enabled unified server and its separate UDP security credentials.
type SecureShowcaseBundle struct {
	Server       *unified.Server
	CertPEM      []byte
	KeyPEM       []byte
	ClientTLS    *tls.Config
	UDPProtector *unified.UDPPacketProtector
}

// NewSecureShowcaseServer builds a unified server with TLSModeRequired on TCP (serving HTTPS,
// WSS, and TLS ALPN Custom TCP) and separate CookieProtector + AES-256-GCM PacketProtector on UDP.
func NewSecureShowcaseServer(addr string) (*SecureShowcaseBundle, error) {
	certPEM, keyPEM, pool, err := generateSelfSignedCert()
	if err != nil {
		return nil, err
	}

	secretKey := []byte("0123456789abcdef0123456789abcdef") // 32-byte AES-256 key
	protector, err := unified.NewUDPPacketProtector(unified.UDPSecurityModeAESGCM, "k1", secretKey, 5*time.Minute, 64)
	if err != nil {
		return nil, err
	}
	cookieProtector, err := unified.NewUDPCookieProtector(secretKey, 30*time.Second)
	if err != nil {
		return nil, err
	}

	cfg := unified.DefaultServerConfig()
	cfg.Addr = addr
	cfg.TLS = &unified.TLSConfig{
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
	}
	cfg.TLSMode = unified.TLSModeRequired

	srv, err := unified.NewServer(cfg)
	if err != nil {
		return nil, err
	}

	srv.HTTP().Get("/secure/info", func(w http.ResponseWriter, r *http.Request) {
		_ = unified.JSON(w, http.StatusOK, map[string]any{
			"https": r.TLS != nil && r.TLS.HandshakeComplete,
			"alpn":  r.TLS.NegotiatedProtocol,
			"addr":  srv.Addr(),
		})
	})

	srv.WS().On("secure.echo", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{
			"wss":     true,
			"payload": c.Envelope().Payload,
		})
	})

	srv.TCP().Route("SECURE.PING", func(c *unified.TCPContext) error {
		st, ok := c.Conn.TLSConnectionState()
		return c.ReplyJSON(200, map[string]any{
			"tls":  ok && st.HandshakeComplete,
			"alpn": st.NegotiatedProtocol,
			"echo": string(c.Envelope.Payload),
		})
	})

	// Protect UDP route with stateless CookieProtector + AES-256-GCM PacketProtector
	srv.UDP().Route("SECURE.UDP", func(c *unified.UDPContext) error {
		return c.ReplyJSON(unified.UDPStatusOK, map[string]any{
			"encrypted":  true,
			"request_id": c.Envelope.RequestID,
			"echo":       string(c.Payload),
		})
	}, unified.UDPCookieChallengeMiddleware(cookieProtector), unified.UDPAuthMiddleware(protector))

	return &SecureShowcaseBundle{
		Server:  srv,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		ClientTLS: &tls.Config{
			RootCAs:    pool,
			ServerName: "localhost",
			MinVersion: tls.VersionTLS12,
		},
		UDPProtector: protector,
	}, nil
}

func generateSelfSignedCert() (certPEM, keyPEM []byte, pool *x509.CertPool, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, nil, nil, err
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
	pool = x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return certPEM, keyPEM, pool, nil
}

func main() {
	addr := "127.0.0.1:0"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}

	app, err := NewShowcaseApp(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create unified showcase: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Server.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start unified server: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("RawGo Unified Showcase listening on %s (TCP + UDP on identical port %d)\n", app.Server.Addr(), app.Server.Port())
	<-ctx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = app.Server.Shutdown(shutCtx)
}
