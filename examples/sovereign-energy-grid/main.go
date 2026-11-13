package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	"github.com/ericsonweah/rawgo/primitives/sketch"
	"github.com/ericsonweah/rawgo/primitives/stm"
	"github.com/ericsonweah/rawgo/primitives/wire"
)

// EnergyGridReport summarizes a full verification cycle across all 7 Smart-Grid primitives.
type EnergyGridReport struct {
	GridID                string  `json:"grid_id"`
	SubstationGrainMW     int     `json:"substation_grain_mw"`
	SupervisorRestarts    int32   `json:"supervisor_restarts"`
	DeadLetterCount       int     `json:"dead_letter_count"`
	STMConservedTotalMW   int     `json:"stm_conserved_total_mw"`
	STMBackupBatteryMW    int     `json:"stm_backup_battery_mw"`
	EventSourceVersion    int     `json:"eventsource_version"`
	SnapshotUsedVer       int     `json:"snapshot_used_ver"`
	CounterfactualGridMW  float64 `json:"counterfactual_grid_mw"`
	ServiceMeshVersion    string  `json:"servicemesh_version"`
	SelectedEndpoint      string  `json:"selected_endpoint"`
	ShadowMirroredEvents  int     `json:"shadow_mirrored_events"`
	HLLSmartMeterCount    uint64  `json:"hll_smart_meter_count"`
	TDigestP99FreqHz      float64 `json:"tdigest_p99_freq_hz"`
	ZeroCopySubstationID  string  `json:"zero_copy_substation_id"`
	ZeroCopyTelemetrySeq  uint64  `json:"zero_copy_telemetry_seq"`
	SchemaIssuesCount     int     `json:"schema_issues_count"`
	NexosEpoch            string  `json:"nexos_epoch"`
}

// EnergyGridPlatform coordinates the 7 RawGo primitives for autonomous smart-grid dispatch.
type EnergyGridPlatform struct {
	mu           sync.RWMutex
	gridID       string
	actorSysA    *actor.System
	actorSysB    *actor.System
	restarts     atomic.Int32
	primarySubMW *stm.TVar[int]
	eastGridMW   *stm.TVar[int]
	batteryMW    *stm.TVar[int]
	eventEng     *eventsource.Engine
	meshCP       *servicemesh.ControlPlane
	meshSidecar  *servicemesh.SidecarProxy
	hllMeters    *sketch.HyperLogLog
	cmsFeeders   *sketch.CountMinSketch
	cuckooRelays *sketch.CuckooFilter
	tdigestFreq  *sketch.TDigest
	nexosSrv     *nexosjs.Server
	lastReport   EnergyGridReport
}

// NewEnergyGridPlatform initializes the Smart-Grid & Event-Sourced Actor Mesh platform.
func NewEnergyGridPlatform() (*EnergyGridPlatform, error) {
	p := &EnergyGridPlatform{
		gridID:       "NORTH-AMERICA-WECC-01",
		actorSysA:    actor.NewSystem("wecc-north"),
		actorSysB:    actor.NewSystem("wecc-south"),
		primarySubMW: stm.NewTVar(600),
		eastGridMW:   stm.NewTVar(400),
		batteryMW:    stm.NewTVar(500),
		eventEng:     eventsource.NewEngine(nil),
		meshCP:       servicemesh.NewControlPlane(),
		meshSidecar:  servicemesh.NewSidecarProxy("scada-sidecar-01"),
		hllMeters:    sketch.NewHyperLogLog(10),
		cmsFeeders:   sketch.NewCountMinSketch(4, 256),
		cuckooRelays: sketch.NewCuckooFilter(256),
		tdigestFreq:  sketch.NewTDigest(64),
	}

	// Wire location-transparent remote actor mesh between wecc-north and wecc-south
	p.actorSysA.SetRemoteTransport(func(env actor.RemoteEnvelope) error {
		return p.actorSysB.DeliverRemote(env)
	})
	p.actorSysB.SetRemoteTransport(func(env actor.RemoteEnvelope) error {
		return p.actorSysA.DeliverRemote(env)
	})

	// Register virtual grain kind for substation load controllers
	p.actorSysA.RegisterGrainKind("substation", actor.FromProducer(func() actor.Actor {
		mw := 250
		return actor.ActorFunc(func(ctx *actor.Context) {
			switch msg := ctx.Message().(type) {
			case actor.Restarting:
				p.restarts.Add(1)
			case string:
				if msg == "fault-trip" {
					panic("simulated transformer overcurrent fault")
				}
			case int:
				mw += msg
				ctx.Respond(mw)
			}
		})
	}))

	// Register SCADA Control Plane & Sidecar Proxy
	p.meshCP.RegisterSidecar(p.meshSidecar)

	// Register v1 -> v2 schema upcaster on EventSourcing Engine
	p.eventEng.RegisterUpcaster("GridLoadChanged", 1, 2, func(payload map[string]any) map[string]any {
		if legacyMW, ok := payload["mw"]; ok {
			payload["delta_balance"] = legacyMW
			delete(payload, "mw")
		}
		payload["unit"] = "MW"
		return payload
	})

	if err := p.setupNexosRoutes(); err != nil {
		return nil, err
	}

	if _, err := p.ExecuteSmartGridCycle(context.Background()); err != nil {
		return nil, err
	}

	return p, nil
}

