# RawGo Flagship Application — Autonomous Deep-Space Network, Fountain Coding & Symplectic Astrodynamics Platform (`examples/sovereign-space-dsn`)

`examples/sovereign-space-dsn` is a 100% zero-third-party-dependency flagship reference application uniting **9 standalone RawGo primitives**:

1. **Symplectic Velocity-Verlet & Adaptive Dormand-Prince `RK45` Astrodynamics (`primitives/ode`)**: Integrates a conservative 2-body Keplerian Hamiltonian with 2nd-order symplectic Velocity-Verlet (`IntegrateSymplecticVerlet`, energy drift $< 10^{-5}$) and adaptive 5(4) Dormand-Prince (`IntegrateDormandPrinceRK45`).
2. **Rateless Luby Transform (`LT`) Fountain Downlink & Hamming(7,4) FEC (`primitives/fountain`)**: Encodes Europa SAR radar swath telemetry into rateless Robust-Soliton droplets (`NewLTEncoder`), recovers 100% of blocks across 25% solar-scintillation packet erasure via iterative peeling + $\text{GF}(2)$ Gaussian elimination (`NewLTDecoder`), and corrects cosmic-ray single-event upsets via `Hamming74DecodeWithSyndrome`.
3. **Min-Plus Network Calculus Delay-Tolerant Bundle Bounds & WFQ (`primitives/netcalc`)**: Proves Pay-Bursts-Only-Once (`ComparePayBurstsOnlyOnce`) end-to-end delay bounds across a 3-hop interplanetary relay (Europa $\to$ Mars $\to$ Lunar Gateway $\to$ Goldstone DSS-14) and schedules emergency telecommands ahead of bulk science frames via `WFQScheduler`.
4. **Cooley-Tukey Radix-2 FFT Periodogram (`primitives/dsp`)**: Extracts the dominant $128\text{ Hz}$ Ka-band Doppler carrier peak using Hann-windowed spectral periodograms (`ComputePeriodogram`).
5. **Joseph-Form Kalman Filter & Infinite-Horizon LQR Station-Keeping (`primitives/control`)**: Solves the Discrete Algebraic Riccati Equation (`SolveDiscreteLQR`) and tracks radial velocity via Joseph-form covariance updates (`KalmanFilter`).
6. **Post-Quantum Module-LWE (`ML-KEM`) & Lattice Signatures (`primitives/pqc`)**: Establishes a quantum-resistant Fujisaki-Okamoto shared secret (`Encapsulate`/`Decapsulate`) and signs deep-space delta-$v$ burn telecommands (`Sign`/`Verify`).
7. **3f+1 PBFT Ground Station Quorum (`primitives/bft`)**: Finalizes uplink telecommands across Goldstone, Canberra, Madrid, and Robledo ground stations with $2f+1$ Prepare and Commit Quorum Certificates.
8. **Radix HTTP Router & Native ESM Import-Map Console (`primitives/router`, `primitives/view`)**: Serves `/api/space-dsn/summary` and `/spacecraft/{probeID}/telemetry`.

## Verification

```bash
cd examples/sovereign-space-dsn
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
