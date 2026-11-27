# Planetary Climate, Numerical Weather ODE/SDE, Spatial R-Tree, TDA Vortex & Wavelet Earth-Observation Platform (`examples/sovereign-climate-earth`)

`sovereign-climate-earth` is Flagship Application #21 in the RawGo ecosystem, uniting **8 standalone RawGo primitives** (`primitives/ode`, `primitives/sde`, `primitives/geo`, `primitives/tda`, `primitives/wavelet`, `primitives/tsdb`, `primitives/router`, and `primitives/view`) into a zero-third-party-dependency planetary climate modeling, cyclone hazard geofencing, topological vortex detection, and satellite telemetry platform.

## Capabilities Demonstrated

1. **Adaptive Dormand-Prince RK45 Lorenz-63 Convection & Symplectic Verlet Gravity Waves (`primitives/ode`)**:
   - Integrates the chaotic 3D Lorenz-63 atmospheric convection system with embedded 4th/5th-order step-size control and preserves Hamiltonian energy invariants across internal buoyancy oscillations via Symplectic Velocity-Verlet.
2. **Ornstein-Uhlenbeck Sea-Surface Temperature Anomaly & Milstein Strong-Order-1.0 SDE (`primitives/sde`)**:
   - Computes analytical mean and variance for mean-reverting sea-surface temperature anomalies and integrates state-dependent radiative forcing volatility using Milstein's Itô-Taylor correction.
3. **WGS84 Vincenty Geodesics, S2 Hilbert Cells, 2D R-Tree & Cyclone Eyewall Geofencing (`primitives/geo`)**:
   - Computes ellipsoidal Vincenty distances (`Miami -> Bermuda`), indexes ocean buoys in a 2D R-Tree, and tracks autonomous Saildrone `enter`/`exit` transitions across a Category-4 cyclone eyewall hazard geofence.
4. **Vietoris-Rips Persistent Homology Cyclonic Vortex Detection (`primitives/tda`)**:
   - Builds a Vietoris-Rips filtration over low-pressure barometric point clouds and verifies topological 1-cycles ($\beta_1 = 1$) corresponding to closed cyclonic circulation.
5. **Daubechies D4 Multi-Resolution Satellite Radiance Wavelet & Gorilla TSDB (`primitives/wavelet`, `primitives/tsdb`)**:
   - Decomposes and reconstructs 64-sample satellite radiance profiles to machine precision, computes 64-bit DCT perceptual hashes over 8x8 surface albedo grids, and evaluates PromQL `rate()` over Gorilla-compressed altimeter time series.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
