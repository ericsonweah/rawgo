package pm

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"
)

const maxControlBodyBytes = 1 << 20 // 1 MiB

// ControlServerConfig configures the local control plane for a Supervisor.
type ControlServerConfig struct {
	UnixSocketPath   string
	ListenAddr       string
	AuthToken        string
	AllowNonLoopback bool
	ReadTimeout      time.Duration
	WriteTimeout     time.Duration
}

// ControlServer exposes authenticated local control and inspection endpoints over a Unix domain socket or loopback HTTP listener.
type ControlServer struct {
	supervisor *Supervisor
	drain      *DrainController
	cfg        ControlServerConfig
	httpServer *http.Server
	listener   net.Listener
	mu         sync.Mutex
	addr       string
	isUnix     bool
}

// NewControlServer creates and starts a local ControlServer bound to UnixSocketPath or ListenAddr.
func NewControlServer(supervisor *Supervisor, cfg ControlServerConfig) (*ControlServer, error) {
	if supervisor == nil {
		return nil, errors.New("pm: supervisor cannot be nil")
	}
	if cfg.UnixSocketPath == "" && cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:0"
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 10 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 30 * time.Second
	}

	var ln net.Listener
	var isUnix bool
	var err error

	if cfg.UnixSocketPath != "" {
		cleanSock := filepath.Clean(cfg.UnixSocketPath)
		if err := os.MkdirAll(filepath.Dir(cleanSock), 0o700); err != nil {
			return nil, fmt.Errorf("pm: create socket parent dir: %w", err)
		}
		_ = os.Remove(cleanSock)
		ln, err = net.Listen("unix", cleanSock)
		if err != nil {
			return nil, fmt.Errorf("pm: listen unix socket: %w", err)
		}
		if err := os.Chmod(cleanSock, 0o600); err != nil {
			_ = ln.Close()
			return nil, fmt.Errorf("pm: chmod unix socket: %w", err)
		}
		isUnix = true
	} else {
		host, _, splitErr := net.SplitHostPort(cfg.ListenAddr)
		if splitErr != nil {
			return nil, fmt.Errorf("pm: invalid ListenAddr %q: %w", cfg.ListenAddr, splitErr)
		}
		ip := net.ParseIP(host)
		isLoopback := host == "localhost" || (ip != nil && ip.IsLoopback())
		if !isLoopback {
			if !cfg.AllowNonLoopback || strings.TrimSpace(cfg.AuthToken) == "" {
				return nil, fmt.Errorf("%w: non-loopback control address %q requires AllowNonLoopback=true and non-empty AuthToken", ErrUnauthorizedControl, cfg.ListenAddr)
			}
		}
		ln, err = net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			return nil, fmt.Errorf("pm: listen tcp: %w", err)
		}
	}

	srv := &ControlServer{
		supervisor: supervisor,
		drain:      NewDrainController(supervisor),
		cfg:        cfg,
		listener:   ln,
		addr:       ln.Addr().String(),
		isUnix:     isUnix,
	}
	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	srv.httpServer = &http.Server{
		Handler:      srv.authAndLimitMiddleware(mux),
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
	}

	go func() {
		_ = srv.httpServer.Serve(ln)
	}()

	return srv, nil
}

// Addr returns the bound listener address (socket path or TCP host:port).
func (s *ControlServer) Addr() string {
	return s.addr
}

// Drain returns the ControlServer's DrainController for coordinating /livez and /readyz transitions.
func (s *ControlServer) Drain() *DrainController {
	return s.drain
}

// Close gracefully drains and stops the ControlServer listener and removes any Unix socket file.
func (s *ControlServer) Close(ctx context.Context) error {
	if s.drain != nil {
		s.drain.BeginDrain("control_server_close")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.httpServer.Shutdown(ctx)
	if s.isUnix && s.cfg.UnixSocketPath != "" {
		_ = os.Remove(filepath.Clean(s.cfg.UnixSocketPath))
	}
	return err
}

func (s *ControlServer) authAndLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AuthToken != "" {
			authHeader := r.Header.Get("Authorization")
			expected := "Bearer " + s.cfg.AuthToken
			if subtle.ConstantTimeCompare([]byte(authHeader), []byte(expected)) != 1 {
				writeJSONError(w, http.StatusUnauthorized, ErrUnauthorizedControl)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
		next.ServeHTTP(w, r)
	})
}

