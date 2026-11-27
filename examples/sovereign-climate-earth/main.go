package main

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/geo"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/tda"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/wavelet"
)

// ClimateEarthAuditReport summarizes the end-to-end verification of the Planetary Climate,
// Numerical Weather ODE/SDE, Spatial R-Tree, TDA Persistent Homology & Wavelet Earth-Observation Platform.
type ClimateEarthAuditReport struct {
	ObservatoryID               string                   `json:"observatory_id"`
	LorenzRK45Steps             int                      `json:"lorenz_rk45_steps"`
	LorenzTerminalState         []float64                `json:"lorenz_terminal_state"`
	GravityWaveEnergyDrift      float64                  `json:"gravity_wave_energy_drift"`
	OUMeanAnomalyDegC           float64                  `json:"ou_mean_anomaly_deg_c"`
	OUVarianceDegC2             float64                  `json:"ou_variance_deg_c2"`
	MilsteinTerminalAnomalyDegC float64                  `json:"milstein_terminal_anomaly_deg_c"`
	GeodesicVincentyMeters      float64                  `json:"geodesic_vincenty_meters"`
	EyeWallGeohash              string                   `json:"eye_wall_geohash"`
	EyeWallS2CellToken          string                   `json:"eye_wall_s2_cell_token"`
	BuoyRadiusHits              int                      `json:"buoy_radius_hits"`
	CycloneGeofenceTransitions  []geo.GeofenceTransition `json:"cyclone_geofence_transitions"`
	TDAVortexSimplices          int                      `json:"tda_vortex_simplices"`
	TDAVortexMaxH1Lifetime      float64                  `json:"tda_vortex_max_h1_lifetime"`
	TDABettiNumbers             []int                    `json:"tda_betti_numbers"`
	WaveletReconstructionMaxErr float64                  `json:"wavelet_reconstruction_max_err"`
	SatelliteAlbedoPHashHex     string                   `json:"satellite_albedo_phash_hex"`
	TSDBActiveSeries            int                      `json:"tsdb_active_series"`
	TSDBSensorRatePerSec        float64                  `json:"tsdb_sensor_rate_per_sec"`
	ImportMapCSPHash            string                   `json:"import_map_csp_hash"`
}

// ClimateObservatoryEngine coordinates all 8 standalone primitives for Planetary Climate & Earth Observation.
type ClimateObservatoryEngine struct {
	ObservatoryID string
}

// NewClimateObservatoryEngine constructs a new Planetary Climate & Earth-Observation Engine.
func NewClimateObservatoryEngine() *ClimateObservatoryEngine {
	return &ClimateObservatoryEngine{
		ObservatoryID: "RAWGO-EARTH-CLIMATE-OBSERVATORY-v2026.11",
	}
}

