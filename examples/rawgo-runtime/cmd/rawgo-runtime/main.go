package main

import (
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

	"rawgo.local/examples/rawgo-runtime/kernel"
	"rawgo.local/primitives/acme"
	"rawgo.local/primitives/bridge"
	"rawgo.local/primitives/unified"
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
		},
		"framework_profiles": []map[string]any{
			{
				"profile": "RawPress (supervised php-fpm FastCGI v1 pool + WordPress/RawPress front-controller + SSE)",
				"status":  "verified_via_fastcgi_v1_and_bridge_http_ws_and_rawpress_forge",
			},
			{
				"profile": "RawPHP (native PHP 8.4+ RawGoBridge.php SDK bidirectional rawgo.bridge/v1 worker pool)",
				"status":  "verified_via_rawgo_bridge_v1_sdk_and_reference_worker",
			},
			{
				"profile": "RawPy / Python 3.12+ (rawgo_bridge.py SDK bidirectional rawgo.bridge/v1, streaming, CANCEL & UDP)",
				"status":  "verified_via_rawgo_bridge_v1_sdk_and_udp_reference_workers",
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
	enableWAF   bool
	enableFPM   bool
	enableAdmin bool
	stateDir    string
}

func buildDemoStack(ctx context.Context, listenAddr, testdataDir string, opts stackOptions) (*kernel.Kernel, map[string]any, func(), error) {
	phpBin := resolveHostBinary("/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	phpFPMBin := resolveHostBinary("/usr/local/opt/php@8.4/sbin/php-fpm", "/usr/local/opt/php/sbin/php-fpm", "php-fpm")
	pyBin := resolveHostBinary("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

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

	fpmSock := filepath.Join(shortDir, "fpm.sock")
	fpmConf := filepath.Join(shortDir, "php-fpm.conf")
	if opts.enableFPM && phpFPMBin != "" {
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
			AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "RAWPRESS_STATE_FILE", "PY_WORKER_STATE_FILE", "WORKER_VERSION"},
			SecretEnvKeys:      []string{"RAW_SOCKET_SECRET", "RAW_WORKER_HMAC_KEY"},
		},
	})
	if err != nil {
		runCleanup()
		return nil, nil, func() {}, err
	}
	if err := krn.Start(ctx); err != nil {
		_ = krn.Shutdown(context.Background())
		runCleanup()
		return nil, nil, func() {}, err
	}

	// 1. Native Go service + polyglot orchestrator on shared unified port
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-core",
		RuntimeFamily:   "go",
		Version:         "2.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		Capabilities:    []string{"http", "ws", "tcp", "udp", "w3c-trace"},
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			_, _ = fmt.Fprintf(w, `{"service":"go-core","path":%q,"port":%d}`, r.URL.Path, krn.Port())
		}),
	})
	if err != nil {
		_ = krn.Shutdown(context.Background())
		runCleanup()
		return nil, nil, func() {}, err
	}

	info := map[string]any{
		"php_binary":     phpBin,
		"php_fpm_binary": phpFPMBin,
		"python_binary":  pyBin,
	}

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
			Version:              "0.2.0",
			Mode:                 kernel.ServiceModeBridgeV1,
			Replicas:             2,
			Capabilities:         []string{"unary", "streaming", "bidirectional"},
			RequiredCapabilities: []string{"unary", "bidirectional"},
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
	}

	if opts.enableFPM && phpFPMBin != "" {
		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:                  "rawpress-fpm",
			RuntimeFamily:         "rawpress",
			Version:               "1.0.0",
			Mode:                  kernel.ServiceModeFastCGI,
			HTTPRoutePrefix:       "/fpm",
			StripHTTPPrefix:       true,
			FastCGIDocumentRoot:   filepath.Dir(fcgiScript),
			FastCGIScriptFilename: fcgiScript,
			StaticTarget:          &bridge.TargetEndpoint{Network: "unix", Address: fpmSock},
			Capabilities:          []string{"fastcgi-v1", "keep-conn", "w3c-trace"},
			Worker: &kernel.WorkerLaunchSpec{
				Command:        phpFPMBin,
				Args:           []string{"-F", "-y", fpmConf, "-p", shortDir},
				StartupTimeout: 5 * time.Second,
			},
		}); err != nil {
			_ = krn.Shutdown(context.Background())
			runCleanup()
			return nil, nil, func() {}, err
		}
	}

	// 3. Python services if Python 3 is present on host
	if pyBin != "" {
		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:                 "rawpy-sdk",
			RuntimeFamily:        "rawpy",
			Version:              "0.2.0",
			Mode:                 kernel.ServiceModeBridgeV1,
			Replicas:             2,
			Capabilities:         []string{"unary", "streaming", "cancel", "bidirectional"},
			RequiredCapabilities: []string{"unary", "bidirectional"},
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

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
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
	stateDir := fs.String("state-dir", "", "optional durable store.DB state directory")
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
		enableWAF:   *enableWAF,
		enableFPM:   *enableFPM,
		enableAdmin: *enableAdmin,
		stateDir:    *stateDir,
	})
	if err != nil {
		return err
	}
	defer cleanup()
	fmt.Printf("rawgo-runtime listening on unified TCP+UDP %s\n", krn.Addr())
	<-ctx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return krn.Shutdown(shutCtx)
}