type controlActionRequest struct {
	Name      string `json:"name"`
	Signal    string `json:"signal,omitempty"`
	Instances int    `json:"instances,omitempty"`
}

func (s *ControlServer) registerRoutes(mux *http.ServeMux) {
	mux.Handle("/livez", s.drain.LivezHandler())
	mux.Handle("/readyz", s.drain.ReadyzHandler())
	mux.HandleFunc("/v1/pm/list", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		writeJSONResponse(w, http.StatusOK, s.supervisor.List())
	})

	mux.HandleFunc("/v1/pm/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		st, err := s.supervisor.Status(name)
		if err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, st)
	})

	mux.HandleFunc("/v1/pm/history", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		hist, err := s.supervisor.RestartHistory(name)
		if err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, hist)
	})

	mux.HandleFunc("/v1/pm/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		stream := StreamName(strings.TrimSpace(r.URL.Query().Get("stream")))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 100
		}
		entries, err := s.supervisor.Logs(name, stream, limit)
		if err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, entries)
	})

	mux.HandleFunc("/v1/pm/metrics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		writeJSONResponse(w, http.StatusOK, s.supervisor.MetricsSnapshot())
	})

	mux.HandleFunc("/v1/pm/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		writeJSONResponse(w, http.StatusOK, CurrentPlatformCapabilities())
	})

	mux.HandleFunc("/v1/pm/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		var spec ProcessSpec
		if err := decodeStrictJSON(r.Body, &spec); err != nil {
			writeJSONError(w, http.StatusBadRequest, err)
			return
		}
		if err := s.supervisor.Register(spec); err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, map[string]string{"status": "registered", "name": spec.Name})
	})

	mux.HandleFunc("/v1/pm/start", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(ctx context.Context, req controlActionRequest) error {
			return s.supervisor.Start(ctx, req.Name)
		})
	})

	mux.HandleFunc("/v1/pm/stop", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(ctx context.Context, req controlActionRequest) error {
			return s.supervisor.Stop(ctx, req.Name)
		})
	})

	mux.HandleFunc("/v1/pm/restart", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(ctx context.Context, req controlActionRequest) error {
			return s.supervisor.Restart(ctx, req.Name)
		})
	})

	mux.HandleFunc("/v1/pm/rolling-restart", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(ctx context.Context, req controlActionRequest) error {
			return s.supervisor.RollingRestart(ctx, req.Name)
		})
	})

	mux.HandleFunc("/v1/pm/reload", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(_ context.Context, req controlActionRequest) error {
			return s.supervisor.Reload(req.Name)
		})
	})

	mux.HandleFunc("/v1/pm/signal", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(_ context.Context, req controlActionRequest) error {
			return s.supervisor.Signal(req.Name, req.Signal)
		})
	})

	mux.HandleFunc("/v1/pm/scale", func(w http.ResponseWriter, r *http.Request) {
		s.handleNameAction(w, r, func(ctx context.Context, req controlActionRequest) error {
			return s.supervisor.Scale(ctx, req.Name, req.Instances)
		})
	})

	mux.HandleFunc("/v1/pm/start-all", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if err := s.supervisor.StartAll(r.Context()); err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("/v1/pm/stop-all", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if err := s.supervisor.StopAll(r.Context()); err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("/v1/pm/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if err := s.supervisor.Shutdown(r.Context()); err != nil {
			writeJSONError(w, statusForError(err), err)
			return
		}
		writeJSONResponse(w, http.StatusOK, map[string]string{"status": "shutting_down"})
	})
}

func (s *ControlServer) handleNameAction(w http.ResponseWriter, r *http.Request, fn func(context.Context, controlActionRequest) error) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req controlActionRequest
	if err := decodeStrictJSON(r.Body, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err)
		return
	}
	if err := fn(r.Context(), req); err != nil {
		writeJSONError(w, statusForError(err), err)
		return
	}
	writeJSONResponse(w, http.StatusOK, map[string]string{"status": "ok", "name": req.Name})
}

func decodeStrictJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func statusForError(err error) int {
	switch {
	case errors.Is(err, ErrProcessNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrProcessAlreadyExists):
		return http.StatusConflict
	case errors.Is(err, ErrInvalidSpec), errors.Is(err, ErrDependencyCycle):
		return http.StatusBadRequest
	case errors.Is(err, ErrUnauthorizedControl):
		return http.StatusUnauthorized
	default:
		return http.StatusInternalServerError
	}
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, err error) {
	writeJSONResponse(w, status, map[string]string{"error": err.Error()})
}

// ControlClient communicates with a running ControlServer over a Unix domain socket or loopback HTTP.
type ControlClient struct {
	baseURL    string
	authToken  string
	httpClient *http.Client
}

// NewUnixControlClient creates a ControlClient that connects to a Unix domain socket.
func NewUnixControlClient(socketPath, authToken string) *ControlClient {
	cleanSock := filepath.Clean(socketPath)
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", cleanSock)
		},
	}
	return &ControlClient{
		baseURL:    "http://unix",
		authToken:  authToken,
		httpClient: &http.Client{Transport: tr, Timeout: 30 * time.Second},
	}
}

// NewTCPControlClient creates a ControlClient that connects to a TCP host:port or HTTP URL.
func NewTCPControlClient(addrOrURL, authToken string) *ControlClient {
	base := strings.TrimSpace(addrOrURL)
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}
	base = strings.TrimRight(base, "/")
	return &ControlClient{
		baseURL:    base,
		authToken:  authToken,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *ControlClient) doJSON(ctx context.Context, method, path string, reqBody, respBody any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var errEnv struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rawResp, &errEnv) == nil && errEnv.Error != "" {
			if resp.StatusCode == http.StatusUnauthorized {
				return fmt.Errorf("%w: %s", ErrUnauthorizedControl, errEnv.Error)
			}
			return errors.New(errEnv.Error)
		}
		return fmt.Errorf("control server returned status %d", resp.StatusCode)
	}
	if respBody != nil && len(rawResp) > 0 {
		return json.Unmarshal(rawResp, respBody)
	}
	return nil
}

// List returns all managed process statuses from the remote ControlServer.
func (c *ControlClient) List(ctx context.Context) ([]ProcessStatus, error) {
	var out []ProcessStatus
	err := c.doJSON(ctx, http.MethodGet, "/v1/pm/list", nil, &out)
	return out, err
}

// Status returns the diagnostic ProcessStatus for nameOrInstanceID.
func (c *ControlClient) Status(ctx context.Context, nameOrInstanceID string) (ProcessStatus, error) {
	var out ProcessStatus
	q := url.Values{"name": {nameOrInstanceID}}
	err := c.doJSON(ctx, http.MethodGet, "/v1/pm/status?"+q.Encode(), nil, &out)
	return out, err
}

// RestartHistory returns the restart history for nameOrInstanceID.
func (c *ControlClient) RestartHistory(ctx context.Context, nameOrInstanceID string) ([]RestartRecord, error) {
	var out []RestartRecord
	q := url.Values{"name": {nameOrInstanceID}}
	err := c.doJSON(ctx, http.MethodGet, "/v1/pm/history?"+q.Encode(), nil, &out)
	return out, err
}

// Logs returns the buffered log lines for nameOrInstanceID.
func (c *ControlClient) Logs(ctx context.Context, nameOrInstanceID string, stream StreamName, limit int) ([]LogEntry, error) {
	var out []LogEntry
	q := url.Values{
		"name":   {nameOrInstanceID},
		"stream": {string(stream)},
		"limit":  {strconv.Itoa(limit)},
	}
	err := c.doJSON(ctx, http.MethodGet, "/v1/pm/logs?"+q.Encode(), nil, &out)
	return out, err
}

// Metrics returns the supervisor metrics snapshot.
func (c *ControlClient) Metrics(ctx context.Context) (SupervisorMetricsSnapshot, error) {
	var out SupervisorMetricsSnapshot
	err := c.doJSON(ctx, http.MethodGet, "/v1/pm/metrics", nil, &out)
	return out, err
}

// Capabilities returns the remote platform capability descriptor.
func (c *ControlClient) Capabilities(ctx context.Context) (PlatformCapabilities, error) {
	var out PlatformCapabilities
	err := c.doJSON(ctx, http.MethodGet, "/v1/pm/capabilities", nil, &out)
	return out, err
}

