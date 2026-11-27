// Package protocol provides an opt-in Multiprotocol & Real-Time transport pack
// (TLS 1.3 QUIC/HTTP3/WebTransport, WebSocket, RPC, and Unified Polyglot Listener)
// for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package protocol

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/unified"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

// Options configures the Protocol Extension pack.
type Options struct {
	HTTP3Addr       string
	TLSConfig       *tls.Config
	EnableDatagrams bool
}

// Pack attaches rawgo-quic (v0.2.0 HTTP/3 & WebTransport), rawgo-ws, rawgo-rpc, and rawgo-unified onto core.App.
type Pack struct {
	opts      Options
	app       *core.App
	RPCServer *rpc.Server
	WSUpgrader *rawws.Upgrader
	Unified   *unified.Server

	mu    sync.Mutex
	h3Srv *quic.HTTP3Server
}

// New creates an opt-in Protocol Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "protocol" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "quic", ModulePath: "github.com/ericsonweah/rawgo/primitives/quic", Version: "v0.3.0"},
		{Name: "ws", ModulePath: "github.com/ericsonweah/rawgo/primitives/ws", Version: "v0.2.0"},
		{Name: "rpc", ModulePath: "github.com/ericsonweah/rawgo/primitives/rpc", Version: "v0.2.0"},
		{Name: "unified", ModulePath: "github.com/ericsonweah/rawgo/primitives/unified", Version: "v0.12.0"},
		{Name: "fountain", ModulePath: "github.com/ericsonweah/rawgo/primitives/fountain", Version: "v0.2.0"},
		{Name: "disruptor", ModulePath: "github.com/ericsonweah/rawgo/primitives/disruptor", Version: "v0.2.0"},
		{Name: "stm", ModulePath: "github.com/ericsonweah/rawgo/primitives/stm", Version: "v0.2.0"},
		{Name: "netcalc", ModulePath: "github.com/ericsonweah/rawgo/primitives/netcalc", Version: "v0.2.0"},
		{Name: "webrtc", ModulePath: "github.com/ericsonweah/rawgo/primitives/webrtc", Version: "v0.2.0"},
		{Name: "ldpc", ModulePath: "github.com/ericsonweah/rawgo/primitives/ldpc", Version: "v0.2.0"},
		{Name: "polar", ModulePath: "github.com/ericsonweah/rawgo/primitives/polar", Version: "v0.2.0"},
		{Name: "graphql", ModulePath: "github.com/ericsonweah/rawgo/primitives/graphql", Version: "v0.3.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app
	rpcSrv, err := rpc.NewServer(rpc.ServerConfig{})
	if err != nil {
		return err
	}
	p.RPCServer = rpcSrv
	p.WSUpgrader = rawws.NewUpgrader(rawws.UpgraderConfig{})

	uCfg := unified.DefaultServerConfig()
	uCfg.Addr = "127.0.0.1:0"
	uSrv, err := unified.NewServer(uCfg)
	if err != nil {
		return err
	}
	p.Unified = uSrv

	app.Router.Mount("/_rpc", p.RPCServer)
	app.Router.Handle(http.MethodGet, "/_packs/protocol/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":                           "protocol",
			"quic_version":                   quic.Version,
			"connection_migration_supported": true,
			"zero_rtt_anti_replay_supported": true,
			"datagrams_supported":            true,
			"raptor_gf256_fec_supported":     true,
			"disruptor_diamond_supported":    true,
			"stm_tl2_opacity_supported":      true,
			"codel_lifo_admission_supported": true,
			"cost_weighted_limiter_supported": true,
			"netcalc_pboo_supported":          true,
			"webrtc_dcep_stun_supported":      true,
			"qc_ldpc_layered_supported":       true,
			"cascl_polar_supported":           true,
			"graphql_apq_defer_supported":     true,
			"http3_addr":                      p.HTTP3Addr(),
			"rpc_mount":                      "/_rpc",
		})
	}))

	app.RegisterOperation("protocol.wave8.raptor_disruptor_stm", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeRaptorDisruptorAndSTMSuite(opCtx)
	})
	wave8Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w8Err := ProbeRaptorDisruptorAndSTMSuite(r.Context())
		if w8Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w8Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/protocol/raptor-disruptor-stm", wave8Handler)
	app.Router.Handle(http.MethodPost, "/api/protocol/raptor-disruptor-stm", wave8Handler)

	app.RegisterOperation("protocol.wave9.netcalc_webrtc", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeNetCalcPBOOAndWebRTCDataChannelSuite(opCtx)
	})
	wave9Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w9Err := ProbeNetCalcPBOOAndWebRTCDataChannelSuite(r.Context())
		if w9Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w9Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/protocol/netcalc-webrtc", wave9Handler)
	app.Router.Handle(http.MethodPost, "/api/protocol/netcalc-webrtc", wave9Handler)

	app.RegisterOperation("protocol.wave10.ldpc_polar_graphql", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return ProbeQCLDPCCASCLPolarAndGraphQLSuite(opCtx)
	})
	wave10Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w10Err := ProbeQCLDPCCASCLPolarAndGraphQLSuite(r.Context())
		if w10Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w10Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/protocol/ldpc-polar-graphql", wave10Handler)
	app.Router.Handle(http.MethodPost, "/api/protocol/ldpc-polar-graphql", wave10Handler)
	return nil
}

