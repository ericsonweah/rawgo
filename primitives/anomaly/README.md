# `primitives/anomaly` — Zero-Dependency Time-Series Anomaly Detector, Holt-Winters Triple-Exponential Smoothing, Seasonal Hybrid ESD & CUSUM Change-Point Engine

`primitives/anomaly` provides a 100% pure-Go, zero-dependency streaming and batch time-series anomaly detection engine featuring Additive Holt-Winters triple-exponential smoothing (`HoltWinters`), Seasonal Hybrid Extreme Studentized Deviate (`DetectSeasonalESD`) using robust median/MAD decomposition, and two-sided Page-Hinkley / tabular `CUSUMDetector` regime change-point detection.

## Highlights

- **Holt-Winters Triple-Exponential Smoothing (`HoltWinters`)**: Models level $L_t$, trend $T_t$, and seasonal cycle $S_{t \bmod m}$ for online anomaly scoring and multi-step forecasting.
- **Seasonal Hybrid ESD (`DetectSeasonalESD`)**: Decomposes periodic seasonality and median baseline before iteratively extracting extreme studentized deviates using robust MAD scaling ($1.4826 \cdot \text{MAD}$).
- **Two-Sided Tabular CUSUM (`CUSUMDetector`)**: Detects upward and downward mean-shift regime changes (`upward_shift` / `downward_shift`).