// RunAudit executes the end-to-end Planetary Climate & Earth-Observation verification workflow.
func (e *ClimateObservatoryEngine) RunAudit() (ClimateEarthAuditReport, error) {
	// 1. Adaptive Dormand-Prince RK45 Lorenz-63 Atmospheric Convection & Symplectic Gravity-Wave Oscillator (`primitives/ode`)
	sigma, rho, beta := 10.0, 28.0, 8.0/3.0
	lorenzRHS := func(t float64, y []float64) []float64 {
		return []float64{
			sigma * (y[1] - y[0]),
			y[0]*(rho-y[2]) - y[1],
			y[0]*y[1] - beta*y[2],
		}
	}
	rkRes := ode.IntegrateDormandPrinceRK45(lorenzRHS, 0.0, 1.5, []float64{1.0, 1.0, 1.0}, ode.RK45Options{
		InitialStep: 0.01,
		MinStep:     1e-6,
		MaxStep:     0.05,
		RelTol:      1e-7,
		AbsTol:      1e-9,
	})

	// Internal atmospheric buoyancy oscillation d2z/dt2 = -N^2 * z (Brunt-Vaisala frequency N = 2.0)
	ham := ode.HarmonicOscillatorSystem(1.0, 4.0)
	verletRes := ode.IntegrateSymplecticVerlet(ham, []float64{1.0}, []float64{0.0}, 0.005, 400)

	// 2. Stochastic Climate Forcing: Ornstein-Uhlenbeck Sea-Surface Temperature Anomaly & Milstein SDE (`primitives/sde`)
	ouParams := sde.OrnsteinUhlenbeckParams{
		Theta: 1.8,  // mean-reversion speed
		Mu:    1.15, // long-term equilibrium anomaly (+1.15 C)
		Sigma: 0.35, // radiative forcing volatility
	}
	ouMean, ouVar, err := sde.OrnsteinUhlenbeckMoments(ouParams, 1.65, 2.0)
	if err != nil {
		return ClimateEarthAuditReport{}, fmt.Errorf("sde ou moments: %w", err)
	}
	dW, err := sde.GenerateBrownianIncrements(200, 0.01, 20261109)
	if err != nil {
		return ClimateEarthAuditReport{}, err
	}
	milsteinPath, err := sde.IntegrateMilstein(
		1.65,
		0.01,
		dW,
		func(t, x float64) float64 { return ouParams.Theta * (ouParams.Mu - x) },
		func(t, x float64) float64 { return 0.15 + 0.05*x },
		func(t, x float64) float64 { return 0.05 },
	)
	if err != nil {
		return ClimateEarthAuditReport{}, fmt.Errorf("sde milstein: %w", err)
	}

	// 3. WGS84 Ellipsoidal Geodesics, S2 Hilbert Cells, 2D R-Tree & Cyclone Hazard Geofence (`primitives/geo`)
	miami := geo.Point{Lat: 25.7617, Lon: -80.1918}
	cycloneEye := geo.Point{Lat: 25.7740, Lon: -80.1300}
	bermuda := geo.Point{Lat: 32.3078, Lon: -64.7505}

	geoEng := geo.NewEngine()
	_ = geoEng.Tree.Upsert(geo.SpatialItem{ID: "buoy-noaa-41009", Point: miami})
	_ = geoEng.Tree.Upsert(geo.SpatialItem{ID: "buoy-noaa-41010", Point: cycloneEye})
	_ = geoEng.Tree.Upsert(geo.SpatialItem{ID: "buoy-atlantic-east", Point: bermuda})

	if err := geoEng.RegisterGeofence(geo.Geofence{
		ID:           "gf-cyclone-eyewall",
		Name:         "Category-4 Cyclone Eyewall Hazard Zone",
		Kind:         "circle",
		Center:       cycloneEye,
		RadiusMeters: 15_000.0,
	}); err != nil {
		return ClimateEarthAuditReport{}, err
	}

	var transitions []geo.GeofenceTransition
	tr1, _ := geoEng.TrackPosition("saildrone-sd-1045", bermuda, "", nil)
	transitions = append(transitions, tr1...)
	tr2, _ := geoEng.TrackPosition("saildrone-sd-1045", cycloneEye, "", nil)
	transitions = append(transitions, tr2...)
	tr3, _ := geoEng.TrackPosition("saildrone-sd-1045", bermuda, "", nil)
	transitions = append(transitions, tr3...)

	buoyHits := geoEng.Tree.SearchRadius(cycloneEye, 25_000.0, true)

	// 4. Vietoris-Rips Persistent Homology Cyclonic Vortex Ring Detection (`primitives/tda`)
	vortexRing := make([][]float64, 12)
	for i := 0; i < 12; i++ {
		theta := 2.0 * math.Pi * float64(i) / 12.0
		vortexRing[i] = []float64{math.Cos(theta), math.Sin(theta)}
	}
	tdaSummary, err := tda.ComputePersistentHomology(vortexRing, 1, 1.8)
	if err != nil {
		return ClimateEarthAuditReport{}, fmt.Errorf("tda homology: %w", err)
	}
	betti := tda.BettiNumbersAtScale(tdaSummary.Intervals, 0.75, 1)

	// 5. Daubechies D4 Multi-Resolution Satellite Radiance Wavelet & 64-Bit Albedo Perceptual Hash (`primitives/wavelet`)
	radianceSignal := make([]float64, 64)
	for i := range radianceSignal {
		radianceSignal[i] = 240.0 + 18.0*math.Sin(2.0*math.Pi*float64(i)/16.0) + 4.5*math.Cos(2.0*math.Pi*float64(i)/8.0)
	}
	d4Coeffs, err := wavelet.DaubechiesD4DWT(radianceSignal)
	if err != nil {
		return ClimateEarthAuditReport{}, err
	}
	d4Restored, err := wavelet.DaubechiesD4IDWT(d4Coeffs)
	if err != nil {
		return ClimateEarthAuditReport{}, err
	}
	maxWaveletErr := 0.0
	for i := range radianceSignal {
		if d := math.Abs(radianceSignal[i] - d4Restored[i]); d > maxWaveletErr {
			maxWaveletErr = d
		}
	}

	albedoGrid := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		albedoGrid[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			albedoGrid[r][c] = 0.30 + 0.05*float64(r) + 0.03*float64(c)
		}
	}
	albedoHash, err := wavelet.ComputePerceptualHash64(albedoGrid)
	if err != nil {
		return ClimateEarthAuditReport{}, err
	}

	// 6. Gorilla Time-Series Sensor Ingestion & PromQL Rate Evaluation (`primitives/tsdb`)
	tsEngine := tsdb.NewEngine()
	baseTS := int64(1762700000000)
	for i := int64(0); i <= 6; i++ {
		if err := tsEngine.Ingest(
			"planetary_lidar_scans_total",
			map[string]string{"satellite": "sentinel-6b", "band": "ku-altimeter"},
			baseTS+i*10_000,
			float64(i*240),
		); err != nil {
			return ClimateEarthAuditReport{}, err
		}
	}
	tsEngine.FlushChunks()
	rateVec, err := tsEngine.QueryInstant(`rate(planetary_lidar_scans_total{satellite="sentinel-6b"}[1m])`, baseTS+60_000)
	if err != nil || len(rateVec) == 0 {
		return ClimateEarthAuditReport{}, fmt.Errorf("tsdb query instant failed: %v", err)
	}

	termState := rkRes.Points[len(rkRes.Points)-1].Y
	return ClimateEarthAuditReport{
		ObservatoryID:               e.ObservatoryID,
		LorenzRK45Steps:             rkRes.StepsAccepted,
		LorenzTerminalState:         termState,
		GravityWaveEnergyDrift:      verletRes.MaxEnergyDrift,
		OUMeanAnomalyDegC:           ouMean,
		OUVarianceDegC2:             ouVar,
		MilsteinTerminalAnomalyDegC: milsteinPath[len(milsteinPath)-1],
		GeodesicVincentyMeters:      geo.VincentyMeters(miami, bermuda),
		EyeWallGeohash:              geo.EncodeGeohash(cycloneEye.Lat, cycloneEye.Lon, 9),
		EyeWallS2CellToken:          geo.PointToCellID(cycloneEye, 16).Token(),
		BuoyRadiusHits:              len(buoyHits),
		CycloneGeofenceTransitions:  transitions,
		TDAVortexSimplices:          tdaSummary.NumSimplices,
		TDAVortexMaxH1Lifetime:      tdaSummary.MaxH1Lifetime,
		TDABettiNumbers:             betti,
		WaveletReconstructionMaxErr: maxWaveletErr,
		SatelliteAlbedoPHashHex:     fmt.Sprintf("0x%016x", albedoHash),
		TSDBActiveSeries:            len(rateVec),
		TSDBSensorRatePerSec:        rateVec[0].Value,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler mounts the Planetary Climate & Earth-Observation SSR dashboard and JSON endpoints.
func (e *ClimateObservatoryEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":         "ok",
			"service":        "sovereign-climate-earth",
			"observatory_id": e.ObservatoryID,
		})
	})

	r.Get("/api/climate/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cspHash := view.FrontendImportMapCSPHash("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' '%s'; style-src 'self' 'unsafe-inline'", cspHash))
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Planetary Climate, Numerical Weather ODE/SDE, TDA Vortex &amp; Wavelet Earth Observatory</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #061018; color: #e2e8f0; margin: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1.25rem; }
    .card { background: #0f1f2e; border: 1px solid #1e3a52; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; background: #0369a1; color: #bae6fd; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    code { color: #38bdf8; }
  </style>
</head>
<body>
  <h1>Planetary Climate &amp; Earth-Observation Platform</h1>
  <p><span class="badge">RK45 + Milstein SDE + TDA + Geo</span> Observatory: <code>%s</code> | Eyewall Geohash: <code>%s</code> (S2: <code>%s</code>)</p>
  <div class="grid">
    <section class="card">
      <h2>Lorenz-63 RK45 &amp; Ornstein-Uhlenbeck SDE</h2>
      <p>RK45 Accepted Steps: <code>%d</code> | Gravity-Wave Drift: <code>%.2e</code></p>
      <p>OU Mean Anomaly: <code>+%.3f &deg;C</code> | Milstein Terminal: <code>+%.3f &deg;C</code></p>
    </section>
    <section class="card">
      <h2>Vietoris-Rips TDA Vortex &amp; Spatial R-Tree</h2>
      <p>Cyclonic Vortex H1 Lifetime: <code>%.4f</code> (Betti: <code>%v</code>)</p>
      <p>Vincenty Geodesic (Miami&rarr;Bermuda): <code>%.1f km</code> | Geofence Events: <code>%d</code></p>
    </section>
    <section class="card">
      <h2>Daubechies D4 Wavelet &amp; Gorilla TSDB</h2>
      <p>D4 Reconstruction Error: <code>%.2e</code> | Albedo pHash: <code>%s</code></p>
      <p>Lidar Scan Rate: <code>%.1f scans/sec</code> (%d active series)</p>
    </section>
  </div>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			html.EscapeString(rep.ObservatoryID),
			html.EscapeString(rep.EyeWallGeohash),
			html.EscapeString(rep.EyeWallS2CellToken),
			rep.LorenzRK45Steps,
			rep.GravityWaveEnergyDrift,
			rep.OUMeanAnomalyDegC,
			rep.MilsteinTerminalAnomalyDegC,
			rep.TDAVortexMaxH1Lifetime,
			rep.TDABettiNumbers,
			rep.GeodesicVincentyMeters/1000.0,
			len(rep.CycloneGeofenceTransitions),
			rep.WaveletReconstructionMaxErr,
			html.EscapeString(rep.SatelliteAlbedoPHashHex),
			rep.TSDBSensorRatePerSec,
			rep.TSDBActiveSeries,
		)
	})

	r.MustCompile()
	return r
}

func main() {
	eng := NewClimateObservatoryEngine()
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		fmt.Printf("sovereign-climate-earth listening on %s\n", addr)
		if err := http.ListenAndServe(addr, eng.NewHTTPHandler()); err != nil {
			panic(err)
		}
		return
	}
	rep, err := eng.RunAudit()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
