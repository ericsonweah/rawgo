package mvc

import (
	"context"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// Wave11RuntimeBundle composes standalone Raft HA consensus, deterministic Chaos GameDays,
// Zero-Trust Outbound Egress Firewalling, and Live Flamegraph/Goroutine Profiling on mvc.App.
type Wave11RuntimeBundle struct {
	Quorum  *raft.ControlPlaneQuorumCoordinator
	Chaos   *resilience.HostChaosGameDayRegistry
	Egress  *security.ZeroTrustEgressRegistry
	Capture func(focus string, cpuWindow time.Duration, maxDepth int) observe.LiveRuntimeProfileSnapshot
}

// RegisterWave11ConsensusChaosEgressAndProfilerRuntime mounts the Wave 11 Chaos GameDay HTTP middleware,
// Zero-Trust Egress verification route, and reusable consensus/profiling operations onto mvc.App.
func (a *App) RegisterWave11ConsensusChaosEgressAndProfilerRuntime(
	quorum *raft.ControlPlaneQuorumCoordinator,
	chaos *resilience.HostChaosGameDayRegistry,
	egress *security.ZeroTrustEgressRegistry,
) Wave11RuntimeBundle {
	if chaos == nil {
		chaos = resilience.NewHostChaosGameDayRegistry()
	}
	if egress == nil {
		egress = security.NewZeroTrustEgressRegistry()
	}
	bundle := Wave11RuntimeBundle{
		Quorum:  quorum,
		Chaos:   chaos,
		Egress:  egress,
		Capture: observe.CaptureLiveRuntimeProfile,
	}
	if a == nil {
		return bundle
	}

	a.Router.Use(func(next http.Handler) http.Handler {
		return chaos.Middleware(next)
	})
	a.Router.Get("/_rawgo/egress/check", func(w http.ResponseWriter, r *http.Request) {
		egress.ForwardCheckHandler().ServeHTTP(w, r)
	})

	a.RegisterOperation("wave11.raft.summary", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		if bundle.Quorum == nil {
			return raft.QuorumClusterSummary{}, nil
		}
		return bundle.Quorum.Summary(ctx), nil
	})
	a.RegisterOperation("wave11.profile.capture", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		focus, _ := input["focus"].(string)
		return bundle.Capture(focus, 10*time.Millisecond, 6), nil
	})

	return bundle
}
