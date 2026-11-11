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
		"bridge_contract":        bridge.ContractName,
		"platform_matrix":        unified.PlatformSupportMatrix(),
		"udp_delivery_semantics": unified.DefaultUDPDeliverySemantics(),
		"framework_profiles": []map[string]any{
			{
				"profile": "RawPress (WordPress/RawPress front-controller + X-Raw-Secret status + SSE)",
				"status":  "verified_via_bridge_http_ws_and_rawpress_forge",
			},
			{
				"profile": "RawPHP (native PHP 8.4+ stream-socket rawgo.bridge/v1 worker)",
				"status":  "verified_via_rawgo_bridge_v1_reference_worker",
			},
			{
				"profile": "RawPy / Python 3.12+ non-web compute, streaming, wire CANCEL & UDP telemetry",
				"status":  "verified_via_rawgo_bridge_v1_and_udp_reference_workers",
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

func buildDemoStack(ctx context.Context, listenAddr, testdataDir string) (*kernel.Kernel, map[string]any, error) {
	phpBin := resolveHostBinary("/usr/local/opt/php@8.4/bin/php", "/usr/local/opt/php/bin/php", "php")
	pyBin := resolveHostBinary("/Library/Frameworks/Python.framework/Versions/3.12/bin/python3", "python3")

	var allowedBins []string
	pins := make(map[string]string)
	for _, b := range []string{phpBin, pyBin} {
		if b != "" {
			allowedBins = append(allowedBins, b)
			if sum, err := kernel.FileSHA256Hex(b); err == nil {
				pins[b] = sum
			}
		}
	}

	rawpressScript := filepath.Join(testdataDir, "php", "rawpress_front.php")
	rawphpScript := filepath.Join(testdataDir, "php", "rawphp_bridge_worker.php")
	pyBridgeScript := filepath.Join(testdataDir, "python", "bridge_worker.py")
	pyUDPScript := filepath.Join(testdataDir, "python", "udp_collector.py")
	for _, s := range []string{rawpressScript, rawphpScript, pyBridgeScript, pyUDPScript} {
		if sum, err := kernel.FileSHA256Hex(s); err == nil {
			pins[s] = sum
		}
	}

	krn, err := kernel.New(kernel.KernelConfig{
		ListenAddr:       listenAddr,
		EnableRBG1Router: true,
		TrustPolicy: kernel.ExecutableTrustPolicy{
			AllowedExecutables: allowedBins,
			PinnedSHA256:       pins,
			AllowedEnvKeys:     []string{"PYTHONDONTWRITEBYTECODE", "RAWPRESS_STATE_FILE", "PY_WORKER_STATE_FILE"},
			SecretEnvKeys:      []string{"RAW_SOCKET_SECRET", "RAW_WORKER_HMAC_KEY"},
		},
	})
	if err != nil {
		return nil, nil, err
	}
	if err := krn.Start(ctx); err != nil {
		_ = krn.Shutdown(context.Background())
		return nil, nil, err
	}

	// 1. Native Go service on shared unified port
	_, err = krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
		Name:            "go-core",
		RuntimeFamily:   "go",
		Version:         "1.0.0",
		Mode:            kernel.ServiceModeNativeGo,
		HTTPRoutePrefix: "/go",
		Capabilities:    []string{"http", "ws", "tcp", "udp"},
		NativeHTTP: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"service":"go-core","path":%q,"port":%d}`, r.URL.Path, krn.Port())
		}),
	})
	if err != nil {
		_ = krn.Shutdown(context.Background())
		return nil, nil, err
	}

	info := map[string]any{
		"php_binary":    phpBin,
		"python_binary": pyBin,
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
			return nil, nil, err
		}

		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:                 "rawphp-worker",
			RuntimeFamily:        "rawphp",
			Version:              "0.1.0",
			Mode:                 kernel.ServiceModeBridgeV1,
			Capabilities:         []string{"unary", "streaming"},
			RequiredCapabilities: []string{"unary", "streaming"},
			Worker: &kernel.WorkerLaunchSpec{
				Command:       phpBin,
				Args:          []string{rawphpScript, "--unix", "{UNIX_SOCKET}"},
				UseUnixSocket: true,
				Env:           map[string]string{"RAW_WORKER_HMAC_KEY": "cli-hmac-secret"},
			},
		}); err != nil {
			_ = krn.Shutdown(context.Background())
			return nil, nil, err
		}
	}

	// 3. Python services if Python 3 is present on host
	if pyBin != "" {
		if _, err := krn.RegisterOrUpdateService(ctx, kernel.ServiceSpec{
			Name:                 "py-compute",
			RuntimeFamily:        "python-ref",
			Version:              "0.1.0",
			Mode:                 kernel.ServiceModeBridgeV1,
			Capabilities:         []string{"unary", "streaming", "cancel"},
			RequiredCapabilities: []string{"unary", "streaming", "cancel"},
			Worker: &kernel.WorkerLaunchSpec{
				Command:       pyBin,
				Args:          []string{"-B", pyBridgeScript, "--unix", "{UNIX_SOCKET}"},
				UseUnixSocket: true,
				Env:           map[string]string{"PYTHONDONTWRITEBYTECODE": "1"},
			},
		}); err != nil {
			_ = krn.Shutdown(context.Background())
			return nil, nil, err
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
			return nil, nil, err
		}
	}

	return krn, info, nil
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

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	krn, info, err := buildDemoStack(ctx, "127.0.0.1:0", absTD)
	if err != nil {
		return err
	}
	defer func() { _ = krn.Shutdown(context.Background()) }()

	results := map[string]any{
		"unified_addr": krn.Addr(),
		"unified_port": krn.Port(),
		"runtimes":     info,
	}

	// Check Go HTTP
	resp, err := http.Get("http://" + krn.Addr() + "/go/ping")
	if err != nil {
		return err
	}
	goBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	results["go_http_status"] = resp.StatusCode
	results["go_http_body"] = strings.TrimSpace(string(goBody))

	// Check PHP HTTP + rawgo.bridge/v1 if active
	if _, err := krn.ServiceStatus("rawpress-web"); err == nil {
		rpResp, err := http.Get("http://" + krn.Addr() + "/rawpress/__rawpress/status")
		if err != nil {
			return err
		}
		rpBody, _ := io.ReadAll(rpResp.Body)
		_ = rpResp.Body.Close()
		results["rawpress_status_code"] = rpResp.StatusCode
		results["rawpress_body"] = strings.TrimSpace(string(rpBody))

		phpCall, err := krn.CallBridge(ctx, "rawphp-worker", bridge.CallRequest{
			Operation:   "php.render_block",
			ContentType: "application/json",
			Payload:     []byte(`{"block":"cli","title":"SelfCheck"}`),
		})
		if err != nil {
			return err
		}
		results["rawphp_bridge_v1"] = string(phpCall.Payload)
	}

	// Check Python rawgo.bridge/v1 + UDP on same unified port if active
	if _, err := krn.ServiceStatus("py-compute"); err == nil {
		pyCall, err := krn.CallBridge(ctx, "py-compute", bridge.CallRequest{
			Operation:   "py.compute_stats",
			ContentType: "application/json",
			Payload:     []byte(`{"values":[10,20,30,40,50]}`),
		})
		if err != nil {
			return err
		}
		results["python_bridge_v1"] = string(pyCall.Payload)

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
	if err := fs.Parse(args); err != nil {
		return err
	}
	absTD, err := filepath.Abs(*testdata)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	krn, _, err := buildDemoStack(ctx, *addr, absTD)
	if err != nil {
		return err
	}
	fmt.Printf("rawgo-runtime listening on unified TCP+UDP %s\n", krn.Addr())
	<-ctx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return krn.Shutdown(shutCtx)
}
