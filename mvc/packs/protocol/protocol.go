// Package protocol provides an opt-in Multiprotocol & Real-Time transport pack
// (TLS 1.3 QUIC/HTTP3/WebTransport, WebSocket, RPC, and Unified Polyglot Listener)
// for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package protocol

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/unified"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

// Options configures the Multiprotocol & Network Edge Extension pack.
type Options struct {
	HTTP3Addr            string
	TLSConfig            *tls.Config
	EnableDatagrams      bool
	MicrocachePolicies   map[string]proxy.EdgeCachePolicy // Optional host -> EdgeCachePolicy map installed at Attach.
	EdgeShieldDefault    *proxy.EdgeShieldPolicy          // Optional default EdgeShield admission policy.
	ContractConfig       *rawhttp.ContractConfig          // Optional OpenAPI 3.1 ContractRegistry configuration.
	WebhookSecrets       []string                         // Optional Standard Webhooks signing secrets ("whsec_<base64>" or raw).
	WebhookAllowLoopback bool                             // Permit 127.0.0.1 / ::1 outbound webhook targets (for local testing).
	UploadsDir           string                           // Optional directory for TUS 1.0.0 resumable uploads.
	OnUploadComplete     func(ctx context.Context, upload rawhttp.CompletedUpload) error
}

