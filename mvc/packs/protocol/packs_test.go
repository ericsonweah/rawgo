package protocol_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	datapack "github.com/ericsonweah/rawgo/mvc/packs/data"
	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func testLoopbackTLS(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	srvTLS := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		NextProtos:   []string{"h3"},
		MinVersion:   tls.VersionTLS13,
	}
	cliTLS := &tls.Config{
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{"h3"},
		MinVersion: tls.VersionTLS13,
	}
	return srvTLS, cliTLS
}

func TestCoreKernelWithAIDataAndProtocolPacks(t *testing.T) {
	srvTLS, cliTLS := testLoopbackTLS(t)

	cfg := config.New()
	cfg.Set("APP_NAME", "CorePacksApp")
	cfg.Set("APP_SECRET", "core-packs-test-secret-key-123456")
	cfg.Set("DATA_DIR", t.TempDir())

	dp := datapack.New()
	ap := aipack.New()
	pp := protocolpack.New(protocolpack.Options{
		HTTP3Addr:       "127.0.0.1:0",
		TLSConfig:       srvTLS,
		EnableDatagrams: true,
	})

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{dp, ap, pp},
	})
	if err != nil {
		t.Fatalf("core.New with 3 packs: %v", err)
	}
	if got := len(app.ActivePrimitives()); got != 153 {
		t.Fatalf("expected 20 core + 53 pack primitives = 153 active primitives, got %d", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := app.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}()

	// 1. Data pack: pure-Go SQLite3 write & read
	if _, err := dp.SQLiteDB.ExecContext(ctx, `CREATE TABLE tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT)`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := dp.SQLiteDB.ExecContext(ctx, `INSERT INTO tasks (name) VALUES (?)`, "ship-all-3"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	app.RegisterOperation("tasks.count", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		var n int
		if err := dp.SQLiteDB.QueryRowContext(opCtx, `SELECT COUNT(*) FROM tasks`).Scan(&n); err != nil {
			return nil, err
		}
		return map[string]any{"count": n}, nil
	})

	// 2. AI + MCP pack: invoke core.execute_operation via MCP Streamable HTTP
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()
	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer mcpCli.Close()
	res, err := mcpCli.CallTool(ctx, "core.execute_operation", map[string]any{"operation": "tasks.count"})
	if err != nil || len(res.Content) == 0 {
		t.Fatalf("CallTool: %v", err)
	}
	txt, _ := res.Content[0].(mcp.TextContent)
	if !strings.Contains(txt.Text, `"count":1`) {
		t.Fatalf("unexpected MCP tool result: %s", txt.Text)
	}

	// 3. Protocol pack: serve core.App over real TLS 1.3 HTTP/3 UDP!
	h3Addr := pp.HTTP3Addr()
	if h3Addr == "" {
		t.Fatal("expected non-empty HTTP/3 UDP bind address")
	}
	h3Tr := quic.NewHTTP3Transport(cliTLS)
	defer h3Tr.Close()
	h3Client := &http.Client{Transport: h3Tr, Timeout: 3 * time.Second}
	resp, err := h3Client.Get("https://" + h3Addr + "/_packs/data/status")
	if err != nil {
		t.Fatalf("HTTP/3 GET /_packs/data/status: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.Proto != "HTTP/3.0" || !strings.Contains(string(body), `"rawgo-sqlite"`) {
		t.Fatalf("unexpected HTTP/3 response proto=%s body=%s", resp.Proto, string(body))
	}

	pResp, err := h3Client.Get("https://" + h3Addr + "/_packs/protocol/status")
	if err != nil {
		t.Fatalf("HTTP/3 GET /_packs/protocol/status: %v", err)
	}
	defer pResp.Body.Close()
	pBody, _ := io.ReadAll(pResp.Body)
	if !strings.Contains(string(pBody), `"quic_version":"v0.3.0"`) || !strings.Contains(string(pBody), `"connection_migration_supported":true`) {
		t.Fatalf("unexpected /_packs/protocol/status body: %s", string(pBody))
	}
}

func TestProtocolPackResilientOutboundTransportSlowTailHedging(t *testing.T) {
	var attempt atomic.Int32
	slowTailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempt.Add(1)
		if n == 1 {
			// Simulate slow primary tail latency until request context cancels or timer elapses.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(180 * time.Millisecond):
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hedged-fast-ok"))
	}))
	defer slowTailSrv.Close()

	resCli := protocolpack.NewResilientOutboundClient(
		slowTailSrv.Client().Transport,
		unified.HedgeConfig{
			HedgeDelay:         15 * time.Millisecond,
			MaxHedgeRatio:      1.0,
			MaxBurstHedges:     4,
			InitialHedgeTokens: 2,
		},
		unified.DefaultCircuitBreakerConfig(),
		nil,
	)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, slowTailSrv.URL+"/quote", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	start := time.Now()
	resp, err := resCli.Client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("resilient client Do: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "hedged-fast-ok" {
		t.Fatalf("unexpected hedged response status=%d body=%q", resp.StatusCode, string(body))
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("expected hedged request to beat 180ms slow primary, took %v", elapsed)
	}
	hStats := resCli.Hedged.Stats()
	if hStats.HedgesLaunched < 1 || hStats.HedgeWins < 1 {
		t.Fatalf("expected HedgeWins >= 1, got %+v", hStats)
	}
	cbSnap := resCli.CircuitBreaker.Snapshot()
	if cbSnap.State != unified.CircuitClosed || cbSnap.TotalSuccesses < 1 {
		t.Fatalf("expected healthy closed circuit breaker, got %+v", cbSnap)
	}
}
