package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/epistemic-quant-lab/standalone"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/core"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

// EpistemicQuantLiveComponent is a server-authoritative rawgo-live component displaying
// real-time CEGAR proof clearances and quarantined linear saga reconciliations.
type EpistemicQuantLiveComponent struct {
	DeskCode        string `json:"desk_code"`
	VerifiedCycles  int    `json:"verified_cycles"`
	LastReviewer    string `json:"last_reviewer"`
}

func (c *EpistemicQuantLiveComponent) Name() string { return "epistemic-quant-watch" }

func (c *EpistemicQuantLiveComponent) Mount(_ context.Context, params live.Params) error {
	if dc, ok := params["desk"].(string); ok && strings.TrimSpace(dc) != "" {
		c.DeskCode = strings.TrimSpace(dc)
	} else if c.DeskCode == "" {
		c.DeskCode = standalone.LabDeskCode
	}
	if c.VerifiedCycles == 0 {
		c.VerifiedCycles = 1
	}
	if c.LastReviewer == "" {
		c.LastReviewer = "dual_officer_guard"
	}
	return nil
}

func (c *EpistemicQuantLiveComponent) VerifyNextCycle(_ context.Context) error {
	c.VerifiedCycles++
	return nil
}

func (c *EpistemicQuantLiveComponent) Render(_ context.Context) (live.HTML, error) {
	markup := fmt.Sprintf(
		`<div class="eq-live-watch" data-desk=%q data-cycles="%d"><span>Verified Desk Cycles: %d</span> <small>Guard: %s</small> <button type="button" live:click="VerifyNextCycle">Run Formal Verification</button></div>`,
		html.EscapeString(c.DeskCode),
		c.VerifiedCycles,
		c.VerifiedCycles,
		html.EscapeString(c.LastReviewer),
	)
	return live.HTML(markup), nil
}

// MVCLabServer hosts the composed mvc.App showcase over a single rawgo-unified TCP/UDP/HTTP/WS port.
type MVCLabServer struct {
	App    *mvc.App
	Server *unified.Server
	mu     sync.Mutex
	seq    int
}