// Register registers a new ProcessSpec on the remote supervisor.
func (c *ControlClient) Register(ctx context.Context, spec ProcessSpec) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/register", spec, nil)
}

// Start starts a process on the remote supervisor.
func (c *ControlClient) Start(ctx context.Context, name string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/start", controlActionRequest{Name: name}, nil)
}

// Stop stops a process on the remote supervisor.
func (c *ControlClient) Stop(ctx context.Context, name string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/stop", controlActionRequest{Name: name}, nil)
}

// Restart restarts a process on the remote supervisor.
func (c *ControlClient) Restart(ctx context.Context, name string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/restart", controlActionRequest{Name: name}, nil)
}

// RollingRestart performs a rolling restart of a multi-instance process template.
func (c *ControlClient) RollingRestart(ctx context.Context, name string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/rolling-restart", controlActionRequest{Name: name}, nil)
}

// Reload sends the reload signal to a process on the remote supervisor.
func (c *ControlClient) Reload(ctx context.Context, name string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/reload", controlActionRequest{Name: name}, nil)
}

// Signal sends an explicit signal to a process on the remote supervisor.
func (c *ControlClient) Signal(ctx context.Context, name, signalName string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/signal", controlActionRequest{Name: name, Signal: signalName}, nil)
}

// Scale scales a process template on the remote supervisor.
func (c *ControlClient) Scale(ctx context.Context, name string, instances int) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/scale", controlActionRequest{Name: name, Instances: instances}, nil)
}

// StartAll starts all registered processes in topological dependency order.
func (c *ControlClient) StartAll(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/start-all", map[string]string{}, nil)
}

// StopAll stops all running processes in reverse topological dependency order.
func (c *ControlClient) StopAll(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/stop-all", map[string]string{}, nil)
}

// Shutdown shuts down the remote supervisor.
func (c *ControlClient) Shutdown(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/pm/shutdown", map[string]string{}, nil)
}

// ManifestFile defines a declarative JSON configuration file of managed processes.
type ManifestFile struct {
	StateDir  string        `json:"state_dir,omitempty"`
	Processes []ProcessSpec `json:"processes"`
}

// ParseManifestJSON parses and validates a JSON manifest of ProcessSpecs, returning the manifest and topological wave order.
func ParseManifestJSON(data []byte) (ManifestFile, [][]string, error) {
	var mf ManifestFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&mf); err != nil {
		return ManifestFile{}, nil, fmt.Errorf("%w: manifest parse error: %v", ErrInvalidSpec, err)
	}
	waves, err := ValidateSpecsAndTopologicalOrder(mf.Processes)
	if err != nil {
		return ManifestFile{}, nil, err
	}
	return mf, waves, nil
}

// LoadManifestFile loads and validates a declarative JSON manifest from disk.
func LoadManifestFile(path string) (ManifestFile, [][]string, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return ManifestFile{}, nil, err
	}
	return ParseManifestJSON(raw)
}

