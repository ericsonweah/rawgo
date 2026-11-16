# github.com/ericsonweah/rawgo/primitives/lbm

Zero-dependency standalone 2D Lattice Boltzmann Method (`D2Q9`) computational fluid dynamics (`CFD`) primitive (`v0.2.0`) implementing **Bhatnagar–Gross–Krook (`BGK`)** and **Lallemand–Luo $9 \times 9$ Gram–Schmidt Multi-Relaxation-Time (`MRT`)** incompressible Navier–Stokes collision operators, **Zou–He Non-Equilibrium Velocity & Pressure Boundaries**, **Half-Way Bounce-Back Solid Obstacles**, and **Momentum-Exchange Hydrodynamic Force Integration**.

## Capabilities

### `v0.2.0` — `D2Q9` `MRT` Navier–Stokes, Zou–He BCs & Canonical CFD Benchmarks
- **Lallemand–Luo $9 \times 9$ Moment-Space `MRT` Collision (`CollideD2Q9MRT`)**: Orthogonal Gram–Schmidt transformation $M = [\rho, e, \epsilon, j_x, q_x, j_y, q_y, p_{xx}, p_{xy}]^\top$ with independent bulk/acoustic ($s_e$), checkerboard energy-square ($s_\epsilon$), energy-flux ($s_q$), and kinematic shear ($s_\nu = 1/\tau$, $\nu = c_s^2(\tau - \frac{1}{2})$, $c_s^2 = \frac{1}{3}$) relaxation rates plus second-order Guo forcing.
- **Zou–He Exact Non-Equilibrium Boundary Conditions**: `ZouHeWestVelocityBC`, `ZouHeEastPressureBC`, `ZouHeNorthVelocityBC`, and `ZouHeSouthVelocityBC` enforcing exact density and momentum moments at open inlets, constant-pressure outlets, and moving walls.
- **Plane Poiseuille Channel Flow (`SimulateD2Q9PoiseuilleChannel`)**: Recovers the exact Navier–Stokes parabolic profile $u_x(y) = \frac{4 U_{\max}}{H^2} y(H - y)$ to $< 10^{-3}$ relative $L_2$ error under both Zou–He inlet/outlet and periodic body-force driving.
- **2D Lid-Driven Cavity (`SimulateD2Q9LidDrivenCavity`)**: Mass-conserving moving-lid bounce-back (`RelativeMassError < 1e-12`) matching **Ghia, Ghia & Shin (1982)** primary vortex center and centerline $u_x(0.5, y)/U_{\text{lid}}, u_y(x, 0.5)/U_{\text{lid}}$ profiles at $Re = 100$.
- **Flow Past Circular Cylinder (`SimulateD2Q9CylinderObstacle`)**: Computes hydrodynamic drag ($C_D$) and lift ($C_L$) via **Momentum-Exchange** across solid boundary links and maintains unconditional `MRT` stability in high-$Re$ ($\tau \to 0.505$) regimes where single-relaxation `BGK` exhibits checkerboard oscillations.

### `v0.1.0` — `D2Q9` `BGK` Porous Media & Vorticity Solver (`SimulateD2Q9`)
- **`SimulateD2Q9`**: Periodic/obstacle `BGK` fluid evolution with central-difference vorticity curl $\omega_z = \partial_x u_y - \partial_y u_x$ and Darcy permeability estimation.
