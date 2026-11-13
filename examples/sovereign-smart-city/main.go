package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
	"github.com/ericsonweah/rawgo/primitives/geo"
	"github.com/ericsonweah/rawgo/primitives/processmine"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sketch"
	"github.com/ericsonweah/rawgo/primitives/stm"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// SmartCityAuditReport summarizes the multi-primitive verification of the Sovereign Smart-City Digital Twin.
type SmartCityAuditReport struct {
	CityTwinID                   string   `json:"city_twin_id"`
	IntersectionGrainVehicles    int      `json:"intersection_grain_vehicles"`
	SupervisorRestarts           int32    `json:"supervisor_restarts"`
	STMConservedDistrictMW       int      `json:"stm_conserved_district_mw"`
	STMBatteryFallbackMW         int      `json:"stm_battery_fallback_mw"`
	CorridorVincentyMeters       float64  `json:"corridor_vincenty_meters"`
	DowntownS2CellToken          string   `json:"downtown_s2_cell_token"`
	AmbulanceRTreeRadiusHits     int      `json:"ambulance_rtree_radius_hits"`
	EmergencyGeofenceTransitions []string `json:"emergency_geofence_transitions"`
	AlphaMinerDispatchFitness    float64  `json:"alpha_miner_dispatch_fitness"`
	PrimaryDispatchBottleneck    string   `json:"primary_dispatch_bottleneck"`
	HLLUniqueCommuterVehicles    uint64   `json:"hll_unique_commuter_vehicles"`
	TDigestP99CorridorMs         float64  `json:"tdigest_p99_corridor_ms"`
	TSDBInductiveLoopRatePerSec  float64  `json:"tsdb_inductive_loop_rate_per_sec"`
	ImportMapCSPHash             string   `json:"import_map_csp_hash"`
}

// SmartCityEngine coordinates the actor microgrid, STM energy/traffic phase balancing, spatial R-Tree/Geofencing, and process mining.
type SmartCityEngine struct {
	mu         sync.Mutex
	CityTwinID string
}

// NewSmartCityEngine constructs the Sovereign Smart-City Digital Twin Engine.
func NewSmartCityEngine() *SmartCityEngine {
	return &SmartCityEngine{
		CityTwinID: "RAWGO-SOVEREIGN-SMART-CITY-v2026.11",
	}
}

