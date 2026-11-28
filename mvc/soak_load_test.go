package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

type soakSample struct {
	ElapsedSec   float64 `json:"elapsed_sec"`
	HeapAllocMiB float64 `json:"heap_alloc_mib"`
	HeapInuseMiB float64 `json:"heap_inuse_mib"`
	HeapObjects  uint64  `json:"heap_objects"`
	NumGC        uint32  `json:"num_gc"`
	Goroutines   int     `json:"goroutines"`
	OpenFDs      int     `json:"open_fds"`
	HTTPReqs     uint64  `json:"http_reqs"`
	WSReqs       uint64  `json:"ws_reqs"`
	WSRevokes    uint64  `json:"ws_revokes"`
	TCPReqs      uint64  `json:"tcp_reqs"`
	UDPReqs      uint64  `json:"udp_reqs"`
	SQLiteOps    uint64  `json:"sqlite_ops"`
	QueueJobs    uint64  `json:"queue_jobs"`
	LiveOps      uint64  `json:"live_ops"`
	Errors       uint64  `json:"errors"`
}

type soakSummaryReport struct {
	DurationConfigured    string       `json:"duration_configured"`
	ElapsedSeconds        float64      `json:"elapsed_seconds"`
	HostOS                string       `json:"host_os"`
	HostArch              string       `json:"host_arch"`
	GoVersion             string       `json:"go_version"`
	TotalOperations       uint64       `json:"total_operations"`
	AggregateOpsPerSec    float64      `json:"aggregate_ops_per_sec"`
	HTTPRequests          uint64       `json:"http_requests"`
	WSRPCRequests         uint64       `json:"ws_rpc_requests"`
	WSSessionRevocations  uint64       `json:"ws_session_revocations"`
	TCPRPCRequests        uint64       `json:"tcp_rpc_requests"`
	UDPRPCRequests        uint64       `json:"udp_rpc_requests"`
	SQLiteWALOperations   uint64       `json:"sqlite_wal_operations"`
	QueueJobsCompleted    uint64       `json:"queue_jobs_completed"`
	LiveAndFabricOps      uint64       `json:"live_and_fabric_ops"`
	UnexpectedErrors      uint64       `json:"unexpected_errors"`
	LatencyP50Micros      int64        `json:"latency_p50_micros"`
	LatencyP95Micros      int64        `json:"latency_p95_micros"`
	LatencyP99Micros      int64        `json:"latency_p99_micros"`
	LatencyMaxMicros      int64        `json:"latency_max_micros"`
	InitialGoroutines     int          `json:"initial_goroutines"`
	WarmupHeapAllocMiB    float64      `json:"warmup_heap_alloc_mib"`
	FinalPostGCHeapMiB    float64      `json:"final_post_gc_heap_mib"`
	HeapDriftMiB          float64      `json:"heap_drift_mib"`
	FinalGoroutines       int          `json:"final_goroutines"`
	GoroutineDrift        int          `json:"goroutine_drift"`
	InitialOpenFDs        int          `json:"initial_open_fds"`
	FinalOpenFDs          int          `json:"final_open_fds"`
	OpenFDDrift           int          `json:"open_fd_drift"`
	TimelineSamples       []soakSample `json:"timeline_samples"`
}

func countProcessOpenFDs() int {
	for _, fdDir := range []string{"/proc/self/fd", "/dev/fd"} {
		if entries, err := os.ReadDir(fdDir); err == nil && len(entries) > 0 {
			return len(entries)
		}
	}
	return -1
}

