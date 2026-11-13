# RawGo Autonomous Aerospace, Spatial Radar & Post-Quantum Command Mesh (`examples/sovereign-aerospace`)

A flagship autonomous aerospace, spatial radar, and post-quantum satellite command-and-control reference application built on **RawGo** with **100% zero third-party dependencies**.

## Integrated Primitives & Architecture

1. **Cooley-Tukey Radix-2 FFT Doppler Periodogram & 2-State Constant-Velocity Kalman Trajectory Filter (`github.com/ericsonweah/rawgo/primitives/dsp`)**:
   - Extracts dominant radar Doppler frequency peaks via `ComputePeriodogram` and filters orbital trajectories via `NewKalmanFilter`.
2. **Hilbert R-Tree Spatial Index, Sutherland-Hodgman Airspace Clipping & Ear-Clipping Triangulation (`github.com/ericsonweah/rawgo/primitives/spatial`)**:
   - Indexes airspace sectors in a Guttman `RTree` (`NearestNeighbors`), computes 2D Hilbert curve indices (`XYToHilbertIndex`), clips flight corridors (`ClipPolygonSutherlandHodgman`, `PolygonArea`), and triangulates clipped airspace (`TriangulateEarClipping`).
3. **Post-Quantum Module-LWE (`ML-KEM`/`Kyber`-Style) Key Encapsulation & Lattice Signatures over QUIC 1-RTT (`github.com/ericsonweah/rawgo/primitives/pqc`, `github.com/ericsonweah/rawgo/primitives/quic`)**:
   - Performs Module-LWE key encapsulation (`GenerateKeyPair`, `Encapsulate`, `Decapsulate`) and Fiat-Shamir lattice command signing (`Sign`, `Verify`), transmitting orbital maneuver commands over AEAD-sealed QUIC 1-RTT stream frames (`SealPacket`, `Multiplexer.IngestPacket`) with RFC 9002 congestion control.
4. **Branch-and-Bound MILP, AC-3/MRV CSP Frequency Allocation & Petri-Net Formal Flight-Control Verification (`github.com/ericsonweah/rawgo/primitives/solver`, `github.com/ericsonweah/rawgo/primitives/petri`, `github.com/ericsonweah/rawgo/primitives/bft`)**:
   - Optimizes satellite sensor tasking via `SolveMILP`, assigns conflict-free Ka/X/Optical relay frequencies via `SolveCSP` (`AddAllDifferent`), proves deadlock-freedom and single-active-pyro safety invariants via `petri.Net.Explore`, and finalizes orbital maneuver commands across 4 ground stations via 3f+1 PBFT (`bft.Engine`).
5. **NexosJS v0.2.0 Tactical Mission Console (`github.com/ericsonweah/rawgo/primitives/nexosjs`)**:
   - Serves `/sectors/:sectorId/{radar,trajectories,tasking}` with Nested Layouts (`root` -> `sector-shell`), Parallel Slots (`@sidebar`, `@telemetry-inspector`), Out-of-Order Streaming Suspense (`B2-hilbert-rtree-knn` flushing ahead of `B1-fft-kalman-petri`), RSC Flight Wire Protocol (`application/vnd.nexos.flight+x-ndjson`), and R1.49 Safe-Mode Epoch Recovery (`409 Conflict`).

## Verification

```bash
cd examples/sovereign-aerospace
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
