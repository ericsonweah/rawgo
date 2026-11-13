package mvc_test

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/acme"
	rawbridge "github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestMVCACMEAutoTLSFastCGIRelayAndHitlessExport(t *testing.T) {
	// 1. Confirm IntegratedPrimitives() includes github.com/ericsonweah/rawgo/primitives/acme (289 total primitives).
	prims := mvc.IntegratedPrimitives()
	if len(prims) < 289 {
		t.Fatalf("expected >= 289 IntegratedPrimitives(), got %d", len(prims))
	}
	foundACME := false
	for _, p := range prims {
		if p.Name == "acme" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/acme" && p.Version == "v0.1.0" {
			foundACME = true
			break
		}
	}
	if !foundACME {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/acme v0.1.0 in mvc.IntegratedPrimitives()")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg := config.New()
	cfg.Set("APP_NAME", "MVCACMEFastCGI")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("QUEUE_WORKERS", "0")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	app.Router.Get("/mvc-hello", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "MVC_ACME_HTTPS_OK")
	})

	// 2. Stand up in-process RFC 8555 LocalTestCA + acme.Manager and boot app.NewACMEUnifiedServer!
	ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer func() { _ = ca.Close() }()

	certStore, err := acme.OpenFileCertStore(filepath.Join(t.TempDir(), "certs"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("OpenFileCertStore: %v", err)
	}
	mgr, err := acme.NewManager(acme.ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		ContactEmails:      []string{"mailto:security@rawgo.test"},
		Store:              certStore,
		HostPolicy:         acme.AllowDomains("mvc.rawgo.test"),
		PreferredChallenge: acme.ChallengeTLSALPN01,
		HTTPClient: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: ca.RootPool()},
			},
		},
	})
	if err != nil {
		t.Fatalf("acme.NewManager: %v", err)
	}

	acmeSrv, err := app.NewACMEUnifiedServer("127.0.0.1:0", mgr, true)
	if err != nil {
		t.Fatalf("NewACMEUnifiedServer: %v", err)
	}
	app.UnifiedServer = acmeSrv

	// 3. Also mount an in-process FastCGIServer via app.MountBridgeFastCGIRoute on the SAME unified server!
	fcgiLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen fcgi: %v", err)
	}
	defer func() { _ = fcgiLn.Close() }()

	fcgiBackend := rawbridge.NewFastCGIServer(func(_ context.Context, params map[string]string, _ []byte, stdout, _ io.Writer) int {
		_, _ = io.WriteString(stdout, "Status: 200 OK\r\nContent-Type: application/json\r\n\r\n")
		_, _ = io.WriteString(stdout, `{"mvc_fastcgi":true,"uri":"`+params["REQUEST_URI"]+`"}`)
		return 0
	})
	go func() { _ = fcgiBackend.Serve(ctx, fcgiLn) }()

	docRoot := t.TempDir()
	fcgiCfg := rawbridge.DefaultFastCGIConfig(
		rawbridge.TargetEndpoint{Network: "tcp", Address: fcgiLn.Addr().String()},
		docRoot,
		filepath.Join(docRoot, "index.php"),
	)
	fcgiCfg.StripPathPrefix = "/legacy-php"
	fcgiRelay, err := app.MountBridgeFastCGIRoute("/legacy-php/", fcgiCfg)
	if err != nil {
		t.Fatalf("MountBridgeFastCGIRoute: %v", err)
	}
	defer func() { _ = fcgiRelay.Close() }()

	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	defer func() { _ = app.UnifiedServer.Shutdown(context.Background()) }()

	ca.SetChallengeTargets(app.UnifiedServer.Addr(), app.UnifiedServer.Addr(), nil)

	httpsClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    ca.RootPool(),
				ServerName: "mvc.rawgo.test",
			},
			DialContext: func(dCtx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(dCtx, network, app.UnifiedServer.Addr())
			},
		},
	}

	// Verify automated ACME TLS-ALPN-01 certificate issuance + MVC route over HTTPS!
	resp1, err := httpsClient.Get("https://mvc.rawgo.test/mvc-hello")
	if err != nil {
		t.Fatalf("HTTPS GET /mvc-hello failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || string(body1) != "MVC_ACME_HTTPS_OK" {
		t.Fatalf("unexpected HTTPS MVC response: %d %q", resp1.StatusCode, string(body1))
	}

	// Verify FastCGIRelay mounted on MVC over the exact same automated ACME HTTPS port!
	resp2, err := httpsClient.Get("https://mvc.rawgo.test/legacy-php/wp-json/posts")
	if err != nil {
		t.Fatalf("HTTPS GET /legacy-php/wp-json/posts failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || !strings.Contains(string(body2), `"mvc_fastcgi":true`) {
		t.Fatalf("unexpected FastCGI response over MVC HTTPS: %d %q", resp2.StatusCode, string(body2))
	}

	// Verify ExportUnifiedListeners duplicates valid TCP & UDP FDs!
	tcpFD, udpFD, err := app.ExportUnifiedListeners()
	if err != nil {
		t.Fatalf("ExportUnifiedListeners: %v", err)
	}
	_ = tcpFD.Close()
	_ = udpFD.Close()
}