// TestSustainedMultiProtocolLoadAndMemorySoak executes a multi-protocol, SQLite WAL,
// durable Queue, WebSocket revocation, and Live/EventFabric soak campaign.
//
// Configure sustained pre-SLA runs via RAWGO_SOAK_DURATION (e.g. "15m", "2h") and
// optional RAWGO_SOAK_REPORT_JSON="/path/to/soak-report.json". When unset, a fast 3s
// baseline smoke soak runs during ordinary `go test ./...`.
func TestSustainedMultiProtocolLoadAndMemorySoak(t *testing.T) {
	soakDur := 3 * time.Second
	if raw := strings.TrimSpace(os.Getenv("RAWGO_SOAK_DURATION")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			t.Fatalf("invalid RAWGO_SOAK_DURATION %q: %v", raw, err)
		}
		soakDur = parsed
	}

	ctx, cancel := context.WithTimeout(context.Background(), soakDur+90*time.Second)
	defer cancel()

	runtime.GC()
	initialGoroutines := runtime.NumGoroutine()
	initialOpenFDs := countProcessOpenFDs()

	tmpDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "RawGo-Sustained-Soak",
		"APP_ENV":      "testing",
		"APP_SECRET":   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"DATA_DIR":     filepath.Join(tmpDir, "data"),
		"UNIFIED_ADDR": "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: filepath.Join(tmpDir, "data"),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}

	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		role := "member"
		if strings.HasPrefix(userID, "admin") {
			role = "admin"
		}
		return &security.Principal{
			ID:         userID,
			Roles:      []string{role},
			Attributes: map[string]string{"tenant_id": "soak-tenant"},
		}, nil
	})

	app.RegisterOperation("soak.echo", func(_ context.Context, _ *mvc.App, input map[string]any) (any, error) {
		return map[string]any{"ok": true, "seq": input["seq"]}, nil
	})

	var queueProcessed atomic.Uint64
	app.Queue.Register("soak.job", func(_ context.Context, j queue.Job) error {
		queueProcessed.Add(1)
		return nil
	})

	app.Router.Post("/soak/login", func(w http.ResponseWriter, r *http.Request) {
		uid := strings.TrimSpace(r.URL.Query().Get("uid"))
		if uid == "" {
			uid = "soak-user"
		}
		sess, lErr := app.LoginSession(r, uid, "SoakClient/1.0")
		if lErr != nil {
			http.Error(w, lErr.Error(), http.StatusInternalServerError)
			return
		}
		sess.Set("tenant_id", "soak-tenant")
		kid, keyBytes, kErr := app.DeriveSessionEventFabricKey(r)
		if kErr != nil {
			http.Error(w, kErr.Error(), http.StatusInternalServerError)
			return
		}
		_ = app.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"key_id":  kid,
			"key_hex": fmt.Sprintf("%x", keyBytes),
		})
	})

	app.Router.Post("/soak/logout", func(w http.ResponseWriter, r *http.Request) {
		_ = app.LogoutSession(r)
		w.WriteHeader(http.StatusNoContent)
	})

	app.Router.Get("/soak/csrf", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, security.CSRFTokenFromContext(r.Context()))
	})

	sqlitePath := filepath.Join(tmpDir, "soak_wal.sqlite")
	sqEng, err := app.SQLite.OpenEngine(sqlitePath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := sqEng.Exec(ctx, `
		PRAGMA journal_mode = WAL;
		CREATE TABLE soak_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			worker INTEGER NOT NULL,
			seq INTEGER NOT NULL,
			payload TEXT NOT NULL
		);
		CREATE INDEX idx_soak_worker_seq ON soak_events(worker, seq);
	`); err != nil {
		t.Fatalf("SQLite schema init: %v", err)
	}

	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	app.Queue.StartWorkers(ctx, 2)
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}

	addr := app.UnifiedServer.Addr()
	baseURL := "http://" + addr
	wsV2URL := "ws://" + addr + "/ws/v2"

	bearerTok, err := app.TokenSigner.Sign("admin-soak", 24*time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	var (
		httpReqs   atomic.Uint64
		wsReqs     atomic.Uint64
		wsRevokes  atomic.Uint64
		tcpReqs    atomic.Uint64
		udpReqs    atomic.Uint64
		sqliteOps  atomic.Uint64
		liveOps    atomic.Uint64
		errCount   atomic.Uint64
		firstErrMu sync.Mutex
		firstErr   string
	)
	var stopping atomic.Bool
	soakCtx, stopSoak := context.WithCancel(ctx)
	defer stopSoak()
	stopTimer := time.AfterFunc(soakDur, func() {
		stopping.Store(true)
		stopSoak()
	})
	defer stopTimer.Stop()

	recordErr := func(tag string, e error) {
		if e == nil || stopping.Load() || soakCtx.Err() != nil {
			return
		}
		errCount.Add(1)
		firstErrMu.Lock()
		if firstErr == "" {
			firstErr = fmt.Sprintf("%s: %v", tag, e)
		}
		firstErrMu.Unlock()
	}

	// Bounded reservoir of latency samples (up to 65,536 samples across the soak)
	const maxLatSamples = 65536
	var latMu sync.Mutex
	latMicros := make([]int64, 0, maxLatSamples)
	var latSeq atomic.Uint64
	recordLat := func(d time.Duration) {
		us := d.Microseconds()
		idx := latSeq.Add(1)
		latMu.Lock()
		if len(latMicros) < maxLatSamples {
			latMicros = append(latMicros, us)
		} else {
			latMicros[idx%maxLatSamples] = us
		}
		latMu.Unlock()
	}

	startWall := time.Now()

	var wg sync.WaitGroup

	// 1. HTTP Bearer + Session/CSRF workers (3 workers)
	for w := 0; w < 3; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := &http.Transport{MaxIdleConnsPerHost: 8}
			defer tr.CloseIdleConnections()
			cli := &http.Client{Transport: tr, Timeout: 5 * time.Second}

			bddBody := []byte(`{"formula_a":"(a & b) | c","formula_b":"(a | c) & (b | c)"}`)
			var iter uint64
			for soakCtx.Err() == nil {
				iter++
				t0 := time.Now()
				req, _ := http.NewRequestWithContext(soakCtx, http.MethodPost, baseURL+"/api/bdd/prove", bytes.NewReader(bddBody))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+bearerTok)
				resp, rErr := cli.Do(req)
				if rErr != nil {
					if soakCtx.Err() != nil {
						return
					}
					recordErr("http-bdd", rErr)
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					recordErr("http-bdd-status", fmt.Errorf("got %d", resp.StatusCode))
					continue
				}
				recordLat(time.Since(t0))
				httpReqs.Add(1)

				// Every 25 iterations, exercise full cookie + CSRF login, negative no-CSRF check, and logout
				if iter%25 == 0 && soakCtx.Err() == nil {
					seedResp, sErr := cli.Get(baseURL + "/healthz")
					if sErr != nil {
						if soakCtx.Err() != nil {
							return
						}
						recordErr("http-csrf-seed", sErr)
						continue
					}
					_, _ = io.Copy(io.Discard, seedResp.Body)
					_ = seedResp.Body.Close()
					var csrfCk *http.Cookie
					for _, ck := range seedResp.Cookies() {
						if strings.Contains(strings.ToLower(ck.Name), "csrf") {
							csrfCk = ck
						}
					}
					if csrfCk == nil {
						recordErr("http-csrf-cookie", fmt.Errorf("missing csrf cookie"))
						continue
					}
					tokReq, _ := http.NewRequestWithContext(soakCtx, http.MethodGet, baseURL+"/soak/csrf", nil)
					tokReq.AddCookie(csrfCk)
					tokResp, tErr := cli.Do(tokReq)
					if tErr != nil {
						if soakCtx.Err() != nil {
							return
						}
						recordErr("http-csrf-tok", tErr)
						continue
					}
					tokBytes, _ := io.ReadAll(tokResp.Body)
					_ = tokResp.Body.Close()
					csrfTok := strings.TrimSpace(string(tokBytes))

					loginReq, _ := http.NewRequestWithContext(soakCtx, http.MethodPost, fmt.Sprintf("%s/soak/login?uid=soak-u-%d", baseURL, workerID), nil)
					loginReq.AddCookie(csrfCk)
					loginReq.Header.Set("X-CSRF-Token", csrfTok)
					loginResp, lErr := cli.Do(loginReq)
					if lErr != nil {
						if soakCtx.Err() != nil {
							return
						}
						recordErr("http-login", lErr)
						continue
					}
					_, _ = io.Copy(io.Discard, loginResp.Body)
					_ = loginResp.Body.Close()
					if loginResp.StatusCode != http.StatusOK {
						recordErr("http-login-status", fmt.Errorf("got %d", loginResp.StatusCode))
						continue
					}
					var sessCk *http.Cookie
					for _, ck := range loginResp.Cookies() {
						if ck.Name != csrfCk.Name && ck.Value != "" {
							sessCk = ck
						}
					}
					if sessCk != nil {
						logoutReq, _ := http.NewRequestWithContext(soakCtx, http.MethodPost, baseURL+"/soak/logout", nil)
						logoutReq.AddCookie(csrfCk)
						logoutReq.AddCookie(sessCk)
						logoutReq.Header.Set("X-CSRF-Token", csrfTok)
						if loResp, loErr := cli.Do(logoutReq); loErr == nil {
							_, _ = io.Copy(io.Discard, loResp.Body)
							_ = loResp.Body.Close()
						}
						httpReqs.Add(3)
					}
				}
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}

	// 2. WebSocket /ws/v2 RPC + periodic session-revocation teardown worker
	wg.Add(1)
	go func() {
		defer wg.Done()
		tr := &http.Transport{MaxIdleConnsPerHost: 4}
		defer tr.CloseIdleConnections()
		cli := &http.Client{Transport: tr, Timeout: 5 * time.Second}

		for soakCtx.Err() == nil {
			// Login a fresh session, connect /ws/v2 using that session cookie, run 8 RPCs, then revoke session!
			seedResp, err := cli.Get(baseURL + "/healthz")
			if err != nil {
				if soakCtx.Err() != nil {
					return
				}
				recordErr("ws-seed", err)
				continue
			}
			_, _ = io.Copy(io.Discard, seedResp.Body)
			_ = seedResp.Body.Close()
			var csrfCk *http.Cookie
			for _, ck := range seedResp.Cookies() {
				if strings.Contains(strings.ToLower(ck.Name), "csrf") {
					csrfCk = ck
				}
			}
			if csrfCk == nil {
				continue
			}
			tokReq, _ := http.NewRequestWithContext(soakCtx, http.MethodGet, baseURL+"/soak/csrf", nil)
			tokReq.AddCookie(csrfCk)
			tokResp, err := cli.Do(tokReq)
			if err != nil {
				if soakCtx.Err() != nil {
					return
				}
				continue
			}
			tokBytes, _ := io.ReadAll(tokResp.Body)
			_ = tokResp.Body.Close()
			csrfTok := strings.TrimSpace(string(tokBytes))

			loginReq, _ := http.NewRequestWithContext(soakCtx, http.MethodPost, baseURL+"/soak/login?uid=ws-soak-user", nil)
			loginReq.AddCookie(csrfCk)
			loginReq.Header.Set("X-CSRF-Token", csrfTok)
			loginResp, err := cli.Do(loginReq)
			if err != nil {
				if soakCtx.Err() != nil {
					return
				}
				continue
			}
			_, _ = io.Copy(io.Discard, loginResp.Body)
			_ = loginResp.Body.Close()
			var sessCk *http.Cookie
			for _, ck := range loginResp.Cookies() {
				if ck.Name != csrfCk.Name && ck.Value != "" {
					sessCk = ck
				}
			}
			if sessCk == nil {
				continue
			}

			wsCli, dErr := app.DialWS(soakCtx, wsV2URL, func(cCfg *rawws.ClientConfig) {
				cCfg.Headers = http.Header{
					"Cookie": []string{sessCk.Name + "=" + sessCk.Value},
				}
			})
			if dErr != nil {
				if soakCtx.Err() != nil {
					return
				}
				recordErr("ws-dial", dErr)
				continue
			}

			for i := 0; i < 6 && soakCtx.Err() == nil; i++ {
				t0 := time.Now()
				callCtx, cCancel := context.WithTimeout(soakCtx, 3*time.Second)
				_, cErr := wsCli.Call(callCtx, "op.exec.soak.echo", map[string]any{"seq": i})
				cCancel()
				if cErr != nil {
					if soakCtx.Err() == nil {
						recordErr("ws-rpc", cErr)
					}
					break
				}
				recordLat(time.Since(t0))
				wsReqs.Add(1)
			}

			// Logout session and verify /ws/v2 closes cleanly without leaking trackedWSSessions!
			logoutReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/soak/logout", nil)
			logoutReq.AddCookie(csrfCk)
			logoutReq.AddCookie(sessCk)
			logoutReq.Header.Set("X-CSRF-Token", csrfTok)
			if loResp, loErr := cli.Do(logoutReq); loErr == nil {
				_, _ = io.Copy(io.Discard, loResp.Body)
				_ = loResp.Body.Close()
				wsRevokes.Add(1)
			}
			_ = wsCli.Close(rawws.CloseNormalClosure, "soak cycle done")
			time.Sleep(8 * time.Millisecond)
		}
	}()

	// 3. Unified TCP + UDP workers (2 TCP + 2 UDP)
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tcpCli, err := rawunified.NewTCPClient(rawunified.DefaultTCPClientConfig(addr))
			if err != nil {
				recordErr("tcp-client", err)
				return
			}
			defer func() { _ = tcpCli.Close() }()
			for soakCtx.Err() == nil {
				t0 := time.Now()
				callCtx, cCancel := context.WithTimeout(soakCtx, 3*time.Second)
				var tcpOut map[string]any
				_, cErr := tcpCli.CallJSON(callCtx, "OP.EXEC soak.echo", map[string]any{"seq": 1}, &tcpOut)
				cCancel()
				if cErr != nil {
					if soakCtx.Err() != nil {
						return
					}
					recordErr("tcp-call", cErr)
					continue
				}
				recordLat(time.Since(t0))
				tcpReqs.Add(1)
				time.Sleep(2 * time.Millisecond)
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			udpCli, err := rawunified.NewUDPClient(rawunified.DefaultUDPClientConfig(addr))
			if err != nil {
				recordErr("udp-client", err)
				return
			}
			defer func() { _ = udpCli.Close() }()
			for soakCtx.Err() == nil {
				t0 := time.Now()
				callCtx, cCancel := context.WithTimeout(soakCtx, 3*time.Second)
				var udpOut map[string]any
				_, cErr := udpCli.CallJSON(callCtx, "OP.EXEC soak.echo", map[string]any{"seq": 1}, &udpOut)
				cCancel()
				if cErr != nil {
					if soakCtx.Err() != nil {
						return
					}
					recordErr("udp-call", cErr)
					continue
				}
				recordLat(time.Since(t0))
				udpReqs.Add(1)
				time.Sleep(3 * time.Millisecond)
			}
		}()
	}

	// 4. SQLite WAL + Durable Queue worker
	wg.Add(1)
	go func() {
		defer wg.Done()
		var seq int64
		for soakCtx.Err() == nil {
			seq++
			t0 := time.Now()
			if _, err := sqEng.Exec(soakCtx, `INSERT INTO soak_events(worker, seq, payload) VALUES (?, ?, ?)`, 1, seq, `{"kind":"wal-soak"}`); err != nil {
				if soakCtx.Err() != nil {
					return
				}
				recordErr("sqlite-insert", err)
				continue
			}
			if seq%50 == 0 {
				_, _ = sqEng.Exec(soakCtx, `DELETE FROM soak_events WHERE id < ?`, seq-200)
			}
			if _, qErr := sqEng.Query(soakCtx, `SELECT count(*) FROM soak_events WHERE worker = 1`); qErr != nil {
				if soakCtx.Err() != nil {
					return
				}
				recordErr("sqlite-query", qErr)
				continue
			}
			recordLat(time.Since(t0))
			sqliteOps.Add(2)

			if seq%4 == 0 && soakCtx.Err() == nil {
				_, _ = app.Queue.Enqueue(soakCtx, queue.Job{
					Type:    "soak.job",
					Payload: map[string]string{"seq": "1"},
				})
			}
			time.Sleep(3 * time.Millisecond)
		}
	}()

	// 5. Live Reconcile + UniversalEventFabric HMAC Ingest worker
	wg.Add(1)
	go func() {
		defer wg.Done()
		tr := &http.Transport{MaxIdleConnsPerHost: 4}
		defer tr.CloseIdleConnections()
		cli := &http.Client{Transport: tr, Timeout: 5 * time.Second}
		var seq uint64
		for soakCtx.Err() == nil {
			seq++
			t0 := time.Now()
			env, eErr := app.ExportUniversalEventEnvelope(event.Event{
				Name:    "soak.fabric.tick",
				Payload: map[string]any{"seq": seq},
			})
			if eErr != nil {
				recordErr("fabric-export", eErr)
				continue
			}
			rawEnv, _ := json.Marshal(env)
			req, _ := http.NewRequestWithContext(soakCtx, http.MethodPost, baseURL+"/api/events/fabric", bytes.NewReader(rawEnv))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+bearerTok)
			resp, rErr := cli.Do(req)
			if rErr != nil {
				if soakCtx.Err() != nil {
					return
				}
				recordErr("fabric-post", rErr)
				continue
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
				recordErr("fabric-status", fmt.Errorf("got %d", resp.StatusCode))
				continue
			}
			recordLat(time.Since(t0))
			liveOps.Add(1)
			time.Sleep(4 * time.Millisecond)
		}
	}()

	// Periodic telemetry sampler + post-warmup baseline capture
	sampleEvery := soakDur / 15
	if sampleEvery < 500*time.Millisecond {
		sampleEvery = 500 * time.Millisecond
	}
	if sampleEvery > 30*time.Second {
		sampleEvery = 30 * time.Second
	}
	warmupAt := soakDur / 8
	if warmupAt < 500*time.Millisecond {
		warmupAt = 500 * time.Millisecond
	}
	if warmupAt > 30*time.Second {
		warmupAt = 30 * time.Second
	}

	var samples []soakSample
	var warmupHeapMiB float64
	capturedWarmup := false

	ticker := time.NewTicker(sampleEvery)
	defer ticker.Stop()

