package mvc

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/acme"
	rawbridge "github.com/ericsonweah/rawgo/primitives/bridge"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// MountBridgeFastCGIRoute mounts a validated bridge.FastCGIRelay (supporting pooled FCGI_KEEP_CONN
// php-fpm workers, httpoxy defense, Set-Cookie preservation, and W3C HTTP_TRACEPARENT propagation)
// under routePrefix on the MVC App's shared UnifiedServer.
func (app *App) MountBridgeFastCGIRoute(routePrefix string, cfg rawbridge.FastCGIConfig) (*rawbridge.FastCGIRelay, error) {
	if app == nil || app.UnifiedServer == nil {
		return nil, errors.New("mvc: UnifiedServer is not initialized")
	}
	if !strings.HasPrefix(routePrefix, "/") {
		return nil, errors.New("mvc: FastCGI routePrefix must begin with '/'")
	}
	relay, err := rawbridge.NewFastCGIRelay(cfg)
	if err != nil {
		return nil, err
	}
	app.UnifiedServer.MountHTTPHandler(routePrefix, relay)
	return relay, nil
}

// NewACMEUnifiedServer constructs a *rawunified.Server wired directly to an acme.Manager for
// automated RFC 8555 / RFC 8737 TLS-ALPN-01 ("acme-tls/1") and HTTP-01 ("/.well-known/acme-challenge/")
// certificate issuance and renewal on the shared unified port, mounting the MVC App's Router at "/".
func (app *App) NewACMEUnifiedServer(addr string, mgr *acme.Manager, allowMixedPlaintext bool, extraOpts ...rawunified.ServerOption) (*rawunified.Server, error) {
	if app == nil {
		return nil, errors.New("mvc: nil App")
	}
	if mgr == nil {
		return nil, errors.New("mvc: nil *acme.Manager")
	}
	cfg := rawunified.DefaultServerConfig()
	cfg.Addr = strings.TrimSpace(addr)
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	cfg.AllowMixedPlaintext = allowMixedPlaintext
	if allowMixedPlaintext {
		cfg.TLSMode = rawunified.TLSModeMixedOptional
	} else {
		cfg.TLSMode = rawunified.TLSModeRequired
	}
	cfg.TLS = &rawunified.TLSConfig{
		GetCertificate: mgr.GetCertificate,
		NextProtos:     []string{"h2", "http/1.1", acme.ALPNProtocol},
	}

	opts := []rawunified.ServerOption{
		func(sc *rawunified.ServerConfig) {
			*sc = cfg
		},
	}
	opts = append(opts, extraOpts...)
	srv, err := rawunified.New(opts...)
	if err != nil {
		return nil, err
	}

	// Register no-op ALPN handler for "acme-tls/1" so TLS-ALPN-01 validation handshakes complete cleanly!
	_ = srv.RegisterTCPService(rawunified.TCPService{
		Name:       "mvc-acme-tls-alpn-01",
		ALPNProtos: []string{acme.ALPNProtocol},
		ConnHandler: func(_ context.Context, conn net.Conn) error {
			_ = conn.Close()
			return nil
		},
	})

	// Mount HTTP-01 challenge responder + MVC HTTP router!
	srv.MountHTTPHandler("/.well-known/acme-challenge/", mgr.HTTP01Handler(http.NotFoundHandler()))
	if app.Router != nil {
		srv.MountHTTPHandler("/", app.Router)
	}
	if slices.Contains(cfg.TLS.NextProtos, acme.ALPNProtocol) {
		// Keep explicit reference on App if caller replaces UnifiedServer.
		_ = app.UnifiedServer
	}
	return srv, nil
}

// ExportUnifiedListeners duplicates the underlying TCP and UDP file descriptors of the MVC App's
// shared UnifiedServer for hitless binary upgrades via unified.Server.StartInheritedFiles.
func (app *App) ExportUnifiedListeners() (*os.File, *os.File, error) {
	if app == nil || app.UnifiedServer == nil {
		return nil, nil, errors.New("mvc: UnifiedServer is not initialized")
	}
	return app.UnifiedServer.ExportListenerFiles()
}
