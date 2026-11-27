package mvc_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/quic"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

type testSQLiteOrderRow struct {
	Customer   string `db:"customer"`
	TotalCents int64  `db:"total_cents"`
}

func generateMVCHTTP3TLS(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2026),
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
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		NextProtos:   []string{"h3"},
		MinVersion:   tls.VersionTLS13,
	}, &tls.Config{
		RootCAs:    pool,
		ServerName: "localhost",
		NextProtos: []string{"h3"},
		MinVersion: tls.VersionTLS13,
	}
}

func TestNextLevelThreeTracksEndToEndMVCIntegration(t *testing.T) {
	// 1. Verify 300 integrated standalone primitives with sqlite, mcp, lsp, and quic.
	prims := mvc.IntegratedPrimitives()
	if len(prims) < 300 {
		t.Fatalf("IntegratedPrimitives count = %d, want >= 300", len(prims))
	}
	byName := make(map[string]string, len(prims))
	for _, p := range prims {
		byName[p.Name] = p.Version
	}
	for wantName, wantVer := range map[string]string{
		"sqlite": "v0.17.0",
		"mcp":    "v0.2.0",
		"lsp":    "v0.2.0",
		"quic":   "v0.3.0",
	} {
		if got := byName[wantName]; got != wantVer {
			t.Fatalf("primitive %s version = %q, want %q", wantName, got, wantVer)
		}
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "NextLevelMVC")
	cfg.Set("APP_SECRET", "next-level-super-secret-value-2026")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("SQL_DSN", ":memory:")

	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.GrantOperatorAdmin(app.SetPrincipalResolver)
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() {
		if err := app.Shutdown(ctx); err != nil {
			t.Fatalf("app.Shutdown: %v", err)
		}
	}()

	// Register named MVC HTTP route & reusable business operation
	app.Router.Get("/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"order_id":"`+r.PathValue("id")+`","proto":"`+r.Proto+`"}`)
	}).Name("orders.show")

	// 2. Pure-Go SQLite3 via app.SQLite (both database/sql and rawgo-sql ORM/Builder) + native app.SQL (:memory:)
	if app.SQL == nil {
		t.Fatal("expected app.SQL to auto-configure over rawgo-sqlite when SQL_DSN=:memory:")
	}
	rawSQLite, err := app.SQLite.OpenRawSQL(ctx, "orders.sqlite")
	if err != nil {
		t.Fatalf("OpenRawSQL: %v", err)
	}
	defer rawSQLite.Close()

	if _, err := rawSQLite.Exec(ctx, `CREATE TABLE orders (id INTEGER PRIMARY KEY AUTOINCREMENT, customer TEXT NOT NULL, total_cents INTEGER NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE orders: %v", err)
	}
	if _, err := rawsql.InsertInto("orders").
		Columns("customer", "total_cents").
		Values("Ada", 4900).
		Values("Grace", 9200).
		Exec(ctx, rawSQLite); err != nil {
		t.Fatalf("InsertInto orders: %v", err)
	}

	rows, err := rawsql.All[testSQLiteOrderRow](ctx, rawSQLite,
		rawsql.Select("customer", "total_cents").
			From("orders").
			OrderBy("total_cents", true),
	)
	if err != nil {
		t.Fatalf("rawsql.All over rawgo-sqlite: %v", err)
	}
	if len(rows) != 2 || rows[0].Customer != "Grace" || rows[0].TotalCents != 9200 {
		t.Fatalf("unexpected QueryBuilder rows: %+v", rows)
	}

	// Verify on-disk SQLite3 binary header & B-Tree integrity via HTTP /api/sqlite/inspect
	inspectReq := httptest.NewRequest(http.MethodPost, "/api/sqlite/inspect", strings.NewReader(`{"database":"orders.sqlite"}`))
	inspectReq.Header.Set("Content-Type", "application/json")
	inspectRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, inspectRec, inspectReq)
	if inspectRec.Code != http.StatusOK || !strings.Contains(inspectRec.Body.String(), `"IntegrityOK":true`) {
		t.Fatalf("/api/sqlite/inspect status=%d body=%s", inspectRec.Code, inspectRec.Body.String())
	}

	// Register MVC business operation backed by pure-Go SQLite and expose to MCP
	app.RegisterOperation("orders.summary", func(opCtx context.Context, _ *mvc.App, input map[string]any) (any, error) {
		minCents := int64(0)
		if v, ok := input["min_cents"].(float64); ok {
			minCents = int64(v)
		}
		allRows, qerr := rawsql.All[testSQLiteOrderRow](opCtx, rawSQLite,
			rawsql.Select("customer", "total_cents").From("orders"),
		)
		if qerr != nil {
			return nil, qerr
		}
		matched := 0
		for _, r := range allRows {
			if r.TotalCents >= minCents {
				matched++
			}
		}
		return map[string]any{"matched_count": matched}, nil
	})
	if err := app.MCP.ExposeOperationAsTool("orders.summary", "Summarize orders above min_cents"); err != nil {
		t.Fatalf("ExposeOperationAsTool: %v", err)
	}

	// 3. MCP Streamable HTTP + SSE over /_mcp
	ts := httptest.NewServer(app)
	defer ts.Close()

	mcpCli, err := mcp.DialHTTP(ctx, ts.URL+"/_mcp", mcp.HTTPClientConfig{})
	if err != nil {
		t.Fatalf("mcp.DialHTTP: %v", err)
	}
	defer mcpCli.Close()

	toolRes, err := mcpCli.CallTool(ctx, "orders.summary", map[string]any{"min_cents": 5000})
	if err != nil || toolRes.IsError || len(toolRes.Content) == 0 {
		t.Fatalf("mcp CallTool orders.summary failed: err=%v res=%+v", err, toolRes)
	}
	txtContent, _ := toolRes.Content[0].(mcp.TextContent)
	if !strings.Contains(txtContent.Text, `"matched_count":1`) {
		t.Fatalf("unexpected MCP tool result: %s", txtContent.Text)
	}

	cfgRes, err := mcpCli.ReadResource(ctx, "rawgo://mvc/config")
	if err != nil || len(cfgRes) == 0 {
		t.Fatalf("ReadResource rawgo://mvc/config: %v", err)
	}
	if strings.Contains(cfgRes[0].Text, "next-level-super-secret-value-2026") || !strings.Contains(cfgRes[0].Text, "[REDACTED]") {
		t.Fatalf("MCP config resource leaked secret: %s", cfgRes[0].Text)
	}

	routesRes, err := mcpCli.ReadResource(ctx, "rawgo://mvc/routes")
	if err != nil || len(routesRes) == 0 || !strings.Contains(routesRes[0].Text, "orders.show") {
		t.Fatalf("ReadResource rawgo://mvc/routes unexpected: err=%v res=%+v", err, routesRes)
	}

	// 4. LSP live template analysis synchronized with MVC routes
	validDiags := app.LSP.AnalyzeTemplate(ctx, "order.blade.html", `<a href="{{ route "orders.show" "id" "42" }}">View</a>`)
	if len(validDiags) != 0 {
		t.Fatalf("expected 0 diagnostics on valid route, got %+v", validDiags)
	}
	invalidBody, _ := json.Marshal(map[string]string{
		"name":    "broken.blade.html",
		"content": `<a href="{{ route "orders.nonexistent" }}">Broken</a>`,
	})
	lspReq := httptest.NewRequest(http.MethodPost, "/api/lsp/analyze", bytes.NewReader(invalidBody))
	lspReq.Header.Set("Content-Type", "application/json")
	lspRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, lspRec, lspReq)
	if lspRec.Code != http.StatusOK || !strings.Contains(lspRec.Body.String(), "orders.nonexistent") {
		t.Fatalf("/api/lsp/analyze expected unknown-route diagnostic, got status=%d body=%s", lspRec.Code, lspRec.Body.String())
	}

	// 5. Wire-standard TLS 1.3 QUIC + HTTP/3 + WebTransport serving live MVC routes
	srvTLS, cliTLS := generateMVCHTTP3TLS(t)
	app.QUIC.MountWebTransport("/wt/echo", func(sess *quic.WebTransportSession, _ *http.Request) {
		defer sess.Close()
		d, derr := sess.ReceiveDatagram(ctx)
		if derr == nil {
			_ = sess.SendDatagram(append([]byte("mvc-wt:"), d...))
		}
	})

	h3Addr, err := app.QUIC.StartHTTP3Server("127.0.0.1:0", srvTLS, true)
	if err != nil {
		t.Fatalf("StartHTTP3Server: %v", err)
	}
	h3Client, h3Tr := app.QUIC.NewHTTP3Client(cliTLS)
	defer h3Tr.Close()

	h3Resp, err := h3Client.Get("https://" + h3Addr + "/orders/42")
	if err != nil {
		t.Fatalf("HTTP/3 GET /orders/42: %v", err)
	}
	defer h3Resp.Body.Close()
	h3Body, _ := io.ReadAll(h3Resp.Body)
	if h3Resp.Proto != "HTTP/3.0" || !strings.Contains(string(h3Body), `"order_id":"42"`) || !strings.Contains(string(h3Body), `"proto":"HTTP/3.0"`) {
		t.Fatalf("unexpected HTTP/3 response proto=%s body=%s", h3Resp.Proto, string(h3Body))
	}

	wtSess, err := quic.DialWebTransport(ctx, "https://"+h3Addr+"/wt/echo", cliTLS)
	if err != nil {
		t.Fatalf("DialWebTransport: %v", err)
	}
	defer wtSess.Close()
	if err := wtSess.SendDatagram([]byte("ping")); err != nil {
		t.Fatalf("SendDatagram: %v", err)
	}
	wtEcho, err := wtSess.ReceiveDatagram(ctx)
	if err != nil || string(wtEcho) != "mvc-wt:ping" {
		t.Fatalf("ReceiveDatagram = %q, err=%v", string(wtEcho), err)
	}
}
