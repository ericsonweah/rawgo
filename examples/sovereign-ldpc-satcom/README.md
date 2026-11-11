# Sovereign Deep-Space Optical LDPC Belief-Propagation, Arithmetic Coding & Stiff BDF Studio (Flagship #126 — 126 Sovereign Flagship Applications Exobase v1.0 Wave)

Unites eight standalone zero-dependency RawGo primitives:
- `primitives/ldpc` — Robert Gallager (1962) systematic $\mathrm{GF}(2)$ LDPC generator, Tanner girth-6 audit, iterative `LLR` `Sum-Product` belief propagation, and $2^k$ ML coset verification.
- `primitives/fountain` — `DecodeLDPCGallagerSumProduct` companion bridge cross-verifier.
- `primitives/arithcode` — Fenwick-tree adaptive arithmetic coding & 64-bit byte-aligned `rANS` entropy compression.
- `primitives/voronoi` — Stuart Lloyd Centroidal Voronoi Tessellation (`CVT`) & Robin Sibson $C^1$ natural-neighbor stolen-area interpolation.
- `primitives/bdf` — C. William Gear variable-step stiff Backward Differentiation Formulas (`BDF1`–`BDF5`) on Robertson autocatalytic kinetics.
- `primitives/live` (**Exobase v1.0**), `primitives/router`, and `primitives/view`.

```sh
GOWORK=off GOPROXY=off go test -race -v .
```
