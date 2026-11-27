# Sovereign 2D Hyperbolic Seismic & Acoustic Metamaterial Wave Propagation Lab, Leapfrog FDTD Solver, Mur Absorbing Boundaries, DSP Waveguide Bridge, 2D P1 Galerkin FEM & PELT P-Wave Arrival Radar

Flagship #62 in the RawGo ecosystem, uniting 7 zero-dependency primitives:
- `primitives/waveeq`: 2D Second-Order Hyperbolic Wave Equation ($u_{tt} = c^2 \nabla^2 u - \gamma u_t$) Staggered Leapfrog FDTD Solver with CFL stability verification, exact standing-eigenmode $L^2$ error, and Mur first-order absorbing radiation boundaries.
- `primitives/dsp`: 1D Staggered Leapfrog Acoustic Waveguide FDTD Impulse Response Bridge with exact discrete energy conservation.
- `primitives/fem`: 2D P1 Linear Triangular Galerkin Finite Element Solver for static crustal overburden stress fields.
- `primitives/changepoint`: PELT exact $O(N)$ dynamic programming, Adams-MacKay BOCPD, and Page's CUSUM for seismic P-wave and S-wave arrival picking.
- `primitives/live`: Exosphere v0.8 server-authoritative `LiveHistory[T]` Undo/Redo stack, `ViewTransitionAttrs`, and `IntersectAttrs`, Stratosphere v0.7 SVG sparklines and `LiveDataGrid`, and Zenith v0.4 WCAG 2.2 AA auditor.
- `primitives/router` & `primitives/view`: Zero-dependency HTTP routing and CSP-hashed ES Module Import Maps.