// HTTP3Addr returns the active UDP HTTP/3 bind address if TLSConfig was supplied.
func (p *Pack) HTTP3Addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.h3Srv == nil || p.h3Srv.Addr() == nil {
		return ""
	}
	return p.h3Srv.Addr().String()
}

func (p *Pack) Start(_ context.Context) error {
	if p.opts.TLSConfig == nil {
		return nil
	}
	addr := p.opts.HTTP3Addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return err
	}
	srv := quic.NewHTTP3Server(p.app.Handler(), p.opts.TLSConfig)
	if err := srv.StartPacketConn(pc, p.opts.EnableDatagrams); err != nil {
		_ = pc.Close()
		return err
	}
	p.mu.Lock()
	p.h3Srv = srv
	p.mu.Unlock()
	return nil
}

func (p *Pack) Shutdown(_ context.Context) error {
	p.mu.Lock()
	srv := p.h3Srv
	p.h3Srv = nil
	p.mu.Unlock()
	if srv != nil {
		return srv.Close()
	}
	return nil
}

// ResilientOutboundClient bundles an *http.Client backed by unified.NewResilientOutboundTransport
// (tail-latency HedgedRoundTripper + Google-SRE/Little's-Law AdaptiveCircuitBreaker).
type ResilientOutboundClient struct {
	Client         *http.Client
	Hedged         *unified.HedgedRoundTripper
	CircuitBreaker *unified.AdaptiveCircuitBreaker
}

// NewResilientOutboundTransport composes unified.NewResilientOutboundTransport (unified v0.11.0)
// for outbound HTTP calls requiring bounded tail-latency hedging and adaptive circuit breaking.
func NewResilientOutboundTransport(
	base http.RoundTripper,
	hedgeCfg unified.HedgeConfig,
	cbCfg unified.CircuitBreakerConfig,
	deadlineCtrl *unified.DeadlineBudgetController,
) (*unified.HedgedRoundTripper, *unified.AdaptiveCircuitBreaker) {
	return unified.NewResilientOutboundTransport(base, hedgeCfg, cbCfg, deadlineCtrl)
}

// NewResilientOutboundClient constructs a ready-to-use *http.Client wired with
// unified.NewResilientOutboundTransport.
func NewResilientOutboundClient(
	base http.RoundTripper,
	hedgeCfg unified.HedgeConfig,
	cbCfg unified.CircuitBreakerConfig,
	deadlineCtrl *unified.DeadlineBudgetController,
) *ResilientOutboundClient {
	hrt, cb := unified.NewResilientOutboundTransport(base, hedgeCfg, cbCfg, deadlineCtrl)
	return &ResilientOutboundClient{
		Client:         &http.Client{Transport: hrt},
		Hedged:         hrt,
		CircuitBreaker: cb,
	}
}
