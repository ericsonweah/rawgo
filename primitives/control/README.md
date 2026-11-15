# `github.com/ericsonweah/rawgo/primitives/control` (`v0.2.0`)

Zero-dependency Control Theory, Riccati / Sylvester Matrix Equations, and Zero-Sum Differential Game ($H_\infty$) Synthesis:
- **Discrete-Time Kalman Filter (`KalmanFilter`)**: `Predict` and `Update` with Joseph-form stabilized covariance $P = (I-KH)P(I-KH)^T + KRK^T$.
- **Discrete & Continuous LQR / Lyapunov / Bartels–Stewart Sylvester (`v0.1.0`)**: `SolveDiscreteLQR` (`DARE`), `SolveInfiniteHorizonLQRCARE` (Roberts Hamiltonian matrix sign iteration), `CertifyContinuousLyapunovStability`, and `SolveSylvesterBartelsStewart` (Real-Schur continuous & discrete Sylvester equations).
- **Continuous-Time $H_\infty$ & Zero-Sum Linear-Quadratic Differential Game Synthesis (`v0.2.0`)**:
  - `SolveHInfinityGameARE`: Solves the indefinite Generalized Algebraic Riccati Equation (`GARE`) $A^T X + X A + Q - X(B_1 R^{-1} B_1^T - \gamma^{-2} B_2 B_2^T) X = 0$ via scaled Hamiltonian sign iteration, certifying $Z^2 = I_{2n}$, $X \succeq 0$, worst-case Hurwitz stability $A - B_1 K_u + B_2 K_w$, and RK4 closed-loop minimax saddle optimality $J_\gamma(u^\star, w_{\text{sub}}) < J_\gamma(u^\star, w^\star) = x_0^T X x_0 < J_\gamma(u_{\text{sub}}, w^\star)$.
  - `SynthesizeOptimalHInfinityGamma`: Bounded Real Lemma Hamiltonian bisection computing the minimal stabilizing $L_2$-gain attenuation threshold $\gamma^\star$.