// RunCLI executes the rawgo-pm command-line interface and returns a standard process exit code (0 on success).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printCLIUsage(stderr)
		return 2
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "help", "-h", "--help":
		printCLIUsage(stdout)
		return 0

	case "capabilities":
		fs := flag.NewFlagSet("capabilities", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		caps := CurrentPlatformCapabilities()
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(caps)
			return 0
		}
		fmt.Fprintf(stdout, "OS/Arch:              %s/%s\n", caps.OS, caps.Arch)
		fmt.Fprintf(stdout, "Process Groups:       %v\n", caps.ProcessGroups)
		fmt.Fprintf(stdout, "POSIX Signals:        %v\n", caps.PosixSignals)
		fmt.Fprintf(stdout, "Unix Domain Sockets:  %v\n", caps.UnixDomainControlSocket)
		fmt.Fprintf(stdout, "Resource Usage Rusage:%v\n", caps.ResourceUsageFromWait)
		return 0

	case "validate":
		fs := flag.NewFlagSet("validate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to process manifest JSON file")
		asJSON := fs.Bool("json", false, "Emit JSON output")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if *cfgPath == "" {
			fmt.Fprintln(stderr, "error: -config <manifest.json> is required")
			return 2
		}
		mf, waves, err := LoadManifestFile(*cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "validation failed: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"valid":     true,
				"processes": len(mf.Processes),
				"waves":     waves,
			})
			return 0
		}
		fmt.Fprintf(stdout, "Manifest valid (%d processes across %d dependency waves)\n", len(mf.Processes), len(waves))
		for i, w := range waves {
			fmt.Fprintf(stdout, "  Wave %d: %s\n", i+1, strings.Join(w, ", "))
		}
		return 0

	case "run-foreground":
		fs := flag.NewFlagSet("run-foreground", flag.ContinueOnError)
		fs.SetOutput(stderr)
		cfgPath := fs.String("config", "", "Path to process manifest JSON file")
		sockPath := fs.String("socket", "", "Optional Unix domain socket path for control server")
		addr := fs.String("addr", "127.0.0.1:0", "Loopback TCP address for control server")
		token := fs.String("token", os.Getenv("RAWGO_PM_TOKEN"), "Bearer token for control server")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if *cfgPath == "" {
			fmt.Fprintln(stderr, "error: -config <manifest.json> is required")
			return 2
		}
		mf, _, err := LoadManifestFile(*cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "manifest error: %v\n", err)
			return 1
		}
		sup, err := NewSupervisor(SupervisorConfig{StateDir: mf.StateDir})
		if err != nil {
			fmt.Fprintf(stderr, "supervisor init error: %v\n", err)
			return 1
		}
		for _, sp := range mf.Processes {
			if err := sup.Register(sp); err != nil {
				fmt.Fprintf(stderr, "register %s failed: %v\n", sp.Name, err)
				return 1
			}
		}
		ctrl, err := NewControlServer(sup, ControlServerConfig{
			UnixSocketPath: *sockPath,
			ListenAddr:     *addr,
			AuthToken:      *token,
		})
		if err != nil {
			fmt.Fprintf(stderr, "control server failed: %v\n", err)
			return 1
		}
		defer ctrl.Close(context.Background())

		fmt.Fprintf(stdout, "rawgo-pm supervisor listening on %s\n", ctrl.Addr())
		if err := sup.StartAll(ctx); err != nil {
			fmt.Fprintf(stderr, "start-all failed: %v\n", err)
			_ = sup.Shutdown(context.Background())
			return 1
		}

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sigCh)

		select {
		case <-ctx.Done():
		case <-sigCh:
		}
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = sup.Shutdown(shutCtx)
		return 0

	case "list", "status", "start", "stop", "restart", "rolling-restart", "reload", "scale", "logs", "metrics", "shutdown":
		return runRemoteCLICommand(ctx, sub, rest, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "unknown command %q\n", sub)
		printCLIUsage(stderr)
		return 2
	}
}

