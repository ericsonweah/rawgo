# `github.com/ericsonweah/rawgo/primitives/rk45`

Zero-dependency **Dormand-Prince `DOPRI5(4)` Adaptive Runge-Kutta-Fehlberg Embedded 5th/4th-Order ODE Integrator, `FSAL` (First-Same-As-Last) Step-Size PI Controller, Dense Quartic Hermite Interpolation & Local Truncation Error Verifier** primitive for the RawGo ecosystem.

## Mathematical & Algorithmic Foundations

1. **Embedded 7-Stage Dormand-Prince `DOPRI5(4)` Tableau (Dormand & Prince 1980)**:
   - Advances $y' = f(t, y)$ using the 5th-order solution $y_{n+1}$ while estimating scaled local truncation error against the embedded 4th-order pair $\hat{y}_{n+1}$ via $e_s = b_s - b_s^*$.
2. **`FSAL` (First-Same-As-Last) & Gustafsson Step-Size PI Controller (Hairer, Nørsett & Wanner 1993)**:
   - Exploits $a_{7,j} = b_j$ and $c_7 = 1$ so $k_7 = f(t_{n+1}, y_{n+1})$ becomes $k_1$ of the subsequent step with zero extra RHS evaluations (`FunctionEvaluations == 1 + 6 * TotalAttemptedSteps`).
   - Controls step size via the Gustafsson PI filter $h_{n+1} = h_n \cdot 0.9 \, \text{err}_n^{-\alpha} \text{err}_{n-1}^{\beta}$ ($\alpha = 0.17, \beta = 0.04$) with post-rejection step-growth clamping.
3. **Continuous 4th-Order Quartic Hermite-DOPRI5 Dense Output**:
   - Constructs a $C^1$-continuous quartic polynomial $u(\theta) = r_1 + \theta(r_2 + (1-\theta)(r_3 + \theta(r_4 + (1-\theta)r_5)))$ on every accepted step $\theta = (\tau - t_n)/h_n \in [0, 1]$ using zero extra RHS evaluations.
