# Sovereign Nuclear Fusion Tokamak, MHD Plasma Control & Safety Interlock Platform (`examples/sovereign-fusion-reactor`)

**Flagship Application #29** in the RawGo ecosystem: a zero-third-party-dependency Nuclear Fusion Tokamak plasma burning simulator, Discrete LQR & Joseph-form Kalman vertical displacement controller, Cooley-Tukey FFT Mirnov tearing-mode spectrometer, Vietoris-Rips TDA magnetic flux topology analyzer, Metric Temporal Logic (MTL) Lawson ignition verifier, and Karp-Miller Petri-Net superconducting magnet quench interlock platform.

## Composed RawGo Standalone Primitives

1. **`primitives/ode`**: Adaptive Dormand-Prince 5(4) (`IntegrateDormandPrinceRK45`) integration of coupled Deuterium-Tritium ion temperature, alpha-particle ash density, and thermal energy ODEs.
2. **`primitives/control`**: Infinite-horizon Discrete Algebraic Riccati Equation (`SolveDiscreteLQR`) active feedback coil controller coupled with a Joseph-form stabilized `KalmanFilter` for Vertical Displacement Event (VDE) suppression.
3. **`primitives/dsp`**: Radix-2 Cooley-Tukey FFT and Hann-windowed Welch periodogram (`ComputePeriodogram`) isolating the 128 Hz $m=2, n=1$ Neoclassical Tearing Mode (NTM) on Mirnov magnetic pickup coils.
4. **`primitives/tda`**: Vietoris-Rips filtration and $\mathbb{Z}_2$ persistent homology (`ComputePersistentHomology`, `BettiNumbersAtScale`) detecting closed magnetic flux loops in Poincaré puncture clouds.
5. **`primitives/mtl`**: Continuous quantitative robustness (`EvaluateMTLRobustness`) verifying the Lawson ignition envelope $\square_{[0, 4.0]} (T_{\text{keV}} \ge 10.0 \wedge \text{TripleIdx} \ge 350.0)$.
6. **`primitives/vass`**: Karp-Miller $\omega$-coverability tree (`AnalyzeKarpMiller`) proving mutual exclusion between Massive Gas Injection (`MGIValveOpen`) and high-power Neutral Beam Injection (`NBIBeamArmed`) during magnet quench recovery.
7. **`primitives/router` + `primitives/view`**: Tokamak control room HTML dashboard (`/`) and JSON telemetry API (`/api/v1/fusion/report`, `/healthz`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