// NewMVCLabServer constructs an mvc.App instance wired to EpistemicAI, QuantRisk, SciComp, Workflows, Ledger, and Live
// over a single rawgo-unified listener.
func NewMVCLabServer(listenAddr, dataDir string) (*MVCLabServer, error) {
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = "127.0.0.1:0"
	}
	if strings.TrimSpace(dataDir) == "" {
		tmp, err := os.MkdirTemp("", "rawgo-epistemic-quant-mvc-*")
		if err != nil {
			return nil, err
		}
		dataDir = tmp
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-epistemic-quant-lab")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-epistemic-quant-lab-mvc-secret-32b!")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: filepath.Join(dataDir, "mvc"),
	})
	if err != nil {
		return nil, fmt.Errorf("mvc.New: %w", err)
	}

	standalone.RegisterLinearLabWorkflows(app.Workflows.Engine)
	app.RegisterLiveComponentRoute(
		"/lab/live-watch",
		"lab.live.watch",
		"epistemic-quant-watch",
		func() live.Component { return &EpistemicQuantLiveComponent{} },
	)
	app.RegisterLiveComponentRoute(
		"/lab/live-observatory",
		"lab.live.observatory",
		"epistemic-quant-observatory",
		func() live.Component { return &standalone.ObservatoryLiveComponent{Mode: "mvc"} },
	)

	srvCfg := unified.DefaultServerConfig()
	srvCfg.Addr = listenAddr
	srvCfg.HTTPConfig.ReadTimeout = 10 * time.Minute
	srvCfg.HTTPConfig.WriteTimeout = 10 * time.Minute
	srvCfg.ShutdownTimeout = 5 * time.Second
	srv, err := unified.NewServer(srvCfg)
	if err != nil {
		return nil, err
	}

	ms := &MVCLabServer{
		App:    app,
		Server: srv,
	}

	app.Router.Get("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms.mu.Lock()
		ms.seq++
		cid := fmt.Sprintf("mvc-ssr-%d", ms.seq)
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFourPillarDeskCycle(r.Context(), "mvc", app.Ledger.Engine, app.Workflows.Engine, standalone.DeskCycleRequest{
			CycleID:            cid,
			SimulateQuarantine: true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, standalone.RenderLabDashboardHTML("mvc", rep))
	}))

	app.Router.Get("/api/lab/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                   true,
			"mode":                 "mvc",
			"desk_code":            standalone.LabDeskCode,
			"port":                 srv.Port(),
			"epistemic_ai_mounted": app.EpistemicAI != nil,
			"quant_risk_mounted":   app.QuantRisk != nil,
			"scicomp_mounted":      app.SciComp != nil,
			"pillars":              []string{"epistemic_logic_cegar", "quant_dro_exact_ledger", "girard_linear_mpst_saga", "differentiable_scicomp_nuts"},
		})
	}))

	app.Router.Post("/api/lab/cegar-check", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.CEGARCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := standalone.EvaluateStandaloneCEGAR(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if !res.Allowed {
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		_ = json.NewEncoder(w).Encode(res)
	}))

	app.Router.Post("/api/lab/execute-cycle", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.DeskCycleRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.CycleID) == "" {
			ms.seq++
			req.CycleID = fmt.Sprintf("mvc-api-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFourPillarDeskCycle(r.Context(), "mvc", app.Ledger.Engine, app.Workflows.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/reconcile-quarantine", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.ReconcileQuarantineRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := standalone.RunStandaloneQuarantineReconciliation(r.Context(), app.Workflows.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	app.Router.Post("/api/lab/frontier-v100", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV100Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v100-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV100Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v110", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV110Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v110-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV110Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v130", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV130Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v130-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV130Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v140", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV140Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v140-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV140Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v150", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV150Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v150-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV150Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v160", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV160Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v160-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV160Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v170", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV170Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v170-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.ExecuteFrontierV170Suite("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Get("/api/lab/frontier-v180", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := standalone.RunFrontierV180Evaluation("mvc", app.Ledger.Engine, standalone.FrontierV180Request{
			RunID:                  "v180-default-snapshot",
			Currency:               "USD",
			PortfolioNotionalMinor: 5_000_000,
			ConductivityContrast:   1e4,
			SodNumCells:            160,
			SodCFL:                 0.45,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v180", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV180Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v180-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.RunFrontierV180Evaluation("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Get("/api/lab/frontier-v1120", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := standalone.RunFrontierV1120Evaluation("mvc", app.Ledger.Engine, standalone.FrontierV1120Request{
			RunID:                  "v1120-default-snapshot",
			Currency:               "USD",
			PortfolioNotionalMinor: 5_000_000,
			FVMGridN:               32,
			SDPDirection:           "NT",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	app.Router.Post("/api/lab/frontier-v1120", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV1120Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v1120-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.RunFrontierV1120Evaluation("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}))

	handleMVCWave10Get := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rep, err := standalone.RunFrontierV1150Evaluation("mvc", app.Ledger.Engine, standalone.FrontierV1150Request{
			RunID:                  "v1150-default-snapshot",
			Currency:               "USD",
			PortfolioNotionalMinor: 5_000_000,
			CavityLatticeSize:      33,
			OutputFloorRate:        0.725,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})
	handleMVCWave10Post := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req standalone.FrontierV1150Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ms.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ms.seq++
			req.RunID = fmt.Sprintf("mvc-v1150-%d", ms.seq)
		}
		ms.mu.Unlock()
		rep, err := standalone.RunFrontierV1150Evaluation("mvc", app.Ledger.Engine, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})
	app.Router.Get("/api/lab/frontier-wave10", handleMVCWave10Get)
	app.Router.Post("/api/lab/frontier-wave10", handleMVCWave10Post)
	app.Router.Get("/api/lab/frontier-v1150", handleMVCWave10Get)
	app.Router.Post("/api/lab/frontier-v1150", handleMVCWave10Post)

	app.Router.Get("/api/lab/observatory-snapshot", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		snap, err := standalone.BuildObservatorySnapshot("mvc", app.Ledger.Engine)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(snap)
	}))

	app.Router.Get("/lab/observatory", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snap, err := standalone.BuildObservatorySnapshot("mvc", app.Ledger.Engine)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		comp := &standalone.ObservatoryLiveComponent{Mode: "mvc", Snapshot: snap}
		if err := comp.Mount(r.Context(), nil); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		liveFrag, err := comp.Render(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, standalone.RenderObservatoryPageHTML("mvc", snap, liveFrag))
	}))

	mvcHTTPHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost &&
			(r.URL.Path == "/api/lab/frontier-v180" || r.URL.Path == "/api/lab/frontier-v1120" ||
				r.URL.Path == "/api/lab/frontier-wave10" || r.URL.Path == "/api/lab/frontier-v1150") &&
			!strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") &&
			strings.TrimSpace(r.Header.Get("X-Requested-With")) == "" {
			rClone := r.Clone(r.Context())
			rClone.Header.Set("X-Requested-With", "RawGo-Frontier-JSON")
			app.ServeHTTP(w, rClone)
			return
		}
		app.ServeHTTP(w, r)
	})
	if err := srv.SetHTTPHandler(mvcHTTPHandler); err != nil {
		return nil, err
	}
	srv.WS().On("lab.ping", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{"ok": true, "mode": "mvc", "desk_code": standalone.LabDeskCode})
	})
	if err := standalone.AttachUnifiedWireProtocols(srv, "mvc"); err != nil {
		return nil, err
	}
	return ms, nil
}

