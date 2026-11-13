package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/pm"
)

// ShowcaseSummary captures the verified execution results of the standalone rawgo-pm showcase.
type ShowcaseSummary struct {
	PlatformCapabilities pm.PlatformCapabilities     `json:"platform_capabilities"`
	DependencyWaves      [][]string                  `json:"dependency_waves"`
	InitialInstanceCount int                         `json:"initial_instance_count"`
	ScaledInstanceCount  int                         `json:"scaled_instance_count"`
	RollingRestarted     bool                        `json:"rolling_restarted"`
	ControlPlaneStatuses []pm.ProcessStatus          `json:"control_plane_statuses"`
	Metrics              pm.SupervisorMetricsSnapshot `json:"metrics"`
}

func runChildWorkerRole(role string) int {
	switch role {
	case "migrate":
		fmt.Println("schema-migrate: applying migrations v001..v003")
		time.Sleep(25 * time.Millisecond)
		fmt.Println("schema-migrate: completed cleanly")
		return 0
	case "service":
		readyFile := os.Getenv("PM_SHOWCASE_READY_FILE")
		if readyFile != "" {
			_ = os.WriteFile(readyFile, []byte(fmt.Sprintf("ready pid=%d\n", os.Getpid())), 0o600)
		}
		fmt.Printf("service worker started pid=%d\n", os.Getpid())
		sigCh := make(chan os.Signal, 4)
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
		for sig := range sigCh {
			if sig == syscall.SIGHUP {
				fmt.Printf("service worker reloaded pid=%d\n", os.Getpid())
				continue
			}
			fmt.Printf("service worker shutting down pid=%d\n", os.Getpid())
			return 0
		}
	}
	return 1
}

// RunShowcase executes the complete standalone rawgo-pm orchestration workflow and returns a ShowcaseSummary.
func RunShowcase(ctx context.Context, workDir string) (*ShowcaseSummary, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	stateDir := filepath.Join(workDir, "pm-state")
	cacheReady := filepath.Join(workDir, "cache.ready")

	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir: stateDir,
	})
	if err != nil {
		return nil, err
	}
	defer sup.Shutdown(context.Background())

	specs := []pm.ProcessSpec{
		{
			Name:          "schema-migrate",
			Group:         "bootstrap",
			Command:       exe,
			Args:          []string{"-worker=migrate"},
			Mode:          pm.ModeOneshot,
			RestartPolicy: pm.RestartNever,
		},
		{
			Name:          "cache-node",
			Group:         "core",
			Command:       exe,
			Args:          []string{"-worker=service"},
			Env:           map[string]string{"PM_SHOWCASE_READY_FILE": cacheReady},
			InheritEnv:    true,
			Mode:          pm.ModeService,
			RestartPolicy: pm.RestartOnFailure,
			DependsOn:     []string{"schema-migrate"},
			ReadinessProbe: &pm.ProbeSpec{
				Type:             pm.ProbeFile,
				Target:           cacheReady,
				Interval:         20 * time.Millisecond,
				Timeout:          50 * time.Millisecond,
				SuccessThreshold: 1,
			},
		},
		{
			Name:          "api-worker",
			Group:         "edge",
			Instances:     2,
			Command:       exe,
			Args:          []string{"-worker=service"},
			Env:           map[string]string{"API_SIGNING_SECRET": "sec_live_demo_999"},
			InheritEnv:    true,
			Mode:          pm.ModeService,
			RestartPolicy: pm.RestartOnFailure,
			DependsOn:     []string{"cache-node"},
		},
	}

	waves, err := pm.ValidateSpecsAndTopologicalOrder(specs)
	if err != nil {
		return nil, err
	}
	for _, sp := range specs {
		if err := sup.Register(sp); err != nil {
			return nil, err
		}
	}

	if err := sup.StartAll(ctx); err != nil {
		return nil, err
	}
	initialCount := len(sup.List())

	// Scale api-worker from 2 -> 3 instances
	if err := sup.Scale(ctx, "api-worker", 3); err != nil {
		return nil, err
	}
	scaledCount := len(sup.List())

	// Perform zero-downtime rolling restart of api-worker instances
	if err := sup.RollingRestart(ctx, "api-worker"); err != nil {
		return nil, err
	}

	// Send live SIGHUP reload to cache-node
	if err := sup.Reload("cache-node"); err != nil {
		return nil, err
	}

	// Expose local authenticated ControlServer and query via ControlClient
	ctrlSrv, err := pm.NewControlServer(sup, pm.ControlServerConfig{
		ListenAddr: "127.0.0.1:0",
		AuthToken:  "showcase-control-token",
	})
	if err != nil {
		return nil, err
	}
	defer ctrlSrv.Close(context.Background())

	client := pm.NewTCPControlClient(ctrlSrv.Addr(), "showcase-control-token")
	statuses, err := client.List(ctx)
	if err != nil {
		return nil, err
	}
	metrics, err := client.Metrics(ctx)
	if err != nil {
		return nil, err
	}

	if err := sup.StopAll(ctx); err != nil {
		return nil, err
	}

	return &ShowcaseSummary{
		PlatformCapabilities: pm.CurrentPlatformCapabilities(),
		DependencyWaves:      waves,
		InitialInstanceCount: initialCount,
		ScaledInstanceCount:  scaledCount,
		RollingRestarted:     true,
		ControlPlaneStatuses: statuses,
		Metrics:              metrics,
	}, nil
}

func main() {
	workerRole := flag.String("worker", "", "Internal child worker role")
	flag.Parse()
	if *workerRole != "" {
		os.Exit(runChildWorkerRole(*workerRole))
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-pm-showcase-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	summary, err := RunShowcase(ctx, tmpDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase failed: %v\n", err)
		os.Exit(1)
	}
	writeSummary(os.Stdout, summary)
}

func writeSummary(w io.Writer, s *ShowcaseSummary) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(s)
}