// ExecuteSmartGridCycle runs an end-to-end verification across all 7 Smart-Grid primitives.
func (p *EnergyGridPlatform) ExecuteSmartGridCycle(ctx context.Context) (EnergyGridReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// 1. Erlang/Akka-style Actor Supervision & Virtual Grains (primitives/actor)
	subGrain := p.actorSysA.GrainPID("substation", "sub-pacific-500kv")
	grainRes, err := p.actorSysA.Ask(ctx, subGrain, 75, time.Second)
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("substation grain ask: %w", err)
	}
	substationMW := grainRes.(int)

	// Spawn supervised breaker actor, trigger panic fault-trip, and verify OneForOne supervisor restart
	breakerPID, err := p.actorSysA.Spawn(fmt.Sprintf("breaker-%d", time.Now().UnixNano()), actor.FromProducer(func() actor.Actor {
		trips := 0
		return actor.ActorFunc(func(c *actor.Context) {
			switch m := c.Message().(type) {
			case actor.Restarting:
				p.restarts.Add(1)
			case string:
				if m == "fault-trip" {
					panic("transformer phase imbalance")
				}
				if m == "status" {
					trips++
					c.Respond(trips)
				}
			}
		})
	}))
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("spawn breaker: %w", err)
	}
	_ = p.actorSysA.Send(breakerPID, "fault-trip")
	if _, err := p.actorSysA.Ask(ctx, breakerPID, "status", time.Second); err != nil {
		return EnergyGridReport{}, fmt.Errorf("breaker recovery ask: %w", err)
	}
	// Send unroutable message to verify Dead-Letter Office capture
	_ = p.actorSysA.Send(actor.PID{Node: "wecc-north", ID: "offline-relay-999"}, "ping")

	// 2. Software Transactional Memory MVCC Grid Load Balancing (primitives/stm)
	// Atomically shift 120 MW from primarySubMW to eastGridMW conserving total grid power (1000 MW)
	_, err = stm.Atomically(func(tx *stm.Tx) error {
		prim := p.primarySubMW.Read(tx)
		east := p.eastGridMW.Read(tx)
		p.primarySubMW.Write(tx, prim-120)
		p.eastGridMW.Write(tx, east+120)
		return nil
	})
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("stm transfer: %w", err)
	}

	// Use composable OrElse to draw 150 MW from solar microgrid (only 40 MW available -> Retry) with automatic fallback to batteryMW
	solarReserve := stm.NewTVar(40)
	_, err = stm.Atomically(func(tx *stm.Tx) error {
		return stm.OrElse(tx, func(sub *stm.Tx) error {
			avail := solarReserve.Read(sub)
			solarReserve.Write(sub, avail-150)
			if avail < 150 {
				return sub.Retry()
			}
			return nil
		}, func(sub *stm.Tx) error {
			bat := p.batteryMW.Read(sub)
			p.batteryMW.Write(sub, bat-150)
			return nil
		})
	})
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("stm OrElse battery fallback: %w", err)
	}

	var conservedTotalMW, backupBatteryMW int
	_, _ = stm.Atomically(func(tx *stm.Tx) error {
		conservedTotalMW = p.primarySubMW.Read(tx) + p.eastGridMW.Read(tx)
		backupBatteryMW = p.batteryMW.Read(tx)
		return nil
	})

	// 3. Deterministic Event-Sourcing & Temporal Time-Travel Debugger (primitives/eventsource)
	streamID := fmt.Sprintf("grid-dispatch-%d", time.Now().UnixNano())
	_, err = p.eventEng.AppendEvents(streamID, 0,
		eventsource.DomainEvent{EventType: "GridInitialized", SchemaVersion: 1, Payload: map[string]any{"region": "WECC", "balance": 0.0}},
		eventsource.DomainEvent{EventType: "GridLoadChanged", SchemaVersion: 1, Payload: map[string]any{"mw": 850.0}},
	)
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("eventsource append v1..v2: %w", err)
	}
	if _, err := p.eventEng.SaveSnapshot(streamID, 2); err != nil {
		return EnergyGridReport{}, fmt.Errorf("eventsource snapshot: %w", err)
	}
	_, err = p.eventEng.AppendEvents(streamID, 2,
		eventsource.DomainEvent{EventType: "GridLoadChanged", SchemaVersion: 2, Payload: map[string]any{"delta_balance": 150.0, "unit": "MW"}},
	)
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("eventsource append v3: %w", err)
	}
	replayV3, err := p.eventEng.ReplayAtVersion(streamID, 3)
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("eventsource replay v3: %w", err)
	}
	// Fork counterfactual branch at v2 simulating a -200 MW N-1 transmission line contingency
	branchID := streamID + "/contingency-n1"
	if _, err := p.eventEng.ForkBranchAtVersion(streamID, branchID, 2); err != nil {
		return EnergyGridReport{}, fmt.Errorf("eventsource fork: %w", err)
	}
	_, _ = p.eventEng.AppendEvents(branchID, 2,
		eventsource.DomainEvent{EventType: "GridLoadChanged", SchemaVersion: 2, Payload: map[string]any{"delta_balance": -200.0, "unit": "MW"}},
	)
	branchInsp, err := p.eventEng.ReplayAtVersion(branchID, 3)
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("eventsource replay branch: %w", err)
	}
	counterfactualMW, _ := branchInsp.State["balance"].(float64)

	// 4. xDS-Style Service Mesh Control Plane & Sidecar Proxy (primitives/servicemesh)
	snap := servicemesh.ResourceSnapshot{
		Version: "scada-mesh-v1",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name: "scada-telemetry-cluster",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "pmu-collector-fast", Address: "10.40.1.10:9443", Weight: 1},
					{ID: "pmu-collector-slow", Address: "10.40.1.11:9443", Weight: 1},
				},
				OutlierPolicy: servicemesh.OutlierPolicy{
					Consecutive5xx:   2,
					BaseEjectionTime: 10 * time.Second,
					MaxEjectionTime:  60 * time.Second,
				},
			},
			{
				Name: "scada-digital-twin-shadow",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "twin-shadow-01", Address: "10.40.9.99:9443", Weight: 1},
				},
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:          "pmu-synchrophasor-route",
				PathPrefix:    "/scada/pmu",
				Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "scada-telemetry-cluster", Weight: 100}},
				MirrorCluster: "scada-digital-twin-shadow",
			},
		},
	}
	ackResps := p.meshCP.PublishSnapshot(snap)
	if len(ackResps) == 0 || !ackResps[0].ACK {
		return EnergyGridReport{}, fmt.Errorf("servicemesh publish snapshot NACK")
	}
	now := time.Now().UTC()
	p.meshSidecar.RecordOutcome("scada-telemetry-cluster", "pmu-collector-fast", 200, 1*time.Millisecond, now)
	p.meshSidecar.RecordOutcome("scada-telemetry-cluster", "pmu-collector-slow", 200, 180*time.Millisecond, now)

	scadaReq := httptest.NewRequest(http.MethodPost, "/scada/pmu/ingest", nil)
	routeDecision, err := p.meshSidecar.RouteRequest(scadaReq, now.Add(time.Second))
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("servicemesh route: %w", err)
	}

	// 5. Probabilistic Streaming Data Structures for Synchrophasor Telemetry (primitives/sketch)
	for i := 0; i < 1200; i++ {
		p.hllMeters.Add(fmt.Sprintf("ami-smart-meter-%d", i))
	}
	p.cmsFeeders.Add("feeder-pacific-north", 420)
	p.cuckooRelays.Insert("relay-ied-sel-421")
	for i := 0; i < 200; i++ {
		freq := 59.95 + float64(i%10)*0.01
		p.tdigestFreq.Add(freq, 1.0)
	}

	// 6. Zero-Copy Binary Wire Codec `RGWR` (primitives/wire)
	wireFrame := wire.EncodeRecord(1, []wire.FieldValue{
		{Tag: 1, Type: wire.TypeUint64, Uint64: 20260911},
		{Tag: 2, Type: wire.TypeString, String: "SUB-PACIFIC-500KV"},
		{Tag: 3, Type: wire.TypeFloat64, Float64: 60.002},
	})
	zcView, err := wire.OpenZeroCopyView(wireFrame)
	if err != nil {
		return EnergyGridReport{}, fmt.Errorf("wire zero-copy view: %w", err)
	}
	seqNum, _ := zcView.GetUint64(1)
	subID, _ := zcView.GetString(2)

	v1Schema := wire.Schema{
		Name:    "SynchrophasorFrame",
		Version: 1,
		Fields: []wire.FieldSpec{
			{Tag: 1, Name: "seq", Type: wire.TypeUint64, Required: true},
			{Tag: 2, Name: "substation_id", Type: wire.TypeString, Required: true},
		},
		ReservedTags: []uint16{99},
	}
	v2Schema := wire.Schema{
		Name:    "SynchrophasorFrame",
		Version: 2,
		Fields: []wire.FieldSpec{
			{Tag: 1, Name: "seq", Type: wire.TypeUint64, Required: true},
			{Tag: 2, Name: "substation_id", Type: wire.TypeString, Required: true},
			{Tag: 3, Name: "frequency_hz", Type: wire.TypeFloat64, Required: false},
		},
		ReservedTags: []uint16{99},
	}
	schemaIssues := wire.CheckCompatibility(v1Schema, v2Schema)

	report := EnergyGridReport{
		GridID:                p.gridID,
		SubstationGrainMW:     substationMW,
		SupervisorRestarts:    p.restarts.Load(),
		DeadLetterCount:       len(p.actorSysA.DeadLetters()),
		STMConservedTotalMW:   conservedTotalMW,
		STMBackupBatteryMW:    backupBatteryMW,
		EventSourceVersion:    replayV3.TargetVersion,
		SnapshotUsedVer:       replayV3.SnapshotUsedVer,
		CounterfactualGridMW:  counterfactualMW,
		ServiceMeshVersion:    p.meshSidecar.ActiveVersion(),
		SelectedEndpoint:      routeDecision.Endpoint.ID,
		ShadowMirroredEvents:  len(p.meshSidecar.MirroredEvents()),
		HLLSmartMeterCount:    p.hllMeters.Count(),
		TDigestP99FreqHz:      p.tdigestFreq.Quantile(0.99),
		ZeroCopySubstationID:  subID,
		ZeroCopyTelemetrySeq:  seqNum,
		SchemaIssuesCount:     len(schemaIssues),
		NexosEpoch:            p.nexosSrv.Recovery().Current().Epoch,
	}
	p.lastReport = report
	return report, nil
}

