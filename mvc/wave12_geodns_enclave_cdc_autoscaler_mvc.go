package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cdc"
	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/discovery"
)

// Wave12RuntimeBundle composes standalone Multi-Region Geo-DNS, Confidential Enclave PCR Attestation,
// Immutable Hash-Chained CDC Streaming, and PID Replica Autoscaling onto mvc.App.
type Wave12RuntimeBundle struct {
	GeoDNS     *discovery.GeoPoolRegistry
	CDCStream  *cdc.ImmutableMutationStream
	Autoscaler *pidcontrol.ReplicaAutoscalerRegistry
	VerifyQuote func(q crypto.SignedAttestationQuote, nonce string, pol crypto.AttestationBaselinePolicy, now time.Time) error
}

// RegisterWave12GeoDNSEnclaveCDCAndAutoscalerRuntime wires the 4 Wave 12 standalone primitives onto mvc.App.
func (a *App) RegisterWave12GeoDNSEnclaveCDCAndAutoscalerRuntime(
	geo *discovery.GeoPoolRegistry,
	stream *cdc.ImmutableMutationStream,
	autoscaler *pidcontrol.ReplicaAutoscalerRegistry,
) Wave12RuntimeBundle {
	if geo == nil {
		geo = discovery.NewGeoPoolRegistry()
	}
	if stream == nil {
		stream = cdc.NewImmutableMutationStream()
	}
	if autoscaler == nil {
		autoscaler = pidcontrol.NewReplicaAutoscalerRegistry()
	}
	bundle := Wave12RuntimeBundle{
		GeoDNS:      geo,
		CDCStream:   stream,
		Autoscaler:  autoscaler,
		VerifyQuote: crypto.VerifyHostAttestationQuote,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/geodns/resolve", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		dec := geo.EvaluateClientRoute(q.Get("policy_id"), q.Get("client_region"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(dec)
	})

	a.Router.Get("/_rawgo/cdc/events", func(w http.ResponseWriter, r *http.Request) {
		tenant := r.URL.Query().Get("tenant_id")
		evs := stream.ReadTenantEvents(tenant, 0, 50)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": evs})
	})

	a.RegisterOperation("wave12.cdc.replay", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenant, _ := input["tenant_id"].(string)
		entityType, _ := input["entity_type"].(string)
		var upTo uint64
		if v, ok := input["up_to_seq"].(uint64); ok {
			upTo = v
		}
		return stream.ReplayStateAt(tenant, entityType, upTo, nil), nil
	})

	a.RegisterOperation("wave12.autoscaler.evaluate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		p95, _ := input["p95_latency_ms"].(float64)
		inFlight, _ := input["active_in_flight"].(int64)
		lag, _ := input["queue_lag"].(int64)
		return autoscaler.EvaluateSample(scope, pidcontrol.WorkloadLoadSample{
			P95LatencyMS:   p95,
			ActiveInFlight: inFlight,
			QueueLag:       lag,
		}), nil
	})

	return bundle
}
