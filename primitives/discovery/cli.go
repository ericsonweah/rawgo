package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

type cliSelfTestReport struct {
	OK               bool   `json:"ok"`
	Primitive        string `json:"primitive"`
	Command          string `json:"command"`
	RegistryID       string `json:"registry_id,omitempty"`
	ResolvedCount    int    `json:"resolved_count"`
	RendezvousWinner string `json:"rendezvous_winner,omitempty"`
	CacheHitOK       bool   `json:"cache_hit_ok"`
	GeoRouteWinner   string `json:"geo_route_winner,omitempty"`
	ClosedOK         bool   `json:"closed_ok"`
	DurationMs       int64  `json:"duration_ms"`
	Error            string `json:"error,omitempty"`
}

// RunCLI executes the standalone static CLI for primitives/discovery without booting MVC.
// Exit codes: 0 = ok, 1 = runtime/self-test error, 2 = invalid usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		writeDiscoveryUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		writeDiscoveryUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, "rawgo-discovery v1.0.0")
		return 0
	case "self-test":
		jsonOut := false
		for _, a := range args[1:] {
			switch a {
			case "--json":
				jsonOut = true
			case "-h", "--help":
				writeDiscoveryUsage(stdout)
				return 0
			default:
				_, _ = fmt.Fprintf(stderr, "rawgo-discovery self-test: unknown flag %q\n", a)
				writeDiscoveryUsage(stderr)
				return 2
			}
		}
		return runDiscoverySelfTest(ctx, jsonOut, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-discovery: unknown subcommand %q\n", args[0])
		writeDiscoveryUsage(stderr)
		return 2
	}
}

func writeDiscoveryUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-discovery <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify Registry, multi-zone Rendezvous, CachingResolver, GeoPoolRegistry, and Close")
	_, _ = fmt.Fprintln(w, "  version              Print CLI version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help text")
}

func runDiscoverySelfTest(ctx context.Context, jsonOut bool, stdout, stderr io.Writer) int {
	start := time.Now()
	report := cliSelfTestReport{
		Primitive: "discovery",
		Command:   "self-test",
	}

	fail := func(err error) int {
		report.OK = false
		report.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			report.Error = err.Error()
		}
		if jsonOut {
			raw, _ := json.Marshal(report)
			_, _ = fmt.Fprintln(stdout, string(raw))
		} else {
			_, _ = fmt.Fprintf(stderr, "FAIL discovery self-test: %v\n", err)
		}
		return 1
	}

	reg, err := NewRegistry()
	if err != nil {
		return fail(fmt.Errorf("NewRegistry: %w", err))
	}
	report.RegistryID = reg.RegistryID()

	zones := []struct {
		id   string
		zone string
		addr string
	}{
		{"api-1", "us-east-1a", "http://10.0.1.10:8080"},
		{"api-2", "us-east-1a", "http://10.0.1.11:8080"},
		{"api-3", "us-east-1b", "http://10.0.2.10:8080"},
	}
	for _, z := range zones {
		_, err := reg.Register(ctx, RegisterRequest{
			Instance: Instance{
				Namespace:  DefaultNamespace,
				Service:    "checkout",
				InstanceID: z.id,
				Zone:       z.zone,
				Region:     "us-east-1",
				Weight:     100,
				Lifecycle:  LifecycleActive,
				Readiness:  ReadinessReady,
				Liveness:   LivenessHealthy,
				Endpoints: []Endpoint{
					{Name: "http", Protocol: "http", Address: z.addr, Weight: 100},
				},
			},
			TTL:     30 * time.Second,
			OwnerID: "cli-selftest",
		})
		if err != nil {
			_ = reg.Close()
			return fail(fmt.Errorf("Register(%s): %w", z.id, err))
		}
	}

	// 1. Verify CachingResolver hit/miss & lock-free Registry.Resolve.
	cacheRes, err := NewCachingResolver(reg, DefaultCacheConfig())
	if err != nil {
		_ = reg.Close()
		return fail(fmt.Errorf("NewCachingResolver: %w", err))
	}
	res1, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "checkout"})
	if err != nil || len(res1.Instances) != 3 {
		_ = reg.Close()
		return fail(fmt.Errorf("initial Resolve failed: count=%d err=%v", len(res1.Instances), err))
	}
	report.ResolvedCount = len(res1.Instances)

	res2, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "checkout"})
	if err != nil || res2.Freshness.Source != SourceCacheFresh || cacheRes.MetricsSnapshot().HitsFreshTotal < 1 {
		_ = reg.Close()
		return fail(fmt.Errorf("expected fresh cache hit, got freshness=%+v err=%v", res2.Freshness, err))
	}
	report.CacheHitOK = true

	// 2. Verify SelectZoneAwareRendezvous prefers healthy local zone.
	cands := make([]ZoneEndpointCandidate, 0, len(res1.Instances))
	for _, inst := range res1.Instances {
		cands = append(cands, ZoneEndpointCandidate{
			ID:       inst.InstanceID,
			Address:  inst.Addr(),
			Zone:     inst.Zone,
			Weight:   inst.Weight,
			Eligible: inst.Eligible,
		})
	}
	picked := SelectZoneAwareRendezvous("tenant:acme-42", "us-east-1a", cands, 0.5, 1)
	if len(picked) != 1 || picked[0].Zone != "us-east-1a" {
		_ = reg.Close()
		return fail(fmt.Errorf("unexpected zone-aware rendezvous result: %+v", picked))
	}
	report.RendezvousWinner = picked[0].ID

	// 3. Verify GeoPoolRegistry route evaluation.
	geo := NewGeoPoolRegistry()
	geo.UpsertPolicy(GeoRoutingPolicy{
		PolicyID:       "edge-global",
		Domain:         "api.rawgo.internal",
		Enabled:        true,
		LatencyBiasPct: 80,
		Endpoints: []GeoEndpoint{
			{EndpointID: "iad-1", Region: "us-east", TargetHost: "iad.rawgo.internal", Weight: 100, ObservedLatencyMS: 8, Healthy: true},
			{EndpointID: "fra-1", Region: "eu-central", TargetHost: "fra.rawgo.internal", Weight: 100, ObservedLatencyMS: 9, Healthy: true},
		},
	})
	dec := geo.EvaluateClientRoute("edge-global", "us-east")
	if dec.SelectedEndpointID != "iad-1" {
		_ = reg.Close()
		return fail(fmt.Errorf("unexpected GeoPoolRegistry winner %q (want iad-1)", dec.SelectedEndpointID))
	}
	report.GeoRouteWinner = dec.SelectedEndpointID

	// 4. Verify watcher Close & Registry Close.
	w, err := reg.Watch(ctx, WatchQuery{Service: "checkout"})
	if err != nil {
		_ = reg.Close()
		return fail(fmt.Errorf("Watch: %w", err))
	}
	if err := w.Close(); err != nil {
		_ = reg.Close()
		return fail(fmt.Errorf("Watcher.Close: %w", err))
	}
	if err := reg.Close(); err != nil {
		return fail(fmt.Errorf("Registry.Close: %w", err))
	}
	report.ClosedOK = true
	report.OK = true
	report.DurationMs = time.Since(start).Milliseconds()

	if jsonOut {
		raw, _ := json.Marshal(report)
		_, _ = fmt.Fprintln(stdout, string(raw))
	} else {
		_, _ = fmt.Fprintf(stdout, "OK discovery self-test (resolved=%d, hrw=%s, geo=%s, %dms)\n",
			report.ResolvedCount, report.RendezvousWinner, report.GeoRouteWinner, report.DurationMs)
	}
	return 0
}