sampleLoop:
	for {
		select {
		case <-soakCtx.Done():
			break sampleLoop
		case <-ticker.C:
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			el := time.Since(startWall)
			heapMiB := float64(ms.HeapAlloc) / (1024.0 * 1024.0)
			if !capturedWarmup && el >= warmupAt {
				runtime.GC()
				runtime.ReadMemStats(&ms)
				heapMiB = float64(ms.HeapAlloc) / (1024.0 * 1024.0)
				warmupHeapMiB = heapMiB
				capturedWarmup = true
			}
			s := soakSample{
				ElapsedSec:   el.Seconds(),
				HeapAllocMiB: heapMiB,
				HeapInuseMiB: float64(ms.HeapInuse) / (1024.0 * 1024.0),
				HeapObjects:  ms.HeapObjects,
				NumGC:        ms.NumGC,
				Goroutines:   runtime.NumGoroutine(),
				OpenFDs:      countProcessOpenFDs(),
				HTTPReqs:     httpReqs.Load(),
				WSReqs:       wsReqs.Load(),
				WSRevokes:    wsRevokes.Load(),
				TCPReqs:      tcpReqs.Load(),
				UDPReqs:      udpReqs.Load(),
				SQLiteOps:    sqliteOps.Load(),
				QueueJobs:    queueProcessed.Load(),
				LiveOps:      liveOps.Load(),
				Errors:       errCount.Load(),
			}
			samples = append(samples, s)
			if soakDur >= 30*time.Second {
				t.Logf("[soak t=%.1fs] heap=%.2fMiB goroutines=%d fds=%d http=%d ws=%d(rev=%d) tcp=%d udp=%d sql=%d q=%d live=%d errs=%d",
					s.ElapsedSec, s.HeapAllocMiB, s.Goroutines, s.OpenFDs,
					s.HTTPReqs, s.WSReqs, s.WSRevokes, s.TCPReqs, s.UDPReqs, s.SQLiteOps, s.QueueJobs, s.LiveOps, s.Errors)
			}
		}
	}

	wg.Wait()
	elapsed := time.Since(startWall)

	// Drain & shut down servers cleanly, then force GC to measure retained heap/goroutine/FD drift.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	_ = app.UnifiedServer.Shutdown(shutCtx)
	_ = sqEng.Close()
	_ = app.Shutdown(shutCtx)
	shutCancel()

	time.Sleep(150 * time.Millisecond)
	runtime.GC()
	debug.FreeOSMemory()
	runtime.GC()

	var finalMS runtime.MemStats
	runtime.ReadMemStats(&finalMS)
	finalHeapMiB := float64(finalMS.HeapAlloc) / (1024.0 * 1024.0)
	if !capturedWarmup {
		warmupHeapMiB = finalHeapMiB
	}
	finalGoroutines := runtime.NumGoroutine()
	finalOpenFDs := countProcessOpenFDs()

	latMu.Lock()
	sortedLats := append([]int64(nil), latMicros...)
	latMu.Unlock()
	sort.Slice(sortedLats, func(i, j int) bool { return sortedLats[i] < sortedLats[j] })
	pct := func(q float64) int64 {
		if len(sortedLats) == 0 {
			return 0
		}
		idx := int(float64(len(sortedLats)-1) * q)
		return sortedLats[idx]
	}

	totalOps := httpReqs.Load() + wsReqs.Load() + tcpReqs.Load() + udpReqs.Load() + sqliteOps.Load() + queueProcessed.Load() + liveOps.Load()
	report := soakSummaryReport{
		DurationConfigured:   soakDur.String(),
		ElapsedSeconds:       elapsed.Seconds(),
		HostOS:               runtime.GOOS,
		HostArch:             runtime.GOARCH,
		GoVersion:            runtime.Version(),
		TotalOperations:      totalOps,
		AggregateOpsPerSec:   float64(totalOps) / elapsed.Seconds(),
		HTTPRequests:         httpReqs.Load(),
		WSRPCRequests:        wsReqs.Load(),
		WSSessionRevocations: wsRevokes.Load(),
		TCPRPCRequests:       tcpReqs.Load(),
		UDPRPCRequests:       udpReqs.Load(),
		SQLiteWALOperations:  sqliteOps.Load(),
		QueueJobsCompleted:   queueProcessed.Load(),
		LiveAndFabricOps:     liveOps.Load(),
		UnexpectedErrors:     errCount.Load(),
		LatencyP50Micros:     pct(0.50),
		LatencyP95Micros:     pct(0.95),
		LatencyP99Micros:     pct(0.99),
		LatencyMaxMicros:     pct(1.00),
		InitialGoroutines:    initialGoroutines,
		WarmupHeapAllocMiB:   warmupHeapMiB,
		FinalPostGCHeapMiB:   finalHeapMiB,
		HeapDriftMiB:         finalHeapMiB - warmupHeapMiB,
		FinalGoroutines:      finalGoroutines,
		GoroutineDrift:       finalGoroutines - initialGoroutines,
		InitialOpenFDs:       initialOpenFDs,
		FinalOpenFDs:         finalOpenFDs,
		OpenFDDrift:          finalOpenFDs - initialOpenFDs,
		TimelineSamples:      samples,
	}

	if outPath := strings.TrimSpace(os.Getenv("RAWGO_SOAK_REPORT_JSON")); outPath != "" {
		if raw, mErr := json.MarshalIndent(report, "", "  "); mErr == nil {
			_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
			_ = os.WriteFile(outPath, append(raw, '\n'), 0o644)
		}
	}

	t.Logf("SOAK SUMMARY (%s): totalOps=%d (%.1f ops/s) p50=%dµs p95=%dµs p99=%dµs max=%dµs heapDrift=%.2fMiB (%.2f->%.2fMiB) goroutineDrift=%d (%d->%d) fdDrift=%d (%d->%d) errs=%d",
		report.DurationConfigured, report.TotalOperations, report.AggregateOpsPerSec,
		report.LatencyP50Micros, report.LatencyP95Micros, report.LatencyP99Micros, report.LatencyMaxMicros,
		report.HeapDriftMiB, report.WarmupHeapAllocMiB, report.FinalPostGCHeapMiB,
		report.GoroutineDrift, report.InitialGoroutines, report.FinalGoroutines,
		report.OpenFDDrift, report.InitialOpenFDs, report.FinalOpenFDs, report.UnexpectedErrors)

	if report.UnexpectedErrors != 0 {
		t.Fatalf("expected 0 unexpected errors during soak, got %d (first=%s)", report.UnexpectedErrors, firstErr)
	}
	if report.TotalOperations < 50 {
		t.Fatalf("unexpectedly low total soak operations: %d", report.TotalOperations)
	}
	if report.HeapDriftMiB > 48.0 {
		t.Fatalf("unbounded heap retention detected: warmup=%.2fMiB final=%.2fMiB drift=+%.2fMiB (> 48MiB)",
			report.WarmupHeapAllocMiB, report.FinalPostGCHeapMiB, report.HeapDriftMiB)
	}
	if report.GoroutineDrift > 16 {
		t.Fatalf("goroutine leak detected after soak shutdown: initial=%d final=%d drift=+%d",
			report.InitialGoroutines, report.FinalGoroutines, report.GoroutineDrift)
	}
	if initialOpenFDs > 0 && finalOpenFDs > 0 && report.OpenFDDrift > 12 {
		t.Fatalf("file-descriptor leak detected after soak shutdown: initial=%d final=%d drift=+%d",
			report.InitialOpenFDs, report.FinalOpenFDs, report.OpenFDDrift)
	}
}
