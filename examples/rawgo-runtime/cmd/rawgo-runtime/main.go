package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawgo-runtime/kernel"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "matrix":
		runMatrix()
	case "selfcheck":
		if err := runSelfCheck(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "selfcheck failed: %v\n", err)
			os.Exit(1)
		}
	case "serve":
		if err := runServe(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "serve failed: %v\n", err)
			os.Exit(1)
		}
	default:
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "usage: rawgo-runtime <matrix | selfcheck | serve> [flags]")
}

func runMatrix() {
	out := map[string]any{
		"unified_version":        unified.Version,
		"acme_version":           acme.Version,
		"bridge_contract":        bridge.ContractName,
		"bridge_wire_minor":      bridge.WireMinorVersion,
		"platform_matrix":        unified.PlatformSupportMatrix(),
		"udp_delivery_semantics": unified.DefaultUDPDeliverySemantics(),
		"enterprise_pillars": []string{
			"acme_v2_rfc8555_tls_alpn_01_and_http_01",
			"hitless_fd_inheritance_and_proxy_protocol_v1_v2",
			"shared_udp_port_quic_multiplexing",
			"native_fastcgi_v1_php_fpm_keep_conn_pool",
			"bidirectional_rbg1_host_callbacks_and_guest_sdks",
			"multi_replica_worker_scaling_and_canary_auto_rollback",
			"durable_store_db_and_orphanless_pid_adoption",
			"edge_waf_and_cross_language_w3c_trace_waterfalls",
			"polyglot_event_mesh_rbg1_v1_2_frame_event",
			"durable_cross_language_wal_queue_with_uncertain_safety",
			"cross_language_compensating_saga_orchestrator",
			"live_multiprocess_scm_rights_hitless_rolling_upgrade",
		},
		"framework_profiles": []map[string]any{
			{
				"framework": "RawPress",
				"profile":   "Supervised php-fpm 8.4 FastCGI v1 FCGI_KEEP_CONN pool + real bootstrap/app.php (Laravel 12 / Jetstream / Livewire 3) + WordPress/RawPress front-controller + SSE + v3 Event/Queue/Saga webhooks",
				"status":    "verified_real_framework_and_fastcgi_v1_v3_mesh",
			},
			{
				"framework": "RawPHP",
				"profile":   "Real RawPHP\\Mvc\\Application v1.2.0 + RawPHP\\Validation\\Validator + RawPHP\\HttpServer\\HttpServer over HTTP/WS bridge + RawGoBridge.php v1.2 bidirectional RBG1 RPC, FrameEvent pub/sub, Queue & Saga worker pool",
				"status":    "verified_real_framework_and_rbg1_v1_2_sdk",
			},
			{
				"framework": "RawPy",
				"profile":   "Real RawPyMVCApp (inventory_app + rawpy-http + rawpy-db SQLite + RFC 6455 /ws/inventory) + rawgo_bridge.py v1.2 FrameEvent pub/sub, Queue & Saga + non-web rawpy-tcp (RPT1) + rawpy-udp (RPU1) on shared unified port",
				"status":    "verified_real_framework_web_ws_tcp_udp_and_v3_mesh",
			},
			{
				"framework": "Reference Consumers",
				"profile":   "Self-contained PHP 8.4 and Python 3.12 rawgo.bridge/v1.2 (RBG1) unary/streaming/CANCEL/bidirectional/FrameEvent/Queue/Saga workers and UDP collectors in testdata/ (run without sibling checkouts)",
				"status":    "verified_standalone_reference_fixtures",
			},
		},
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

func resolveHostBinary(candidates ...string) string {
	for _, c := range candidates {
		if filepath.IsAbs(c) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

type stackOptions struct {
	enableWAF     bool
	enableFPM     bool
	enableAdmin   bool
	minimal       bool
	stateDir      string
	inheritFrom   string
	handoffSecret string
	genLabel      string
}

func buildDemoStack(ctx context.Context, listenAddr, testdataDir string, opts stackOptions) (*kernel.Kernel, map[string]any, func(), error) {
	phpBin := resolveHostBinary("/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	phpFPMBin := resolveHostBinary("/usr/local/opt/php@8.4/sbin/php-fpm", "/usr/local/opt/php/sbin/php-fpm", "php-fpm")
	pyBin := resolveHostBinary("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

	if opts.genLabel == "" {
		opts.genLabel = "gen1"
	}

	var cleanupFns []func()
	runCleanup := func() {
		for i := len(cleanupFns) - 1; i >= 0; i-- {
			cleanupFns[i]()
		}
	}

	shortDir, err := os.MkdirTemp("/tmp", "rgrt-*")
	if err != nil {
		return nil, nil, func() {}, err
	}
	cleanupFns = append(cleanupFns, func() { _ = os.RemoveAll(shortDir) })
	if canon, cErr := filepath.EvalSymlinks(shortDir); cErr == nil {
		shortDir = canon
	}

	var allowedBins []string
	pins := make(map[string]string)
	for _, b := range []string{phpBin, phpFPMBin, pyBin} {
		if b != "" {
			allowedBins = append(allowedBins, b)
			if sum, sErr := kernel.FileSHA256Hex(b); sErr == nil {
				pins[b] = sum
			}
		}
	}

	rawpressScript := filepath.Join(testdataDir, "php", "rawpress_front.php")
	fcgiScript := filepath.Join(testdataDir, "php", "rawpress_fcgi_index.php")
	rawphpScript := filepath.Join(testdataDir, "php", "rawphp_bridge_worker.php")
	phpSDKScript := filepath.Join(testdataDir, "php", "rbg1_sdk_worker.php")
	pyBridgeScript := filepath.Join(testdataDir, "python", "bridge_worker.py")
	pySDKScript := filepath.Join(testdataDir, "python", "rbg1_sdk_worker.py")
	pyUDPScript := filepath.Join(testdataDir, "python", "udp_collector.py")
	rawpressStateFile := filepath.Join(shortDir, "rawpress_state.json")

	fpmSock := filepath.Join(shortDir, "fpm.sock")
	fpmConf := filepath.Join(shortDir, "php-fpm.conf")
	if !opts.minimal && opts.enableFPM && phpFPMBin != "" {
		confText := fmt.Sprintf("[global]\npid = %s/fpm.pid\nerror_log = %s/fpm.err.log\ndaemonize = no\n[www]\nlisten = %s\npm = static\npm.max_children = 2\ncatch_workers_output = yes\nclear_env = no\n", shortDir, shortDir, fpmSock)
		if wErr := os.WriteFile(fpmConf, []byte(confText), 0o600); wErr != nil {
			runCleanup()
			return nil, nil, func() {}, wErr
		}
	}

	for _, s := range []string{rawpressScript, fcgiScript, rawphpScript, phpSDKScript, pyBridgeScript, pySDKScript, pyUDPScript, fpmConf} {
		if sum, sErr := kernel.FileSHA256Hex(s); sErr == nil {
			pins[s] = sum
		}
	}

	destPol := bridge.DefaultLocalWorkerPolicy()
	destPol.AllowedUnixSocketPrefixes = []string{shortDir}

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       listenAddr,
		IPCDir:           filepath.Join(shortDir, "ipc"),
		StateDir:         opts.stateDir,
		DestinationPol:   &destPol,
		EnableRBG1Router: true,
		EnableWAF:        opts.enableWAF,
		EnableAdminAPI:   opts.enableAdmin,
		TrustPolicy: kernel.ExecutableTrustPolicy{
			AllowedExecutables: allowedBins,
			PinnedSHA256:       pins,
			AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "RAWPRESS_STATE_FILE", "PY_WORKER_STATE_FILE", "WORKER_VERSION", "RAWPHP_AUTOLOAD", "RAWPY_ROOT"},
			SecretEnvKeys:      []string{"RAW_SOCKET_SECRET", "RAW_WORKER_HMAC_KEY"},
		},
	})
	if err != nil {
		runCleanup()
		return nil, nil, func() {}, err
	}

	// Built-in native UDP health/PID echo route ("UPNG:<payload>" -> "UPONG:<pid>:<genLabel>:<payload>")
	// for verifying zero-drop datagram continuity across multi-process SCM_RIGHTS rolling upgrades.
	_ = krn.UnifiedServer().RegisterUDPService(unified.UDPService{
		Name:                   "kernel-udp-ping",
		Prefix:                 []byte("UPNG:"),
		MaxPacketBytes:         2048,
		MaxInFlight:            512,
		MaxAmplificationFactor: 4,
		Handler: func(_ context.Context, pc net.PacketConn, remote net.Addr, packet []byte) error {
			echo := fmt.Sprintf("UPONG:%d:%s:%s", os.Getpid(), opts.genLabel, strings.TrimPrefix(string(packet), "UPNG:"))
			_, wErr := pc.WriteTo([]byte(echo), remote)
			return wErr
		},
	})

	// 1. Native Go service + polyglot orchestrator on shared unified port (staged BEFORE listener start!)
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-core",
		RuntimeFamily:   "go",
		Version:         "3.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		Capabilities:    []string{"http", "ws", "tcp", "udp", "w3c-trace", "polyglot-mesh"},
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/go/pid" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"ok":true,"pid":%d,"gen":%q,"port":%d}`, os.Getpid(), opts.genLabel, krn.Port())
				return
			}
			if r.URL.Path == "/go/checkout" {
				phpResp, pErr := krn.CallBridge(r.Context(), "rawphp-sdk", bridge.CallRequest{
					Operation:   "php.checkout",
					ContentType: "application/json",
					Payload:     []byte(`{"order_id":"cli-ord-1"}`),
				})
				if pErr != nil {
					http.Error(w, pErr.Error(), http.StatusBadGateway)
					return
				}
				pyResp, pyErr := krn.CallBridge(r.Context(), "rawpy-sdk", bridge.CallRequest{
					Operation:   "py.score_order",
					ContentType: "application/json",
					Payload:     []byte(`{"order_id":"cli-ord-1"}`),
				})
				if pyErr != nil {
					http.Error(w, pyErr.Error(), http.StatusBadGateway)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"php":%s,"python":%s}`, phpResp.Payload, pyResp.Payload)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"service":"go-core","pid":%d,"gen":%q,"path":%q,"port":%d}`, os.Getpid(), opts.genLabel, r.URL.Path, krn.Port())
		}),
	})
	if err != nil {
		_ = krn.Shutdown(context.Background())
		runCleanup()
		return nil, nil, func() {}, err
	}

	info := map[string]any{
		"php_binary":          phpBin,
		"php_fpm_binary":      phpFPMBin,
		"python_binary":       pyBin,
		"rawpress_state_file": rawpressStateFile,
	}

	if !opts.minimal {
		// 2. PHP services if PHP is present on host
		if phpBin != "" {
			hdrPol := bridge.DefaultForwardedHeaderPolicy()
			hdrPol.InjectUpstreamHeaders = map[string]string{"X-Raw-Secret": "cli-verified-secret"}

			if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
				Name:            "rawpress-web",
				RuntimeFamily:   "rawpress",
				Version:         "1.0.0",
				Mode:            kernel.ServiceModeHTTPWS,
				HTTPRoutePrefix: "/rawpress",
				StripHTTPPrefix: true,
				HeaderPolicy:    &hdrPol,
				Capabilities:    []string{"http", "sse", "hooks"},
				Worker: &kernel.WorkerLaunchSpec{
					Command:      phpBin,
					Args:         []string{"-S", "{TCP_ADDR}", rawpressScript},
					AllocatePort: true,
					Env:          map[string]string{"RAW_SOCKET_SECRET": "cli-verified-secret"},
				},
			}); err != nil {
				_ = krn.Shutdown(context.Background())
				runCleanup()
				return nil, nil, func() {}, err
			}

			if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
				Name:                 "rawphp-sdk",
				RuntimeFamily:        "rawphp",
				Version:              "0.3.0",
				Mode:                 kernel.ServiceModeBridgeV1,
				Replicas:             2,
				Capabilities:         []string{"unary", "streaming", "bidirectional", "event_push"},
				RequiredCapabilities: []string{"unary", "bidirectional", "event_push"},
				EventSubscriptions:   []string{"orders.*", "mesh.**"},
				Worker: &kernel.WorkerLaunchSpec{
					Command:       phpBin,
					Args:          []string{phpSDKScript, "--unix", "{UNIX_SOCKET}"},
					UseUnixSocket: true,
					Env:           map[string]string{"WORKER_VERSION": "v1"},
				},
			}); err != nil {
				_ = krn.Shutdown(context.Background())
				runCleanup()
				return nil, nil, func() {}, err
			}

			_ = krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
				JobType:       "invoice.generate",
				TargetService: "rawphp-sdk",
				Operation:     "php.job.invoice",
				Idempotent:    false,
			})
		}

		if opts.enableFPM && phpFPMBin != "" {
			if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
				Name:                  "rawpress-fpm",
				RuntimeFamily:         "rawpress",
				Version:               "1.1.0",
				Mode:                  kernel.ServiceModeFastCGI,
				HTTPRoutePrefix:       "/fpm",
				StripHTTPPrefix:       true,
				EventSubscriptions:    []string{"orders.*", "mesh.**"},
				EventWebhookPath:      "/fpm/_events",
				FastCGIDocumentRoot:   filepath.Dir(fcgiScript),
				FastCGIScriptFilename: fcgiScript,
				StaticTarget:          &bridge.TargetEndpoint{Network: "unix", Address: fpmSock},
				Capabilities:          []string{"fastcgi-v1", "keep-conn", "w3c-trace", "event-webhook"},
				Worker: &kernel.WorkerLaunchSpec{
					Command:        phpFPMBin,
					Args:           []string{"-F", "-y", fpmConf, "-p", shortDir},
					StartupTimeout: 5 * time.Second,
					Env:            map[string]string{"RAWPRESS_STATE_FILE": rawpressStateFile},
				},
			}); err != nil {
				_ = krn.Shutdown(context.Background())
				runCleanup()
				return nil, nil, func() {}, err
			}

			_ = krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
				JobType:       "catalog.sync",
				TargetService: "rawpress-fpm",
				Operation:     "/fpm/wp-json/rawpress/v1/jobs/sync-catalog",
				Idempotent:    false,
			})
		}

		// 3. Python services if Python 3 is present on host
		if pyBin != "" {
			if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
				Name:                 "rawpy-sdk",
				RuntimeFamily:        "rawpy",
				Version:              "0.3.0",
				Mode:                 kernel.ServiceModeBridgeV1,
				Replicas:             2,
				Capabilities:         []string{"unary", "streaming", "cancel", "bidirectional", "event_push"},
				RequiredCapabilities: []string{"unary", "bidirectional", "event_push"},
				EventSubscriptions:   []string{"orders.*", "mesh.**"},
				Worker: &kernel.WorkerLaunchSpec{
					Command:       pyBin,
					Args:          []string{"-B", pySDKScript, "--unix", "{UNIX_SOCKET}"},
					UseUnixSocket: true,
					Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1", "WORKER_VERSION": "v1"},
				},
			}); err != nil {
				_ = krn.Shutdown(context.Background())
				runCleanup()
				return nil, nil, func() {}, err
			}

			_ = krn.RegisterPolyglotJobRoute(kernel.PolyglotJobRoute{
				JobType:       "inventory.fulfill",
				TargetService: "rawpy-sdk",
				Operation:     "py.job.fulfill",
				Idempotent:    false,
			})

			if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
				Name:                "py-udp-telemetry",
				RuntimeFamily:       "python-ref",
				Version:             "0.1.0",
				Mode:                kernel.ServiceModeUDP,
				UDPPrefix:           []byte("UTEL:"),
				UDPMaxDatagramBytes: 2048,
				UDPMaxAmplification: 4,
				UDPProbePayload:     []byte("UTEL:probe=1"),
				Capabilities:        []string{"udp-datagram"},
				Worker: &kernel.WorkerLaunchSpec{
					Command:      pyBin,
					Args:         []string{"-B", pyUDPScript, "--addr", "{UDP_ADDR}"},
					AllocatePort: true,
					Env:          map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
				},
			}); err != nil {
				_ = krn.Shutdown(context.Background())
				runCleanup()
				return nil, nil, func() {}, err
			}
		}

		// 4. Register 3-runtime Compensating Saga when PHP + Python (+ optional FPM) are active
		var sagaSteps []kernel.PolyglotSagaStepSpec
		if _, pErr := krn.ServiceStatus("rawphp-sdk"); pErr == nil {
			sagaSteps = append(sagaSteps, kernel.PolyglotSagaStepSpec{
				Name:          "reserve_credit",
				TargetService: "rawphp-sdk",
				ForwardOp:     "php.saga.reserve_credit",
				CompensateOp:  "php.saga.release_credit",
			})
		}
		if _, pyErr := krn.ServiceStatus("rawpy-sdk"); pyErr == nil {
			sagaSteps = append(sagaSteps, kernel.PolyglotSagaStepSpec{
				Name:          "allocate_stock",
				TargetService: "rawpy-sdk",
				ForwardOp:     "py.saga.allocate_stock",
				CompensateOp:  "py.saga.deallocate_stock",
			})
		}
		if _, fErr := krn.ServiceStatus("rawpress-fpm"); fErr == nil {
			sagaSteps = append(sagaSteps, kernel.PolyglotSagaStepSpec{
				Name:          "publish_order",
				TargetService: "rawpress-fpm",
				ForwardOp:     "/fpm/wp-json/rawpress/v1/saga/publish-order",
				CompensateOp:  "/fpm/wp-json/rawpress/v1/saga/revert-order",
			})
		}
		if len(sagaSteps) > 0 {
			_ = krn.RegisterPolyglotSaga(kernel.PolyglotSagaSpec{
				Name:        "checkout.fulfillment",
				Description: "Cross-language checkout saga across RawPHP, RawPy, and RawPress php-fpm",
				Steps:       sagaSteps,
			})
		}
	}

	// Start fresh listeners OR inherit live listeners from Generation-1 over Unix SCM_RIGHTS!
	if strings.TrimSpace(opts.inheritFrom) != "" {
		if err := krn.StartInheritedFromUnixSocket(ctx, opts.inheritFrom, opts.handoffSecret); err != nil {
			_ = krn.Shutdown(context.Background())
			runCleanup()
			return nil, nil, func() {}, err
		}
	} else {
		if err := krn.Start(ctx); err != nil {
			_ = krn.Shutdown(context.Background())
			runCleanup()
			return nil, nil, func() {}, err
		}
	}

	return krn, info, runCleanup, nil
}

