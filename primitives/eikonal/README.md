# `github.com/ericsonweah/rawgo/primitives/eikonal` (`v0.2.0`)

Zero-dependency standalone Hamilton–Jacobi PDE & Fast Marching / Fast Sweeping primitive:

- **James Sethian Fast Marching Method (`FMM`) & Level-Set Eikonal PDE (`v0.1.0`)**: $|\nabla T(\mathbf{x})|\,F(\mathbf{x}) = 1$ using the Rouy–Tourin / Osher–Sethian upwind Godunov quadratic discretization, binary min-heap narrow-band propagation, geodesic ray backtracking, and exact upwind PDE residual verification.
- **Viscosity Hamilton–Jacobi–Bellman (`HJB`) Optimal Control & 2-Player Zero-Sum Hamilton–Jacobi–Isaacs (`HJI`) Reach-Avoid PDEs (`v0.2.0`)**:
  - `SolveViscosityHJB2D`: 4-order alternating Zhao Gauss–Seidel Fast Sweeping over a Crandall–Lions monotone Kushner–Dupuis / Godunov upwind Bellman discretization with wind/drift vector fields, obstacles, machine-precision upwind PDE residual verification, optimal feedback synthesis, and closed-loop trajectory rollout.
  - `SolveIsaacsReachAvoid2D`: 2-player zero-sum differential game reach-avoid solver certifying the Isaacs minimax saddle condition $|\min_u \max_d H - \max_d \min_u H| < 10^{-12}$ and robust arrival dominance $V_{\text{Isaacs}} \ge V_{\text{nominal}}$.