// RunAudit executes a deterministic verification pass across all 8 composed RawGo primitives.
func (e *SmartCityEngine) RunAudit() (SmartCityAuditReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	ctx := context.Background()

	// 1. Erlang/Akka-style Actor Supervision & Virtual Intersection Controller Grains (`primitives/actor`)
	sys := actor.NewSystem("metropolis-traffic-grid")
	var restarts atomic.Int32
	sys.RegisterGrainKind("intersection", actor.FromProducer(func() actor.Actor {
		queued := 42
		return actor.ActorFunc(func(c *actor.Context) {
			switch m := c.Message().(type) {
			case int:
				queued += m
				c.Respond(queued)
			}
		})
	}))
	grainPID := sys.GrainPID("intersection", "5th-and-market")
	grainRes, err := sys.Ask(ctx, grainPID, 18, time.Second)
	if err != nil {
		return SmartCityAuditReport{}, fmt.Errorf("intersection grain ask: %w", err)
	}
	intersectionCount := grainRes.(int)

	signalPID, err := sys.Spawn("signal-controller-01", actor.FromProducer(func() actor.Actor {
		cycles := 0
		return actor.ActorFunc(func(c *actor.Context) {
			switch m := c.Message().(type) {
			case actor.Restarting:
				restarts.Add(1)
			case string:
				if m == "sensor-glitch" {
					panic("transient inductive loop surge")
				}
				if m == "health" {
					cycles++
					c.Respond(cycles)
				}
			}
		})
	}))
	if err != nil {
		return SmartCityAuditReport{}, fmt.Errorf("spawn signal controller: %w", err)
	}
	_ = sys.Send(signalPID, "sensor-glitch")
	if _, err := sys.Ask(ctx, signalPID, "health", time.Second); err != nil {
		return SmartCityAuditReport{}, fmt.Errorf("signal recovery ask: %w", err)
	}

	// 2. Composable Software Transactional Memory MVCC District Microgrid Balancing (`primitives/stm`)
	downtownSubMW := stm.NewTVar(450)
	harborSubMW := stm.NewTVar(350)
	municipalBatteryMW := stm.NewTVar(300)
	rooftopSolarMW := stm.NewTVar(30)

	_, err = stm.Atomically(func(tx *stm.Tx) error {
		d := downtownSubMW.Read(tx)
		h := harborSubMW.Read(tx)
		downtownSubMW.Write(tx, d-80)
		harborSubMW.Write(tx, h+80)
		return nil
	})
	if err != nil {
		return SmartCityAuditReport{}, fmt.Errorf("stm transfer: %w", err)
	}
	_, err = stm.Atomically(func(tx *stm.Tx) error {
		return stm.OrElse(tx, func(sub *stm.Tx) error {
			sol := rooftopSolarMW.Read(sub)
			rooftopSolarMW.Write(sub, sol-100)
			if sol < 100 {
				return sub.Retry()
			}
			return nil
		}, func(sub *stm.Tx) error {
			bat := municipalBatteryMW.Read(sub)
			municipalBatteryMW.Write(sub, bat-100)
			return nil
		})
	})
	if err != nil {
		return SmartCityAuditReport{}, fmt.Errorf("stm OrElse fallback: %w", err)
	}
	var conservedMW, batteryMW int
	_, _ = stm.Atomically(func(tx *stm.Tx) error {
		conservedMW = downtownSubMW.Read(tx) + harborSubMW.Read(tx)
		batteryMW = municipalBatteryMW.Read(tx)
		return nil
	})

	// 3. WGS84 Geodesic, S2 Hilbert Cell Indexing, R-Tree & Emergency Geofencing (`primitives/geo`)
	cityHall := geo.Point{Lat: 37.7793, Lon: -122.4193}
	traumaCenter := geo.Point{Lat: 37.7555, Lon: -122.4050}
	distMeters := geo.VincentyMeters(cityHall, traumaCenter)
	s2Token := geo.PointToCellID(cityHall, 14).Token()

	geoEng := geo.NewEngine()
	_ = geoEng.Tree.Upsert(geo.SpatialItem{ID: "ambulance-medic-01", Point: cityHall})
	_ = geoEng.Tree.Upsert(geo.SpatialItem{ID: "ambulance-medic-02", Point: geo.Point{Lat: 37.7750, Lon: -122.4180}})
	_ = geoEng.Tree.Upsert(geo.SpatialItem{ID: "fire-ladder-09", Point: traumaCenter})
	nearbyUnits := geoEng.Tree.SearchRadius(cityHall, 1000.0, true)

	if err := geoEng.RegisterGeofence(geo.Geofence{
		ID:           "gf-green-wave-corridor",
		Name:         "Hospital Emergency Green-Wave Priority Zone",
		Kind:         "circle",
		Center:       traumaCenter,
		RadiusMeters: 800.0,
	}); err != nil {
		return SmartCityAuditReport{}, err
	}
	_, _ = geoEng.TrackPosition("ambulance-medic-01", cityHall, "", nil)
	evEnter, _ := geoEng.TrackPosition("ambulance-medic-01", traumaCenter, "", nil)
	evExit, _ := geoEng.TrackPosition("ambulance-medic-01", cityHall, "", nil)
	var transitions []string
	for _, ev := range append(evEnter, evExit...) {
		transitions = append(transitions, ev.Transition)
	}

	// 4. Van der Aalst Alpha Process Miner & Emergency Dispatch Bottleneck Discovery (`primitives/processmine`)
	dispatchTraces := []processmine.Trace{
		{
			CaseID: "911-inc-101",
			Events: []processmine.TraceEvent{
				{Activity: "CallIntake", TimestampMs: 100},
				{Activity: "TriageDispatch", TimestampMs: 220},
				{Activity: "GreenWavePreempt", TimestampMs: 310},
				{Activity: "HospitalArrival", TimestampMs: 1150},
			},
		},
		{
			CaseID: "911-inc-102",
			Events: []processmine.TraceEvent{
				{Activity: "CallIntake", TimestampMs: 1000},
				{Activity: "GreenWavePreempt", TimestampMs: 1140},
				{Activity: "TriageDispatch", TimestampMs: 1260},
				{Activity: "HospitalArrival", TimestampMs: 2180},
			},
		},
	}
	alphaNet, err := processmine.DiscoverAlphaNet(dispatchTraces)
	if err != nil {
		return SmartCityAuditReport{}, fmt.Errorf("alpha miner: %w", err)
	}
	conf := processmine.CheckTokenReplayConformance(alphaNet, dispatchTraces)
	bottlenecks := processmine.AnalyzeBottlenecks(dispatchTraces)
	topBottleneck := ""
	if len(bottlenecks) > 0 {
		topBottleneck = bottlenecks[0].From + "->" + bottlenecks[0].To
	}

	// 5. Streaming Traffic Telemetry Sketches & Gorilla TSDB (`primitives/sketch`, `primitives/tsdb`)
	hll := sketch.NewHyperLogLog(12)
	td := sketch.NewTDigest(64)
	cms := sketch.NewCountMinSketch(4, 256)
	for i := 0; i < 600; i++ {
		plate := fmt.Sprintf("VEH-CA-%05d", i)
		hll.Add(plate)
		td.Add(35.0+float64(i%80)*0.75, 1.0)
		cms.Add("arterial:market-st", 1)
	}

	tsStore := tsdb.NewEngine()
	baseMs := int64(1_794_200_000_000)
	for i := int64(0); i <= 6; i++ {
		if err := tsStore.Ingest("smart_city_loop_vehicles_total", map[string]string{"corridor": "market-st"}, baseMs+i*10_000, float64(i*180)); err != nil {
			return SmartCityAuditReport{}, err
		}
	}
	tsStore.FlushChunks()
	rateVec, err := tsStore.QueryInstant(`rate(smart_city_loop_vehicles_total{corridor="market-st"}[1m])`, baseMs+60_000)
	if err != nil || len(rateVec) == 0 {
		return SmartCityAuditReport{}, fmt.Errorf("tsdb query: %v", err)
	}

	return SmartCityAuditReport{
		CityTwinID:                   e.CityTwinID,
		IntersectionGrainVehicles:    intersectionCount,
		SupervisorRestarts:           restarts.Load(),
		STMConservedDistrictMW:       conservedMW,
		STMBatteryFallbackMW:         batteryMW,
		CorridorVincentyMeters:       distMeters,
		DowntownS2CellToken:          s2Token,
		AmbulanceRTreeRadiusHits:     len(nearbyUnits),
		EmergencyGeofenceTransitions: transitions,
		AlphaMinerDispatchFitness:    conf.Fitness,
		PrimaryDispatchBottleneck:    topBottleneck,
		HLLUniqueCommuterVehicles:    hll.Count(),
		TDigestP99CorridorMs:         td.Quantile(0.99),
		TSDBInductiveLoopRatePerSec:  rateVec[0].Value,
		ImportMapCSPHash:             view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler wires the Sovereign Smart-City Digital Twin HTTP routes.
func (e *SmartCityEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>RawGo Sovereign Smart-City Digital Twin</title>
  <style>
    body { font-family: system-ui, sans-serif; background: #0a101d; color: #f1f5f9; margin: 2rem; }
    .card { background: #131c31; border: 1px solid #334155; border-radius: 10px; padding: 1.25rem; margin-bottom: 1rem; }
    .badge { display: inline-block; background: #10b981; color: #052e16; font-weight: 600; padding: 0.2rem 0.6rem; border-radius: 6px; font-size: 0.8rem; }
    code { color: #6ee7b7; }
  </style>
</head>
<body>
  <h1>RawGo Sovereign Smart-City Digital Twin, Actor Microgrid &amp; Emergency Dispatch</h1>
  <p><span class="badge">%s</span> <span class="badge">Zero Third-Party Dependencies</span></p>
  <div class="card">
    <h2>1. Supervised Intersection Actor Grains &amp; STM District Microgrid</h2>
    <p>Intersection Vehicles: <code>%d</code> | Supervisor Restarts: <code>%d</code> | STM Conserved Grid: <code>%d MW</code> | Battery Reserve: <code>%d MW</code></p>
  </div>
  <div class="card">
    <h2>2. WGS84 Geodesic, S2 Hilbert Cell, R-Tree &amp; Emergency Green-Wave Geofence</h2>
    <p>Corridor Distance: <code>%.1f m</code> | S2 Cell: <code>%s</code> | R-Tree Nearby Units: <code>%d</code> | Geofence Events: <code>%v</code></p>
  </div>
  <div class="card">
    <h2>3. Alpha-Miner 911 Conformance, HLL/TDigest Sketches &amp; Gorilla TSDB</h2>
    <p>Token-Replay Fitness: <code>%.2f</code> | Top Bottleneck: <code>%s</code> | HLL Vehicles: <code>%d</code> | TSDB Rate: <code>%.1f veh/s</code></p>
  </div>
</body>
</html>`,
			rep.CityTwinID,
			rep.IntersectionGrainVehicles,
			rep.SupervisorRestarts,
			rep.STMConservedDistrictMW,
			rep.STMBatteryFallbackMW,
			rep.CorridorVincentyMeters,
			rep.DowntownS2CellToken,
			rep.AmbulanceRTreeRadiusHits,
			rep.EmergencyGeofenceTransitions,
			rep.AlphaMinerDispatchFitness,
			rep.PrimaryDispatchBottleneck,
			rep.HLLUniqueCommuterVehicles,
			rep.TSDBInductiveLoopRatePerSec,
		)
	})

	r.Get("/api/smartcity/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Post("/api/smartcity/dispatch", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			UnitID string  `json:"unit_id"`
			Lat    float64 `json:"lat"`
			Lon    float64 `json:"lon"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.UnitID == "" {
			body.UnitID = "ambulance-medic-01"
		}
		pt := geo.Point{Lat: body.Lat, Lon: body.Lon}
		dist := geo.VincentyMeters(pt, geo.Point{Lat: 37.7555, Lon: -122.4050})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"unit_id":              body.UnitID,
			"s2_cell_token":        geo.PointToCellID(pt, 14).Token(),
			"distance_to_trauma_m": dist,
			"green_wave_preempted": dist <= 2000.0,
		})
	})

	return r
}

func main() {
	eng := NewSmartCityEngine()
	rep, err := eng.RunAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sovereign-smart-city audit failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
