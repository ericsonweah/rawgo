# RawGo Flagship Application: Sovereign Quantum, Symbolic CAS & Scientific Discovery Lab (`examples/sovereign-quantum-lab`)

`examples/sovereign-quantum-lab` is a 100% zero-third-party-dependency quantum circuit simulation, computer algebra, and topological phase-space discovery platform uniting 7 RawGo primitives:

1. **`primitives/quantum`**: $2^n$-statevector quantum circuit simulator, Grover's $O(\sqrt{N})$ search amplifying target state $|23\rangle$ to $>99\%$ probability, Bell-state bipartite entanglement entropy ($1.0\text{ ebit}$), and CHSH inequality Tsirelson bound verification ($S = 2\sqrt{2} \approx 2.828427$).
2. **`primitives/cas`**: Symbolic AST differentiation (`Diff`), Taylor series expansion, and Buchberger's Reduced Gröbner Basis (`ComputeReducedGroebnerBasis`, `IdealContains`) for nonlinear polynomial systems over $\mathbb{Q}[x, y]$.
3. **`primitives/egraph`**: Tarjan Union-Find congruence closure and non-destructive Equality Saturation (`Saturate`, `ExtractOptimal`) reducing `(+ (* x 2) (- y y))` to `(<< x 1)`.
4. **`primitives/ode`**: Symplectic Velocity-Verlet Hamiltonian phase-space integration (`IntegrateSymplecticVerlet` with bounded energy drift $< 10^{-3}$) and unconditionally $L$-stable implicit Backward-Euler stiff ODE integration (`IntegrateBackwardEuler`).
5. **`primitives/tda`**: Filtered Vietoris-Rips simplicial complex persistent homology (`ComputePersistentHomology`, `BettiNumbersAtScale`) extracting topological invariants ($\beta_0 = 1, \beta_1 = 1$).
6. **`primitives/ot`**: Sinkhorn-Knopp entropic Optimal Transport (`SinkhornOptimalTransport`), Iterative Bregman Projection `WassersteinBarycenter`, and Riemannian `FisherRaoGeodesicDistance`.
7. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/labs/:labId/{quantum-circuits,symbolic-cas,topological-phase}`) with partial leaf layout diffing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
