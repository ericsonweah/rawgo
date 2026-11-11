# Flagship #37 — Sovereign Subsea Optical & Low-Earth-Orbit (LEO) Backbone Planner, Edmonds-Lawler Matroid Intersection, Submodular Ground-Station Placement & Timed Automata Handover (`examples/sovereign-subsea-backbone`)

A 100% zero-third-party-dependency global subsea optical cable and LEO inter-satellite link (ISL) topology synthesis, gateway placement, and wavelength handover verification platform:

- **Edmonds-Lawler Graphic $\cap$ Partition Matroid Intersection & Rado-Edmonds Greedy (`primitives/matroid`, `primitives/graph`)**: Synthesizes a cycle-free 6-continent spanning tree (`Rank = 5`) subject to strict per-consortium anti-monopoly quotas ($\le 2$ cables per consortium) via shortest augmenting-path matroid intersection (`IntersectGraphicAndPartitionMatroids` and `ComputeDiversifiedSpanningBackbone`), alongside Rado-Edmonds maximum-capacity spanning tree optimization (`SolveRadoEdmondsGreedy`) and Nemhauser-Wolsey-Fisher $(1 - 1/e)$ monotone submodular LEO ground-station coverage maximization (`MaximizeSubmodularCoverage`).
- **Alur-Dill Timed Automata Optical Handover (`primitives/timedauto`)**: Verifies real-time subsea shunt-fault detection and coherent optical LEO laser-link bypass locking within hard millisecond clock invariants (`VerifyTimedReachability`).
- **Peaks-Over-Threshold GPD Repeater Jitter Audit (`primitives/evt`)**: Computes 99% Generalized Pareto Expected Shortfall across trans-oceanic EDFA optical amplifier jitter exceedances (`FitPeaksOverThresholdGPD`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