func (p *EnergyGridPlatform) setupNexosRoutes() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-sovereign-energy-grid",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "grid-substations",
				Path:       "/grids/:gridId/substations",
				RenderMode: nexosjs.RenderModeServer,
				Actions: map[string]nexosjs.ActionPolicy{
					"dispatchBatteryReserve": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{"deltaMW"}},
						ResponseSchema: map[string]any{"required": []string{"batteryMW"}},
					},
				},
			},
			{
				ID:         "grid-eventsource",
				Path:       "/grids/:gridId/eventsource",
				RenderMode: nexosjs.RenderModeServer,
			},
			{
				ID:         "grid-servicemesh",
				Path:       "/grids/:gridId/servicemesh",
				RenderMode: nexosjs.RenderModeServer,
			},
		},
	}).Compile()
	if err != nil {
		return err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:   &plan.Manifest,
		CSRFSecret: []byte("sovereign-energy-grid-nexos-csrf-secret-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "operator.scada@rawgo.local",
				TenantID:  "wecc-01",
				Guards:    map[string]bool{"public": true, "session": true},
				Abilities: map[string]bool{"public": true, "*": true},
			}
		},
	})
	if err != nil {
		return err
	}

	sharedLayouts := []nexosjs.LayoutRuntimeBinding{
		{
			ID:             "root",
			SegmentKey:     "root",
			OutletSelector: `[data-nexos-layout-outlet="root"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(`<div data-nexos-layout="root" class="sovereign-grid-root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "grid-shell",
			SegmentKey:     "grids/:gridId",
			OutletSelector: `[data-nexos-layout-outlet="grid-shell"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				gridID := nexosjs.EscapeAttribute(ctx.Params["gridId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="grid-shell" data-grid-id="%s">`+
						`<header>Autonomous Smart-Grid Mesh [%s] — Epoch %s</header>`+
						`<div data-nexos-layout-outlet="grid-shell">%s</div>`+
						`</section>`,
					gridID, gridID, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	srv.BindRoute("grid-substations", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			p.mu.RLock()
			rep := p.lastReport
			p.mu.RUnlock()
			return map[string]any{
				"gridId":       ctx.Params["gridId"],
				"substationMW": rep.SubstationGrainMW,
				"conservedMW":  rep.STMConservedTotalMW,
				"batteryMW":    rep.STMBackupBatteryMW,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="substations"><h2>Actor Grains &amp; STM Dispatch</h2><p>Substation Grain MW: %v | Conserved Total MW: %v | Battery Reserve MW: %v</p></article>`,
				ctx.LoaderData["substationMW"], ctx.LoaderData["conservedMW"], ctx.LoaderData["batteryMW"],
			), nil
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"dispatchBatteryReserve": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				var updated int
				_, err := stm.Atomically(func(tx *stm.Tx) error {
					cur := p.batteryMW.Read(tx)
					updated = cur + 50
					p.batteryMW.Write(tx, updated)
					return nil
				})
				return map[string]any{"batteryMW": updated}, err
			},
		},
	})

	srv.BindRoute("grid-eventsource", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			p.mu.RLock()
			rep := p.lastReport
			p.mu.RUnlock()
			return map[string]any{
				"ver":              rep.EventSourceVersion,
				"snapVer":          rep.SnapshotUsedVer,
				"counterfactualMW": rep.CounterfactualGridMW,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="eventsource"><h2>Event-Sourced Time-Travel &amp; N-1 Contingency</h2><p>Replay Ver: v%v (Snapshot v%v) | Counterfactual N-1 Load: %v MW</p></article>`,
				ctx.LoaderData["ver"], ctx.LoaderData["snapVer"], ctx.LoaderData["counterfactualMW"],
			), nil
		},
	})

	srv.BindRoute("grid-servicemesh", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			p.mu.RLock()
			rep := p.lastReport
			p.mu.RUnlock()
			return map[string]any{
				"endpoint": rep.SelectedEndpoint,
				"mirrored": rep.ShadowMirroredEvents,
				"subId":    rep.ZeroCopySubstationID,
				"hll":      rep.HLLSmartMeterCount,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article id="servicemesh"><h2>xDS Service Mesh &amp; Zero-Copy Wire</h2><p>Endpoint: %v | Mirrored Events: %v | Zero-Copy Sub: %v | HLL Meters: %v</p></article>`,
				ctx.LoaderData["endpoint"], ctx.LoaderData["mirrored"], ctx.LoaderData["subId"], ctx.LoaderData["hll"],
			), nil
		},
	})

	p.nexosSrv = srv
	return nil
}

// Handler returns the HTTP multiplexer for the Autonomous Smart-Grid platform.
func (p *EnergyGridPlatform) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/grid/status", func(w http.ResponseWriter, r *http.Request) {
		p.mu.RLock()
		rep := p.lastReport
		p.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.HandleFunc("POST /api/grid/cycle", func(w http.ResponseWriter, r *http.Request) {
		rep, err := p.ExecuteSmartGridCycle(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.Handle("/", p.nexosSrv)
	return mux
}

func main() {
	platform, err := NewEnergyGridPlatform()
	if err != nil {
		panic(err)
	}
	p := platform.lastReport
	fmt.Printf("=== RawGo Autonomous Smart-Grid & Event-Sourced Actor Mesh (%s) ===\n", p.GridID)
	fmt.Printf("[Actor/STM]   Substation Grain: %d MW | Restarts: %d | Conserved Grid: %d MW | Battery: %d MW\n",
		p.SubstationGrainMW, p.SupervisorRestarts, p.STMConservedTotalMW, p.STMBackupBatteryMW)
	fmt.Printf("[EventSource] Replay Version: v%d (Snapshot v%d) | Counterfactual N-1 Branch: %.1f MW\n",
		p.EventSourceVersion, p.SnapshotUsedVer, p.CounterfactualGridMW)
	fmt.Printf("[Mesh/Sketch] Active xDS: %s (%s) | HLL Smart Meters: %d | P99 Freq: %.3f Hz | Zero-Copy: %s (#%d)\n",
		p.ServiceMeshVersion, p.SelectedEndpoint, p.HLLSmartMeterCount, p.TDigestP99FreqHz, p.ZeroCopySubstationID, p.ZeroCopyTelemetrySeq)
}
