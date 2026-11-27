# `github.com/ericsonweah/rawgo/primitives/kalmansmooth`

Zero-dependency Rauch-Tung-Striebel (`RTS`) Fixed-Interval Optimal Smoother, Julier-Uhlmann Unscented Kalman Filter (`UKF` $2n+1$ Sigma-Point Transform), and missing-observation window interpolation engine.

## Highlights

- **Rauch-Tung-Striebel (`RTS`) Fixed-Interval Smoother**: `RunRTSSmoother2D` executes a forward Joseph-form Kalman filter pass ($x_{k|k}, P_{k|k}$) over position-velocity kinematics (supporting `NaN` missing-observation gaps) followed by a backward Rauch-Tung-Striebel pass $G_k = P_{k|k} F^\top P_{k+1|k}^{-1}$, $x_{k|N} = x_{k|k} + G_k (x_{k+1|N} - x_{k+1|k})$, strictly reducing posterior MSE and trace covariance below the causal filter.
- **Unscented Kalman Filter (`UKF`) Sigma-Point Transform**: `UKFScalarNonlinearStep` propagates $2n+1$ scaled Julier-Uhlmann sigma points through nonlinear dynamics and measurement functions without Jacobian linearization.