// Pack attaches rawgo-quic, rawgo-ws, rawgo-rpc, rawgo-proxy, rawgo-http contracts/webhooks/uploads, and rawgo-unified onto core.App.
type Pack struct {
	opts              Options
	app               *core.App
	RPCServer         *rpc.Server
	WSUpgrader        *rawws.Upgrader
	Unified           *unified.Server
	Microcache        *proxy.EdgeMicrocache
	EdgeShield        *proxy.EdgeShield
	Contracts         *rawhttp.ContractRegistry
	IdempotencyStore  rawhttp.IdempotencyStore
	walIdemStore      *rawhttp.WALIdempotencyStore
	WebhookSigner     *rawhttp.WebhookSigner
	WebhookDispatcher *rawhttp.WebhookDispatcher
	Uploads           *rawhttp.ResumableUploadServer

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
		{Name: "proxy", ModulePath: "github.com/ericsonweah/rawgo/primitives/proxy", Version: "v0.2.1"},
		{Name: "quic", ModulePath: "github.com/ericsonweah/rawgo/primitives/quic", Version: "v0.3.1"},
		{Name: "ws", ModulePath: "github.com/ericsonweah/rawgo/primitives/ws", Version: "v0.2.1"},
		{Name: "rpc", ModulePath: "github.com/ericsonweah/rawgo/primitives/rpc", Version: "v0.2.0"},
		{Name: "unified", ModulePath: "github.com/ericsonweah/rawgo/primitives/unified", Version: "v0.12.1"},
		{Name: "fountain", ModulePath: "github.com/ericsonweah/rawgo/primitives/fountain", Version: "v0.2.0"},
		{Name: "disruptor", ModulePath: "github.com/ericsonweah/rawgo/primitives/disruptor", Version: "v0.2.0"},
		{Name: "stm", ModulePath: "github.com/ericsonweah/rawgo/primitives/stm", Version: "v0.2.0"},
		{Name: "netcalc", ModulePath: "github.com/ericsonweah/rawgo/primitives/netcalc", Version: "v0.2.0"},
		{Name: "webrtc", ModulePath: "github.com/ericsonweah/rawgo/primitives/webrtc", Version: "v0.2.0"},
		{Name: "ldpc", ModulePath: "github.com/ericsonweah/rawgo/primitives/ldpc", Version: "v0.2.0"},
		{Name: "polar", ModulePath: "github.com/ericsonweah/rawgo/primitives/polar", Version: "v0.2.0"},
		{Name: "graphql", ModulePath: "github.com/ericsonweah/rawgo/primitives/graphql", Version: "v0.3.0"},
		{Name: "astar", ModulePath: "github.com/ericsonweah/rawgo/primitives/astar", Version: "v0.1.0"},
		{Name: "bellmanford", ModulePath: "github.com/ericsonweah/rawgo/primitives/bellmanford", Version: "v0.1.0"},
		{Name: "biconnected", ModulePath: "github.com/ericsonweah/rawgo/primitives/biconnected", Version: "v0.1.1"},
		{Name: "boruvka", ModulePath: "github.com/ericsonweah/rawgo/primitives/boruvka", Version: "v0.1.0"},
		{Name: "chanhull", ModulePath: "github.com/ericsonweah/rawgo/primitives/chanhull", Version: "v0.1.0"},
		{Name: "choreography", ModulePath: "github.com/ericsonweah/rawgo/primitives/choreography", Version: "v0.1.0"},
		{Name: "dialshortest", ModulePath: "github.com/ericsonweah/rawgo/primitives/dialshortest", Version: "v0.1.0"},
		{Name: "dijkstra", ModulePath: "github.com/ericsonweah/rawgo/primitives/dijkstra", Version: "v0.1.0"},
		{Name: "edmondsbranching", ModulePath: "github.com/ericsonweah/rawgo/primitives/edmondsbranching", Version: "v0.1.0"},
		{Name: "eulerian", ModulePath: "github.com/ericsonweah/rawgo/primitives/eulerian", Version: "v0.1.0"},
		{Name: "floydcycle", ModulePath: "github.com/ericsonweah/rawgo/primitives/floydcycle", Version: "v0.1.0"},
		{Name: "floydwarshall", ModulePath: "github.com/ericsonweah/rawgo/primitives/floydwarshall", Version: "v0.1.0"},
		{Name: "gabowmincut", ModulePath: "github.com/ericsonweah/rawgo/primitives/gabowmincut", Version: "v0.1.0"},
		{Name: "gabowscc", ModulePath: "github.com/ericsonweah/rawgo/primitives/gabowscc", Version: "v0.1.0"},
		{Name: "grahamscan", ModulePath: "github.com/ericsonweah/rawgo/primitives/grahamscan", Version: "v0.1.0"},
		{Name: "haoorlin", ModulePath: "github.com/ericsonweah/rawgo/primitives/haoorlin", Version: "v0.1.0"},
		{Name: "jarvismarch", ModulePath: "github.com/ericsonweah/rawgo/primitives/jarvismarch", Version: "v0.1.0"},
		{Name: "johnsonsapsp", ModulePath: "github.com/ericsonweah/rawgo/primitives/johnsonsapsp", Version: "v0.1.0"},
		{Name: "kargermincut", ModulePath: "github.com/ericsonweah/rawgo/primitives/kargermincut", Version: "v0.1.0"},
		{Name: "kargerstein", ModulePath: "github.com/ericsonweah/rawgo/primitives/kargerstein", Version: "v0.1.0"},
		{Name: "kat", ModulePath: "github.com/ericsonweah/rawgo/primitives/kat", Version: "v0.1.0"},
		{Name: "kirkpatrickseidel", ModulePath: "github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel", Version: "v0.1.1"},
		{Name: "kosarajuscc", ModulePath: "github.com/ericsonweah/rawgo/primitives/kosarajuscc", Version: "v0.1.0"},
		{Name: "kruskal", ModulePath: "github.com/ericsonweah/rawgo/primitives/kruskal", Version: "v0.1.0"},
		{Name: "matula", ModulePath: "github.com/ericsonweah/rawgo/primitives/matula", Version: "v0.1.0"},
		{Name: "maxplus", ModulePath: "github.com/ericsonweah/rawgo/primitives/maxplus", Version: "v0.1.0"},
		{Name: "monotonechain", ModulePath: "github.com/ericsonweah/rawgo/primitives/monotonechain", Version: "v0.1.1"},
		{Name: "pagerank", ModulePath: "github.com/ericsonweah/rawgo/primitives/pagerank", Version: "v0.1.0"},
		{Name: "prim", ModulePath: "github.com/ericsonweah/rawgo/primitives/prim", Version: "v0.1.0"},
		{Name: "quickhull", ModulePath: "github.com/ericsonweah/rawgo/primitives/quickhull", Version: "v0.1.1"},
		{Name: "sdfdataflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/sdfdataflow", Version: "v0.1.0"},
		{Name: "sheaf", ModulePath: "github.com/ericsonweah/rawgo/primitives/sheaf", Version: "v0.1.0"},
		{Name: "shiloachvishkin", ModulePath: "github.com/ericsonweah/rawgo/primitives/shiloachvishkin", Version: "v0.1.0"},
		{Name: "sncbounds", ModulePath: "github.com/ericsonweah/rawgo/primitives/sncbounds", Version: "v0.1.0"},
		{Name: "spfa", ModulePath: "github.com/ericsonweah/rawgo/primitives/spfa", Version: "v0.1.0"},
		{Name: "tarjanbridge", ModulePath: "github.com/ericsonweah/rawgo/primitives/tarjanbridge", Version: "v0.1.0"},
		{Name: "tarjanlca", ModulePath: "github.com/ericsonweah/rawgo/primitives/tarjanlca", Version: "v0.1.0"},
		{Name: "tarjanscc", ModulePath: "github.com/ericsonweah/rawgo/primitives/tarjanscc", Version: "v0.1.0"},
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
	p.Microcache = proxy.NewEdgeMicrocache()
	p.EdgeShield = proxy.NewEdgeShield()
	for host, pol := range p.opts.MicrocachePolicies {
		if err := p.Microcache.SetHostPolicy(pol, host); err != nil {
			return err
		}
	}
	if p.opts.EdgeShieldDefault != nil {
		if err := p.EdgeShield.SetDefaultPolicy(p.opts.EdgeShieldDefault); err != nil {
			return err
		}
	}

	app.RegisterOperation("protocol.edge.set_cache_policy", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req struct {
			Host   string                `json:"host"`
			Policy proxy.EdgeCachePolicy `json:"policy"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if err := p.Microcache.SetHostPolicy(req.Policy, req.Host); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "host": req.Host}, nil
	})
	app.RegisterOperation("protocol.edge.purge_cache", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		host, _ := input["host"].(string)
		prefix, _ := input["path_prefix"].(string)
		evicted := p.Microcache.Purge(host, prefix)
		return map[string]any{"evicted": evicted, "host": host}, nil
	})
	app.RegisterOperation("protocol.edge.cache_metrics", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		host, _ := input["host"].(string)
		return p.Microcache.Metrics(host), nil
	})

	app.Router.Handle(http.MethodPost, "/_packs/protocol/edge/cache-policy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Host   string                `json:"host"`
			Policy proxy.EdgeCachePolicy `json:"policy"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := p.Microcache.SetHostPolicy(req.Policy, req.Host); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "host": req.Host})
	}))
	app.Router.Handle(http.MethodPost, "/_packs/protocol/edge/purge", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Host       string `json:"host"`
			PathPrefix string `json:"path_prefix"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"host":    req.Host,
			"evicted": p.Microcache.Purge(req.Host, req.PathPrefix),
		})
	}))
	app.Router.Handle(http.MethodGet, "/_packs/protocol/edge/metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.URL.Query().Get("host")
		_ = rawhttp.JSON(w, http.StatusOK, p.Microcache.Metrics(host))
	}))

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
			"cascl_polar_supported":            true,
			"graphql_apq_defer_supported":      true,
			"openapi_3_1_contracts_supported":   true,
			"idempotency_wal_supported":         true,
			"standard_webhooks_supported":       true,
			"tus_resumable_uploads_supported":   true,
			"http3_addr":                        p.HTTP3Addr(),
			"rpc_mount":                         "/_rpc",
			"openapi_spec_mount":                "/_packs/protocol/openapi.json",
			"openapi_explorer_mount":            "/_packs/protocol/docs",
			"tus_uploads_mount":                 "/_packs/protocol/uploads",
		})
	}))

	p.attachOpenAPIContracts(app)
	if err := p.attachReliableHTTP(app); err != nil {
		return err
	}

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
	if err := srv.StartPacketConn(pc, true); err != nil {
		_ = pc.Close()
		return err
	}
	p.mu.Lock()
	p.h3Srv = srv
	p.mu.Unlock()
	return nil
}

// EdgeMiddleware wraps next with EdgeShield admission and singleflight EdgeMicrocache stampede protection.
func (p *Pack) EdgeMiddleware(next http.Handler) http.Handler {
	h := next
	if p != nil && p.Microcache != nil {
		h = p.Microcache.Wrap(h)
	}
	if p != nil && p.EdgeShield != nil {
		h = p.EdgeShield.Wrap(h)
	}
	return h
}

func (p *Pack) Shutdown(ctx context.Context) error {
	if p.Microcache != nil {
		p.Microcache.WaitBackgroundRevalidations()
	}
	if p.WebhookDispatcher != nil {
		_ = p.WebhookDispatcher.Shutdown(ctx)
	}
	if p.walIdemStore != nil {
		_ = p.walIdemStore.Close()
		p.walIdemStore = nil
	}
	p.mu.Lock()
	srv := p.h3Srv
	p.h3Srv = nil
	p.mu.Unlock()
	if srv != nil {
		if ctx == nil {
			return srv.Close()
		}
		return srv.Shutdown(ctx)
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
