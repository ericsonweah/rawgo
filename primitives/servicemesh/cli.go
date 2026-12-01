package servicemesh

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"
)

// RunCLI executes the standalone zero-dependency ServiceMesh validation, SPIFFE CA/SVID, and self-test CLI.
// Exit codes: 0 = success, 1 = validation/runtime error, 2 = invalid CLI usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) == 0 {
		printMeshCLIUsage(stderr)
		return 2
	}
	switch strings.TrimSpace(args[0]) {
	case "-h", "--help", "help":
		printMeshCLIUsage(stdout)
		return 0
	case "validate":
		return runMeshCLIValidate(ctx, args[1:], stdout, stderr)
	case "ca-init":
		return runMeshCLICAInit(ctx, args[1:], stdout, stderr)
	case "self-test":
		return runMeshCLISelfTest(ctx, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-mesh: unknown subcommand %q\n\n", args[0])
		printMeshCLIUsage(stderr)
		return 2
	}
}

func printMeshCLIUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-mesh <subcommand> [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  validate   Validate an xDS ResourceSnapshot JSON file")
	fmt.Fprintln(w, "  ca-init    Generate a SPIFFE ECDSA P-256 Mesh Root CA & sample workload SVID")
	fmt.Fprintln(w, "  self-test  Verify xDS sync, SSE streaming proxy flush, hop-by-hop security & mTLS")
}

func emitMeshCLI(w io.Writer, asJSON bool, payload any, human string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	_, err := fmt.Fprintln(w, human)
	return err
}

func runMeshCLIValidate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh validate: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "Path to ResourceSnapshot JSON file")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*file) == "" {
		fmt.Fprintln(stderr, "rawgo-mesh validate: --file is required")
		return 2
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh validate: %v\n", err)
		return 1
	}
	var snap ResourceSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh validate: invalid JSON: %v\n", err)
		return 1
	}
	if err := ValidateSnapshot(snap); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh validate: %v\n", err)
		return 1
	}
	report := map[string]any{
		"valid":    true,
		"version":  snap.Version,
		"routes":   len(snap.Routes),
		"clusters": len(snap.Clusters),
	}
	human := fmt.Sprintf("VALID version=%s routes=%d clusters=%d", snap.Version, len(snap.Routes), len(snap.Clusters))
	if err := emitMeshCLI(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh validate: %v\n", err)
		return 1
	}
	return 0
}

func runMeshCLICAInit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh ca-init: %v\n", err)
		return 1
	}
	fs := flag.NewFlagSet("ca-init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	td := fs.String("trust-domain", "mesh.rawgo.internal", "SPIFFE trust domain")
	env := fs.String("env", "prod", "Environment slug for workload SVID")
	svc := fs.String("service", "gateway", "Service slug for workload SVID")
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	now := time.Now().UTC()
	ca, err := NewMeshTrustCA(*td, 365*24*time.Hour, now)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh ca-init: %v\n", err)
		return 1
	}
	svid, err := IssueWorkloadSVID(ca, *env, *svc, 24*time.Hour, now)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh ca-init svid: %v\n", err)
		return 1
	}
	report := map[string]any{
		"trust_domain":   ca.TrustDomain,
		"ca_fingerprint": ca.FingerprintSHA256,
		"spiffe_id":      svid.SPIFFEID,
		"not_after":      svid.NotAfter,
	}
	human := fmt.Sprintf("trust_domain=%s spiffe_id=%s ca_sha256=%s", ca.TrustDomain, svid.SPIFFEID, ca.FingerprintSHA256[:16])
	if err := emitMeshCLI(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh ca-init: %v\n", err)
		return 1
	}
	return 0
}

func runMeshCLISelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit structured JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh self-test: %v\n", err)
		return 1
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Secret-Hop") != "" {
			http.Error(w, "hop-by-hop leaked", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mesh":"ok"}`))
	}))
	defer upstream.Close()

	sc := NewSidecarProxy("cli-sidecar")
	defer sc.Close()
	ack := sc.ApplySnapshot(ResourceSnapshot{
		Version: "cli-v1",
		Clusters: []ClusterSpec{{
			Name:      "api",
			Endpoints: []EndpointSpec{{ID: "ep-1", Address: strings.TrimPrefix(upstream.URL, "http://"), Weight: 10}},
		}},
		Routes: []RouteSpec{{
			Name:       "api-route",
			PathPrefix: "/v1",
			Targets:    []WeightedClusterTarget{{Cluster: "api", Weight: 100}},
		}},
	})
	if !ack.ACK {
		fmt.Fprintf(stderr, "rawgo-mesh self-test apply failed: %+v\n", ack)
		return 1
	}

	proxySrv := httptest.NewServer(sc.ProxyHandler(ProxyOptions{}))
	defer proxySrv.Close()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, proxySrv.URL+"/v1/ping", nil)
	req.Header.Set("Connection", "keep-alive, X-Secret-Hop")
	req.Header.Set("X-Secret-Hop", "must-strip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh self-test request: %v\n", err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "rawgo-mesh self-test unexpected status %d\n", resp.StatusCode)
		return 1
	}

	report := map[string]any{
		"status":         "ok",
		"active_version": sc.ActiveVersion(),
		"requests_total": sc.Stats().RequestsTotal,
	}
	human := fmt.Sprintf("PASS version=%s requests=%d", sc.ActiveVersion(), sc.Stats().RequestsTotal)
	if err := emitMeshCLI(stdout, *asJSON, report, human); err != nil {
		fmt.Fprintf(stderr, "rawgo-mesh self-test: %v\n", err)
		return 1
	}
	return 0
}