func runRemoteCLICommand(ctx context.Context, sub string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	sockPath := fs.String("socket", os.Getenv("RAWGO_PM_SOCKET"), "Unix domain socket path")
	addr := fs.String("addr", os.Getenv("RAWGO_PM_ADDR"), "Loopback TCP address or HTTP URL")
	token := fs.String("token", os.Getenv("RAWGO_PM_TOKEN"), "Control plane auth token")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	streamFlag := fs.String("stream", "", "Log stream filter (stdout or stderr)")
	limitFlag := fs.Int("limit", 50, "Log tail line limit")

	// Extract positional arguments before or after flags so both `status web -addr ...` and `status -addr ... web` work
	var flagArgs []string
	var posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
			if !strings.Contains(a, "=") && a != "-json" && a != "--json" && i+1 < len(args) {
				flagArgs = append(flagArgs, args[i+1])
				i++
			}
		} else {
			posArgs = append(posArgs, a)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}

	var client *ControlClient
	if *sockPath != "" {
		client = NewUnixControlClient(*sockPath, *token)
	} else if *addr != "" {
		client = NewTCPControlClient(*addr, *token)
	} else {
		fmt.Fprintln(stderr, "error: specify -socket <path> or -addr <host:port>")
		return 2
	}

	switch sub {
	case "list":
		items, err := client.List(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(items)
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "INSTANCE\tSTATE\tPID\tREADY\tRESTARTS\tUPTIME")
		for _, it := range items {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%v\t%d\t%s\n",
				it.InstanceID, it.State, it.PID, it.Ready, it.RestartCount, it.Uptime.Round(time.Millisecond))
		}
		_ = tw.Flush()
		return 0

	case "status":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: status requires <name>")
			return 2
		}
		st, err := client.Status(ctx, posArgs[0])
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(st)
			return 0
		}
		fmt.Fprintf(stdout, "Instance:   %s (Template: %s)\n", st.InstanceID, st.TemplateName)
		fmt.Fprintf(stdout, "State:      %s (Ready: %v, Healthy: %v)\n", st.State, st.Ready, st.Healthy)
		fmt.Fprintf(stdout, "PID / PGID: %d / %d\n", st.PID, st.PGID)
		fmt.Fprintf(stdout, "Restarts:   %d (Consecutive Fails: %d)\n", st.RestartCount, st.ConsecutiveFails)
		fmt.Fprintf(stdout, "Last Exit:  code=%d signal=%q error=%q\n", st.LastExitCode, st.LastSignal, st.LastError)
		return 0

	case "start":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: start requires <name>")
			return 2
		}
		if err := client.Start(ctx, posArgs[0]); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "started %s\n", posArgs[0])
		return 0

	case "stop":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: stop requires <name>")
			return 2
		}
		if err := client.Stop(ctx, posArgs[0]); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "stopped %s\n", posArgs[0])
		return 0

	case "restart":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: restart requires <name>")
			return 2
		}
		if err := client.Restart(ctx, posArgs[0]); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "restarted %s\n", posArgs[0])
		return 0

	case "rolling-restart":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: rolling-restart requires <name>")
			return 2
		}
		if err := client.RollingRestart(ctx, posArgs[0]); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "rolling-restarted %s\n", posArgs[0])
		return 0

	case "reload":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: reload requires <name>")
			return 2
		}
		if err := client.Reload(ctx, posArgs[0]); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "reloaded %s\n", posArgs[0])
		return 0

	case "scale":
		if len(posArgs) < 2 {
			fmt.Fprintln(stderr, "error: scale requires <name> <instances>")
			return 2
		}
		n, err := strconv.Atoi(posArgs[1])
		if err != nil {
			fmt.Fprintf(stderr, "error: invalid instance count %q\n", posArgs[1])
			return 2
		}
		if err := client.Scale(ctx, posArgs[0], n); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "scaled %s to %d instances\n", posArgs[0], n)
		return 0

	case "logs":
		if len(posArgs) < 1 {
			fmt.Fprintln(stderr, "error: logs requires <name>")
			return 2
		}
		entries, err := client.Logs(ctx, posArgs[0], StreamName(*streamFlag), *limitFlag)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(entries)
			return 0
		}
		for _, e := range entries {
			fmt.Fprintf(stdout, "%s [%s] (%s) %s\n", e.Timestamp.Format(time.RFC3339), e.Stream, e.InstanceID, e.Line)
		}
		return 0

	case "metrics":
		m, err := client.Metrics(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		_ = json.NewEncoder(stdout).Encode(m)
		return 0

	case "shutdown":
		if err := client.Shutdown(ctx); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "supervisor shutdown complete")
		return 0
	}
	return 2
}

func printCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-pm <command> [options]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  capabilities       Inspect platform process-management capabilities")
	fmt.Fprintln(w, "  validate           Validate a process manifest JSON file and print dependency waves")
	fmt.Fprintln(w, "  run-foreground     Start supervisor in foreground with manifest and local control server")
	fmt.Fprintln(w, "  list               List all supervised processes and states")
	fmt.Fprintln(w, "  status <name>      Inspect detailed status of a supervised process")
	fmt.Fprintln(w, "  start <name>       Start a process")
	fmt.Fprintln(w, "  stop <name>        Gracefully stop a process")
	fmt.Fprintln(w, "  restart <name>     Restart a process")
	fmt.Fprintln(w, "  rolling-restart    Perform zero-downtime rolling restart of a scaled process")
	fmt.Fprintln(w, "  reload <name>      Send reload signal (e.g. SIGHUP) to a running process")
	fmt.Fprintln(w, "  scale <name> <n>   Scale a process template to n instances")
	fmt.Fprintln(w, "  logs <name>        Retrieve buffered stdout/stderr log lines")
	fmt.Fprintln(w, "  metrics            Retrieve supervisor operational metrics")
	fmt.Fprintln(w, "  shutdown           Gracefully stop all processes and shut down supervisor")
}