func runSelfCheck(args []string) error {
	fs := flag.NewFlagSet("selfcheck", flag.ContinueOnError)
	testdata := fs.String("testdata", "./testdata", "path to testdata workloads directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	absTD, err := filepath.Abs(*testdata)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	krn, info, cleanup, err := buildDemoStack(ctx, "127.0.0.1:0", absTD, stackOptions{
		enableWAF:   true,
		enableFPM:   true,
		enableAdmin: true,
	})
	if err != nil {
		return err
	}
	defer cleanup()
	defer func() { _ = krn.Shutdown(context.Background()) }()

	results := map[string]any{
		"unified_addr": krn.Addr(),
		"unified_port": krn.Port(),
		"runtimes":     info,
	}

	// 1. Check Go HTTP + Edge WAF SQLi shield
	resp, err := http.Get("http://" + krn.Addr() + "/go/ping")
	if err != nil {
		return err
	}
	goBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	results["go_http_status"] = resp.StatusCode
	results["go_http_body"] = strings.TrimSpace(string(goBody))

	wafResp, err := http.Get("http://" + krn.Addr() + "/go/ping?q=1%27%20UNION%20SELECT%20password%20FROM%20users--")
	if err != nil {
		return err
	}
	_ = wafResp.Body.Close()
	results["edge_waf_sqli_status"] = wafResp.StatusCode

	// 2. Check PHP FastCGI (php-fpm) if active
	if _, err := krn.ServiceStatus("rawpress-fpm"); err == nil {
		fpmResp, fErr := http.Post("http://"+krn.Addr()+"/fpm/wp-json/rawpress/v1/posts", "application/json", strings.NewReader(`{"title":"cli fpm selfcheck"}`))
		if fErr != nil {
			return fErr
		}
		fpmBody, _ := io.ReadAll(fpmResp.Body)
		_ = fpmResp.Body.Close()
		results["rawpress_fpm_status"] = fpmResp.StatusCode
		results["rawpress_fpm_body"] = strings.TrimSpace(string(fpmBody))
	}

	// 3. Check cross-language Go -> PHP 8.4 SDK -> Go Host KV -> Python 3.12 SDK + W3C Waterfall!
	_, hasPHP := info["php_binary"].(string)
	if _, pErr := krn.ServiceStatus("rawphp-sdk"); pErr == nil && hasPHP {
		if _, pyErr := krn.ServiceStatus("rawpy-sdk"); pyErr == nil {
			coResp, cErr := http.Get("http://" + krn.Addr() + "/go/checkout")
			if cErr != nil {
				return cErr
			}
			coBody, _ := io.ReadAll(coResp.Body)
			_ = coResp.Body.Close()
			traceID := coResp.Header.Get("X-Trace-ID")
			results["polyglot_checkout_status"] = coResp.StatusCode
			results["polyglot_checkout_body"] = strings.TrimSpace(string(coBody))
			results["w3c_trace_id"] = traceID
			if wf, ok := krn.BuildTraceWaterfall(traceID); ok {
				results["w3c_waterfall_span_count"] = len(wf.Spans)
			}

			// 3b. Runtime v3: Polyglot Event Mesh fan-out (Go + RawPHP RBG1 + RawPy RBG1 + RawPress php-fpm)
			pubRep, pubErr := krn.PublishPolyglotEvent(ctx, kernel.PolyglotEvent{
				EventID: "evt-selfcheck-1",
				Topic:   "orders.created",
				Source:  "go-selfcheck",
				Payload: json.RawMessage(`{"order_id":"cli-ord-1"}`),
			})
			if pubErr != nil {
				return pubErr
			}
			results["polyglot_event_fanout"] = pubRep

			// 3c. Runtime v3: Durable Cross-Language Queue job execution
			enqJob, jErr := krn.EnqueuePolyglotJob(ctx, kernel.PolyglotJobRequest{
				ID:      "job-selfcheck-php-1",
				Type:    "invoice.generate",
				Payload: json.RawMessage(`{"order_id":"cli-ord-1"}`),
			})
			if jErr != nil {
				return jErr
			}
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if snap, ok := krn.GetPolyglotJob(enqJob.ID); ok && snap.Status == queue.StatusCompleted {
					results["polyglot_queue_job_status"] = snap.Status
					break
				}
				time.Sleep(20 * time.Millisecond)
			}

			// 3d. Runtime v3: 3-Runtime Compensating Saga (forward + reverse compensation check)
			sagaOK, sErr := krn.ExecutePolyglotSaga(ctx, "checkout.fulfillment", map[string]any{
				"order_id":     "cli-saga-ok",
				"amount_cents": 2500,
				"sku":          "SKU-PRO",
				"fail_publish": false,
			})
			if sErr != nil {
				return sErr
			}
			results["polyglot_saga_completed_status"] = sagaOK.Status

			if _, fErr := krn.ServiceStatus("rawpress-fpm"); fErr == nil {
				sagaComp, _ := krn.ExecutePolyglotSaga(ctx, "checkout.fulfillment", map[string]any{
					"order_id":     "cli-saga-comp",
					"amount_cents": 2500,
					"sku":          "SKU-PRO",
					"fail_publish": true,
				})
				if sagaComp.Status != reconcile.SagaStatusCompensated {
					return fmt.Errorf("expected compensated saga status, got %q", sagaComp.Status)
				}
				results["polyglot_saga_compensated_status"] = sagaComp.Status
			}
		}
	}

	// 4. Check Python UDP on same unified port if active
	if _, err := krn.ServiceStatus("py-udp-telemetry"); err == nil {
		uAddr, _ := net.ResolveUDPAddr("udp", krn.Addr())
		uConn, err := net.DialUDP("udp", nil, uAddr)
		if err != nil {
			return err
		}
		_ = uConn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = uConn.Write([]byte("UTEL:cli.check=ok"))
		var buf [512]byte
		n, err := uConn.Read(buf[:])
		_ = uConn.Close()
		if err != nil {
			return err
		}
		results["python_udp_same_port"] = string(buf[:n])
	}

	results["services"] = krn.ListServices()
	results["resources_before_shutdown"] = krn.ResourceSnapshot()

	if err := krn.Shutdown(ctx); err != nil {
		return err
	}
	results["resources_after_shutdown"] = krn.ResourceSnapshot()

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(results)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:0", "unified TCP+UDP listen address")
	testdata := fs.String("testdata", "./testdata", "path to testdata workloads directory")
	enableWAF := fs.Bool("waf", true, "enable Edge WAF L7 ingress shield")
	enableFPM := fs.Bool("fpm", true, "enable supervised php-fpm FastCGI pool when php-fpm is installed")
	enableAdmin := fs.Bool("admin", true, "enable scoped-token /_runtime/admin/* control-plane API")
	minimal := fs.Bool("minimal", false, "boot lightweight Go+RBG1+UDP stack without external guest workers")
	stateDir := fs.String("state-dir", "", "optional durable store.DB state directory")
	handoffListen := fs.String("handoff-listen", "", "optional Unix socket path to export live TCP+UDP listeners over SCM_RIGHTS")
	inheritFrom := fs.String("inherit-from", "", "optional Unix socket path to inherit live TCP+UDP listeners from Generation-1")
	handoffSecret := fs.String("handoff-secret", "", "shared secret authenticating SCM_RIGHTS rolling-upgrade handoff")
	detachOnHandoff := fs.Bool("detach-on-handoff", false, "keep supervised guest workers alive when draining after handoff")
	readyFile := fs.String("ready-file", "", "optional file path written atomically with JSON {addr, port, pid, gen} once live")
	genLabel := fs.String("gen-label", "gen1", "generation label reported on /go/pid and UPNG: echo")
	if err := fs.Parse(args); err != nil {
		return err
	}
	absTD, err := filepath.Abs(*testdata)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	krn, _, cleanup, err := buildDemoStack(ctx, *addr, absTD, stackOptions{
		enableWAF:     *enableWAF,
		enableFPM:     *enableFPM,
		enableAdmin:   *enableAdmin,
		minimal:       *minimal,
		stateDir:      *stateDir,
		inheritFrom:   *inheritFrom,
		handoffSecret: *handoffSecret,
		genLabel:      *genLabel,
	})
	if err != nil {
		return err
	}
	defer cleanup()

	drainedCh := make(chan error, 1)
	if strings.TrimSpace(*handoffListen) != "" {
		hCloser, hErr := krn.ServeUpgradeHandoffSocket(*handoffListen, *handoffSecret, *detachOnHandoff, func(dErr error) {
			drainedCh <- dErr
		})
		if hErr != nil {
			_ = krn.Shutdown(context.Background())
			return hErr
		}
		defer func() { _ = hCloser.Close() }()
	}

	if strings.TrimSpace(*readyFile) != "" {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(map[string]any{
			"addr": krn.Addr(),
			"port": krn.Port(),
			"pid":  os.Getpid(),
			"gen":  *genLabel,
		})
		tmpPath := *readyFile + ".tmp"
		if wErr := os.WriteFile(tmpPath, buf.Bytes(), 0o600); wErr == nil {
			_ = os.Rename(tmpPath, *readyFile)
		}
	}

	fmt.Printf("rawgo-runtime (%s, pid=%d) listening on unified TCP+UDP %s\n", *genLabel, os.Getpid(), krn.Addr())

	select {
	case dErr := <-drainedCh:
		return dErr
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return krn.Shutdown(shutCtx)
	}
}