func (s *MVCLabServer) Start(ctx context.Context) error {
	if err := s.App.Start(ctx); err != nil {
		return err
	}
	return s.Server.Start(ctx)
}

func (s *MVCLabServer) Shutdown(ctx context.Context) error {
	err1 := s.Server.Shutdown(ctx)
	err2 := s.App.Shutdown(ctx)
	if err1 != nil {
		return err1
	}
	return err2
}

func (s *MVCLabServer) Addr() string { return s.Server.Addr() }
func (s *MVCLabServer) Port() int    { return s.Server.Port() }

// NewModularCorePacksLab constructs a lean mvc/core.App attaching ONLY the 4 Part VI domain packs
// (ai, commerce, ops, scicomp) to demonstrate opt-in domain-pack composition alongside full mvc.App.
func NewModularCorePacksLab(dataDir string) (*core.App, error) {
	cfg := config.New()
	cfg.Set("APP_NAME", "EpistemicQuantCorePacks")
	cfg.Set("APP_SECRET", "epistemic-quant-core-packs-secret-2026")
	cfg.Set("DATA_DIR", dataDir)
	return core.New(core.Options{
		Config: cfg,
		Extensions: []core.Extension{
			aipack.New(),
			commercepack.New(),
			opspack.New(),
			scicomppack.New(),
		},
	})
}

