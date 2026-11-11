# Sovereign Inertial-Optical Satellite Navigation & Submarine Gravity Gradiometry, Rauch-Tung-Striebel (RTS) Smoother, Julier-Uhlmann UKF & MDL Trajectory Lab

`examples/sovereign-inertial-navigation` is a zero-third-party-dependency flagship application uniting **7 standalone RawGo primitives** (`primitives/kalmansmooth`, `primitives/tsdb`, `primitives/kolmogorov`, `primitives/copula`, `primitives/ergodic`, `primitives/router`, `primitives/view`).

## Capabilities Demonstrated
1. **Rauch-Tung-Striebel (RTS) Fixed-Interval Smoother & Julier-Uhlmann UKF (`primitives/kalmansmooth` + `primitives/tsdb`)**: Runs a forward Joseph-form constant-velocity Kalman filter and backward RTS smoother (`RunRTSSmoother2D`) across a 16-epoch LEO trajectory containing a 3-epoch GNSS blackout (`NaN` measurements), interpolating across the blackout and reducing posterior position variance by `> 60%`, plus Julier-Uhlmann sigma-point updates (`UKFScalarNonlinearStep`) and 1D gyro-bias RTS smoothing (`SmoothTimeSeriesRTS1D`).
2. **Rissanen's Minimum Description Length Gravity Model Selection (`primitives/kolmogorov`)**: Automatically selects the true quadratic (`OptimalDegree = 2`) gravity-gradient polynomial order via two-part MDL (`SelectPolynomialOrderMDL`).
3. **Star-Tracker Copula Tail Risk & Ionospheric Scintillation Ergodicity (`primitives/copula` + `primitives/ergodic`)**: Quantifies attitude-jitter tail risk (`FitArchimedeanAndGaussianCopulas`) and Markov scintillation mixing (`AnalyzeMarkovChainErgodicity`).

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
