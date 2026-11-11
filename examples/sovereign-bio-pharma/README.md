# Sovereign Computational Drug Discovery, Gröbner Pharmacophore & Federated Clinical Trial Studio (`examples/sovereign-bio-pharma`)

Flagship #24 uniting **8 standalone RawGo primitives** for molecular dynamics, symbolic pharmacophore geometry, entropic optimal transport, CRISPR genomics, and differentially private clinical trials:

1. **`rawgo.local/primitives/ode`**: Symplectic Velocity-Verlet molecular harmonic bond integration (`IntegrateSymplecticVerlet`) & unconditionally $L$-stable stiff Backward-Euler enzyme kinetics (`IntegrateBackwardEuler`).
2. **`rawgo.local/primitives/cas`**: Buchberger's algorithm for canonical monic Reduced Gröbner Bases (`ComputeReducedGroebnerBasis`) and polynomial ideal membership (`IdealContains`) solving 3D pharmacophore distance-geometry constraints.
3. **`rawgo.local/primitives/ot`**: Sinkhorn-Knopp entropic Optimal Transport ligand-receptor charge alignment (`SinkhornOptimalTransport`) & Iterative Bregman Projection Wasserstein barycenters (`WassersteinBarycenter`).
4. **`rawgo.local/primitives/fmindex`**: Burrows-Wheeler Transform (`BWT`) + Ferragina-Manzini (`FMIndex`) $O(|P|)$ CRISPR guide lookup (`Count`, `Locate`) & Myers 64-bit bit-parallel off-target variant search (`FuzzySearchMyers`).
5. **`rawgo.local/primitives/roaring`**: 3-container compressed Roaring Bitmaps (`Bitmap`, `And`, `Cardinality`) intersecting multi-biomarker (`KRAS-G12C` $\cap$ `PD-L1+`) responder cohorts.
6. **`rawgo.local/primitives/privacy`**: $(\varepsilon,\delta)$-Differential Privacy `BudgetAccountant`, $k$-anonymity/$\ell$-diversity clinical trial anonymizer (`AnonymizeDataset`), and DP Federated Averaging (`FedAvgCoordinator`).
7. **`rawgo.local/primitives/router`** & **`rawgo.local/primitives/view`**: Server-rendered Bio-Pharma Discovery Studio (`GET /`), JSON audit (`GET /api/biopharma/audit`), and live CRISPR target screening (`POST /api/biopharma/screen`).

## Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