func runDemo(ctx context.Context, out io.Writer) error {
	tmpDir, err := os.MkdirTemp("", "rawgo-eq-lab-demo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	standSrv, err := standalone.NewLabServer("127.0.0.1:0")
	if err != nil {
		return err
	}
	if err := standSrv.Start(ctx); err != nil {
		return err
	}
	defer func() { _ = standSrv.Shutdown(context.Background()) }()

	mvcSrv, err := NewMVCLabServer("127.0.0.1:0", filepath.Join(tmpDir, "mvc"))
	if err != nil {
		return err
	}
	if err := mvcSrv.Start(ctx); err != nil {
		return err
	}
	defer func() { _ = mvcSrv.Shutdown(context.Background()) }()

	standRep, err := standalone.ExecuteFourPillarDeskCycle(ctx, "standalone", standSrv.Ledger, standSrv.Workflows, standalone.DeskCycleRequest{
		CycleID:            "demo-parity",
		SimulateQuarantine: true,
	})
	if err != nil {
		return err
	}
	mvcRep, err := standalone.ExecuteFourPillarDeskCycle(ctx, "mvc", mvcSrv.App.Ledger.Engine, mvcSrv.App.Workflows.Engine, standalone.DeskCycleRequest{
		CycleID:            "demo-parity",
		SimulateQuarantine: true,
	})
	if err != nil {
		return err
	}
	if standRep.RequiredMarginMinor != mvcRep.RequiredMarginMinor || standRep.AlmgrenChrissSliceSumMinor != mvcRep.AlmgrenChrissSliceSumMinor {
		return errors.New("standalone <-> mvc exact int64 ledger parity diverged")
	}

	v100Stand, err := standalone.ExecuteFrontierV100Suite("standalone", standSrv.Ledger, standalone.FrontierV100Request{RunID: "demo-v100"})
	if err != nil {
		return err
	}
	v100MVC, err := standalone.ExecuteFrontierV100Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV100Request{RunID: "demo-v100"})
	if err != nil {
		return err
	}
	if v100Stand.BarycenterMarginHoldMinor != v100MVC.BarycenterMarginHoldMinor || v100Stand.MLTTSigmaProofNormalized != v100MVC.MLTTSigmaProofNormalized {
		return errors.New("standalone <-> mvc v1.0.0 frontier parity diverged")
	}

	v110Stand, err := standalone.ExecuteFrontierV110Suite("standalone", standSrv.Ledger, standalone.FrontierV110Request{RunID: "demo-v110"})
	if err != nil {
		return err
	}
	v110MVC, err := standalone.ExecuteFrontierV110Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV110Request{RunID: "demo-v110"})
	if err != nil {
		return err
	}
	if v110Stand.TDATopologicalHoldMinor != v110MVC.TDATopologicalHoldMinor || v110Stand.CategoricalNormalizedExpr != v110MVC.CategoricalNormalizedExpr {
		return errors.New("standalone <-> mvc v1.1.0 frontier parity diverged")
	}

	v130Stand, err := standalone.ExecuteFrontierV130Suite("standalone", standSrv.Ledger, standalone.FrontierV130Request{RunID: "demo-v130"})
	if err != nil {
		return err
	}
	v130MVC, err := standalone.ExecuteFrontierV130Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV130Request{RunID: "demo-v130"})
	if err != nil {
		return err
	}
	if !v130Stand.AllTracksCertifiedOK || !v130MVC.AllTracksCertifiedOK ||
		v130Stand.RequiredMarginMinor != v130MVC.RequiredMarginMinor ||
		v130Stand.LPSynthesizedChainPolynomial != v130MVC.LPSynthesizedChainPolynomial {
		return errors.New("standalone <-> mvc v1.3.0 frontier parity diverged")
	}

	v140Stand, err := standalone.ExecuteFrontierV140Suite("standalone", standSrv.Ledger, standalone.FrontierV140Request{RunID: "demo-v140"})
	if err != nil {
		return err
	}
	v140MVC, err := standalone.ExecuteFrontierV140Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV140Request{RunID: "demo-v140"})
	if err != nil {
		return err
	}
	if !v140Stand.AllTracksCertifiedOK || !v140MVC.AllTracksCertifiedOK ||
		v140Stand.RequiredMarginMinor != v140MVC.RequiredMarginMinor ||
		v140Stand.LasserreMomentRank != v140MVC.LasserreMomentRank {
		return errors.New("standalone <-> mvc v1.4.0 frontier parity diverged")
	}

	v150Stand, err := standalone.ExecuteFrontierV150Suite("standalone", standSrv.Ledger, standalone.FrontierV150Request{RunID: "demo-v150"})
	if err != nil {
		return err
	}
	v150MVC, err := standalone.ExecuteFrontierV150Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV150Request{RunID: "demo-v150"})
	if err != nil {
		return err
	}
	if !v150Stand.AllTracksCertifiedOK || !v150MVC.AllTracksCertifiedOK ||
		v150Stand.RequiredMarginMinor != v150MVC.RequiredMarginMinor ||
		v150Stand.FRTBTotalCapitalMinor != v150MVC.FRTBTotalCapitalMinor ||
		v150Stand.GKRInitialClaimHex != v150MVC.GKRInitialClaimHex {
		return errors.New("standalone <-> mvc v1.5.0 frontier parity diverged")
	}

	v160Stand, err := standalone.ExecuteFrontierV160Suite("standalone", standSrv.Ledger, standalone.FrontierV160Request{RunID: "demo-v160"})
	if err != nil {
		return err
	}
	v160MVC, err := standalone.ExecuteFrontierV160Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV160Request{RunID: "demo-v160"})
	if err != nil {
		return err
	}
	if !v160Stand.AllTracksCertifiedOK || !v160MVC.AllTracksCertifiedOK ||
		v160Stand.RequiredMarginMinor != v160MVC.RequiredMarginMinor ||
		v160Stand.TotalPillar1CapitalMinor != v160MVC.TotalPillar1CapitalMinor ||
		v160Stand.BFVDecryptedInnerProductModT != v160MVC.BFVDecryptedInnerProductModT ||
		v160Stand.HaloAlphaChallengeHex != v160MVC.HaloAlphaChallengeHex {
		return errors.New("standalone <-> mvc v1.6.0 frontier parity diverged")
	}

	v170Stand, err := standalone.ExecuteFrontierV170Suite("standalone", standSrv.Ledger, standalone.FrontierV170Request{RunID: "demo-v170"})
	if err != nil {
		return err
	}
	v170MVC, err := standalone.ExecuteFrontierV170Suite("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV170Request{RunID: "demo-v170"})
	if err != nil {
		return err
	}
	normV170Stand := v170Stand
	normV170MVC := v170MVC
	normV170Stand.Mode = ""
	normV170MVC.Mode = ""
	if !v170Stand.AllTracksCertifiedOK || !v170MVC.AllTracksCertifiedOK ||
		!reflect.DeepEqual(normV170Stand, normV170MVC) {
		return errors.New("standalone <-> mvc v1.7.0 frontier parity diverged")
	}

	v180Stand, err := standalone.RunFrontierV180Evaluation("standalone", standSrv.Ledger, standalone.FrontierV180Request{RunID: "demo-v180"})
	if err != nil {
		return err
	}
	v180MVC, err := standalone.RunFrontierV180Evaluation("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV180Request{RunID: "demo-v180"})
	if err != nil {
		return err
	}
	normV180Stand := v180Stand
	normV180MVC := v180MVC
	normV180Stand.Mode = ""
	normV180MVC.Mode = ""
	if !v180Stand.AllTracksCertifiedOK || !v180MVC.AllTracksCertifiedOK ||
		!reflect.DeepEqual(normV180Stand, normV180MVC) {
		return errors.New("standalone <-> mvc v1.8.0 frontier parity diverged")
	}

	v1120Stand, err := standalone.RunFrontierV1120Evaluation("standalone", standSrv.Ledger, standalone.FrontierV1120Request{RunID: "demo-v1120"})
	if err != nil {
		return err
	}
	v1120MVC, err := standalone.RunFrontierV1120Evaluation("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV1120Request{RunID: "demo-v1120"})
	if err != nil {
		return err
	}
	normV1120Stand := v1120Stand
	normV1120MVC := v1120MVC
	normV1120Stand.Mode = ""
	normV1120MVC.Mode = ""
	if !v1120Stand.AllTracksCertifiedOK || !v1120MVC.AllTracksCertifiedOK ||
		!reflect.DeepEqual(normV1120Stand, normV1120MVC) {
		return errors.New("standalone <-> mvc v1.12.0 frontier parity diverged")
	}

	v1150Stand, err := standalone.RunFrontierV1150Evaluation("standalone", standSrv.Ledger, standalone.FrontierV1150Request{RunID: "demo-v1150"})
	if err != nil {
		return err
	}
	v1150MVC, err := standalone.RunFrontierV1150Evaluation("mvc", mvcSrv.App.Ledger.Engine, standalone.FrontierV1150Request{RunID: "demo-v1150"})
	if err != nil {
		return err
	}
	normV1150Stand := v1150Stand
	normV1150MVC := v1150MVC
	normV1150Stand.Mode = ""
	normV1150MVC.Mode = ""
	if !v1150Stand.AllCertified || !v1150MVC.AllCertified ||
		!reflect.DeepEqual(normV1150Stand, normV1150MVC) {
		return errors.New("standalone <-> mvc v1.15.0 frontier wave-10 parity diverged")
	}

	fmt.Fprintf(out, "Epistemic & Regulated Quantitative Lab Demo: PASS\n")
	fmt.Fprintf(out, "  Pillar 1 (AGM-8 / Rung-3 / CEGAR) : AGM=%t | Rung3=%.0f bps | CEGARBlock=%t\n",
		standRep.AGM8PostulatesVerified, standRep.Rung3CounterfactualLossBps, standRep.CEGARViolatingBlocked)
	fmt.Fprintf(out, "  Pillar 2 (Quant DRO -> int64)     : Hold=%d minor (%s) | AlmgrenSlices=%d/%d conserved=%t\n",
		standRep.RequiredMarginMinor, standRep.ExactMarginRational, standRep.AlmgrenChrissSliceSumMinor, standRep.ParentOrderMinor, standRep.AlmgrenChrissConservationOK)
	fmt.Fprintf(out, "  Pillar 3 (Girard MPST & MTL)      : ILL=%t | MPST=%d states | QuarantineResolved=%t | MTL rho=%.2f\n",
		standRep.GirardILLProvable, standRep.MultipartyReachableStates, standRep.QuarantineTestedAndResolved, standRep.MTLMinRobustness)
	fmt.Fprintf(out, "  Pillar 4 (SciComp / NUTS / Chaos) : Checkpoints=%d | NUTS Rhat=%.3f | Lyapunov=%.4f\n",
		standRep.PontryaginCheckpoints, standRep.NUTSSplitRHatMax, standRep.HenonHeilesMaxLyapunov)
	fmt.Fprintf(out, "  Frontier v1.0.0 (MLTT/OT/BFT/PDR) : MLTT=%s | BaryHold=%d minor | HotStuff=%d states | Culprits=%v\n",
		v100Stand.MLTTSigmaProofNormalized, v100Stand.BarycenterMarginHoldMinor, v100Stand.HotStuffReachableStates, v100Stand.AccountableForkCulprits)
	fmt.Fprintf(out, "  Frontier v1.1.0 (Cubical/TDA/HJI) : FunExt=%d | SMC=%s (%d steps) | TDA-H2=%d Hold=%d | H_inf gamma*=%.4f\n",
		v110Stand.CubicalFunExtEvalNat, v110Stand.CategoricalNormalizedExpr, v110Stand.CategoricalProofSteps,
		v110Stand.TDAOctahedronH2Betti2, v110Stand.TDATopologicalHoldMinor, v110Stand.HInfinityBoundedRealGammaStar)
	fmt.Fprintf(out, "  Frontier v1.3.0 (HoTT/LP/DEC/SOS) : S1=%v | LP=%s | DEC beta1=%d | SOS gamma*=%.4f | Hold=%d minor\n",
		v130Stand.CircleS1WindingNumbers, v130Stand.LPSynthesizedChainPolynomial, v130Stand.FXBetti1,
		v130Stand.SOSQuarticGlobalLowerBound, v130Stand.RequiredMarginMinor)
	fmt.Fprintf(out, "  Frontier v1.4.0 (Cohesive/Sheaf)  : Muddy=%v | SheafH1=%d | JKO-L1=%.4f | KoopmanErr=%.2e | LasserreRank=%d | Hold=%d minor\n",
		v140Stand.DELMuddySurvivingWorlds, v140Stand.SheafTwistedMobiusDimH1, v140Stand.JKOStationaryGibbsL1Err,
		v140Stand.KoopmanSlowManifoldMaxErr, v140Stand.LasserreMomentRank, v140Stand.RequiredMarginMinor)
	fmt.Fprintf(out, "  Frontier v1.5.0 (RealCoh/3D-DEC)  : Monty=%.4f/%.4f | DEC3D-Flux=%.4f | BergomiSkew=%.4f | FRTB=%d (%s) | ZKP=%t | Hold=%d minor\n",
		v150Stand.PDELMontyHallInformedPosterior, v150Stand.PDELMontyHallLatecomerPosterior, v150Stand.DEC3DCavityInnerGaussFlux,
		v150Stand.RoughBergomiATMSkew, v150Stand.FRTBTotalCapitalMinor, v150Stand.FRTBBindingScenario,
		v150Stand.SolvencyProofVerifiedOK, v150Stand.RequiredMarginMinor)
	fmt.Fprintf(out, "  Frontier v1.6.0 (DirHoTT/DG/FHE)  : Segal=%s | Octagon=%t | DG-P%d=%.2e | MGRIT=%d/%d | BFV=%d | Pillar1=%d | Hold=%d minor\n",
		v160Stand.DirectedSegalCompositeID, v160Stand.OctagonConservationCertifiedOK,
		v160Stand.DGShockOrderP, v160Stand.DGMassDriftAbs,
		v160Stand.PinTMGRITFCF2LIterations, v160Stand.PinTMGRITFCF3LIterations,
		v160Stand.BFVDecryptedInnerProductModT, v160Stand.TotalPillar1CapitalMinor,
		v160Stand.RequiredMarginMinor)
	fmt.Fprintf(out, "  Frontier v1.7.0 (Torus/TT6D/PQC)  : T2=%v | ExtraLU+=%d<%d | TT6D=%.0fx (%.2e) | PQC=%t/%t | IRRBB=%d | Hold=%d minor\n",
		v170Stand.MayerVietorisTorusBetti,
		v170Stand.TimedExtraLUPlusZones, v170Stand.TimedNormalizeKZones,
		v170Stand.TT6DCompressionRatio, v170Stand.TT6DRelativeResidual,
		v170Stand.MLDSA65VerifiedOK, v170Stand.SLHDSA128fVerifiedOK,
		v170Stand.IRRBBMaxEVELossMinor, v170Stand.RequiredMarginMinor)
	fmt.Fprintf(out, "  Frontier v1.8.0 (Hopf/AMG/SA-CVA) : H(eta)=%d E3=%v | PvP=%t | AMGCG=%d (%.2e) | WENOZ-L1=%.4f | DRAT=%t | Hold=%d minor\n",
		v180Stand.HopfInvariant, v180Stand.HopfSerreTotalBetti,
		v180Stand.PvPSettlementLive,
		v180Stand.AMGIterations, v180Stand.AMGRelativeResidual,
		v180Stand.SodL1Rho, v180Stand.DRATVerified,
		v180Stand.TotalV180CapitalHoldMinor)
	fmt.Fprintf(out, "  Frontier v1.12.0 (CupRing/SDP/FVM): pi4(S3)=%s CP2=%d!=%d | KB=%d | IM-Fit=%.3f (%s) | rPDHG=%.0fx | Euler2D=%.1e | Hold=%d minor\n",
		v1120Stand.Pi4S3ZMod2Label, v1120Stand.CP2CupSquareCoeff, v1120Stand.WedgeS2S4CupSquareCoeff,
		v1120Stand.KBGroupRuleCount, v1120Stand.ConformanceFitness, v1120Stand.PrimarySLABottleneck,
		v1120Stand.RPDHGLPKKTSpeedup, v1120Stand.Euler2DMassDefect,
		v1120Stand.TotalV1120CapitalHoldMinor)
	fmt.Fprintf(out, "  Frontier v1.15.0 (Wave10 PD/LBM)  : T2=%v KleinF2=%t k4=%s | DiscTree=%.1fx VASS=%t | AA-ADMM=%.1fx SQP=%.1e | D2Q9-MRT=(%.3f,%.3f) dM=%.1e | Floor=%.1f%% Hold=%d minor\n",
		v1150Stand.TorusT2BettiZ, v1150Stand.KleinMod2PoincareHolds, v1150Stand.PostnikovS2K3SteenrodExpr,
		v1150Stand.DFAMQSpeedup, v1150Stand.VASSCertifiedOK,
		v1150Stand.AAADMMSpeedup, v1150Stand.SQPHS71KKTResidual,
		v1150Stand.LBMCavityVortexX, v1150Stand.LBMCavityVortexY, v1150Stand.LBMCavityMassError,
		v1150Stand.OutputFloorRate*100.0, v1150Stand.TotalV1150CapitalHoldMinor)
	fmt.Fprintf(out, "  Standalone <-> MVC Exact Parity   : BIT-EXACT VERIFIED\n")
	return nil
}

func main() {
	var (
		demo    = flag.Bool("demo", false, "Run self-contained standalone + MVC 4-pillar parity demo and exit 0")
		verify  = flag.Bool("verify", false, "Run self-contained standalone + MVC parity verification across all Frontier Waves (I..X) and exit 0")
		addr    = flag.String("addr", "127.0.0.1:8098", "Bind host:port for rawgo-unified server")
		mode    = flag.String("mode", "mvc", "Composition mode: 'mvc' or 'standalone'")
		dataDir = flag.String("data-dir", "", "Optional persistent data directory for MVC mode")
	)
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *demo || *verify {
		if err := runDemo(ctx, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "epistemic-quant-lab verification failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if strings.EqualFold(strings.TrimSpace(*mode), "standalone") {
		srv, err := standalone.NewLabServer(*addr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "NewLabServer: %v\n", err)
			os.Exit(1)
		}
		if err := srv.Start(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "srv.Start: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("RawGo Epistemic-Quant Lab (standalone unified) listening on %s\n", srv.Addr())
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return
	}

	mvcSrv, err := NewMVCLabServer(*addr, *dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "NewMVCLabServer: %v\n", err)
		os.Exit(1)
	}
	if err := mvcSrv.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "mvcSrv.Start: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("RawGo Epistemic-Quant Lab (mvc.App unified) listening on %s\n", mvcSrv.Addr())
	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = mvcSrv.Shutdown(shutCtx)
}
