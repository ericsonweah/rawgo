# `github.com/ericsonweah/rawgo/primitives/control`

Zero-dependency Control Theory, Discrete-Time Kalman Filter (Joseph-Form Covariance), Infinite-Horizon Linear-Quadratic Regulator (`LQR` Discrete Algebraic Riccati Equation `DARE`), and Anti-Windup PID Controller:
- **Discrete-Time Kalman Filter (`KalmanFilter`)**: `Predict` and `Update` with Joseph-form stabilized covariance $P = (I-KH)P(I-KH)^T + KRK^T$.
- **Discrete Algebraic Riccati Equation & LQR (`SolveDiscreteLQR`)**: Fixed-point Riccati solver returning $P^*$ and optimal feedback gain $K = (R + B^T P B)^{-1} B^T P A$.
- **PID Controller & Ziegler-Nichols Auto-Tuning (`PIDController`, `ZieglerNicholsPID`)**: Actuator clamping, integral anti-windup, and derivative filtering.
