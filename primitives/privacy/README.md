# RawGo `primitives/privacy` (`v0.2.0`)

Zero-dependency Differential Privacy primitive (`go 1.27` standard library only, zero external or sibling imports) implementing Mironov Rényi Differential Privacy (`RDPAccountant`) with tight Balle–Barthe–Gaboardi / Canonne–Kamath–Steinke conversion, exact cryptographic integer Discrete Laplace & Discrete Gaussian samplers (`SampleDiscreteLaplace`, `SampleDiscreteGaussian`), integer sum & Exponential-Mechanism quantile releases, $k$-anonymity / $l$-diversity dataset anonymization, and $L_2$-clipped DP Federated Averaging (`FedAvgCoordinator`).

## Capabilities

- **Mironov Rényi Differential Privacy (`RDPAccountant`, `NewRDPAccountant`)**: Tracks cumulative Rényi divergence $\varepsilon(\alpha)$ across $\alpha \in \{1.25, 1.5, 2, 3, 4, 5, 8, 16, 32, 64, 128, 256\}$ under adaptive Gaussian (`RecordGaussianMechanism`) and Poisson-subsampled Gaussian (`RecordSubsampledGaussian`) mechanisms, with tight $(\varepsilon, \delta)$-DP conversion (`ConvertToApproxDP`).
- **Exact Cryptographic Discrete Samplers (`SampleDiscreteLaplace`, `SampleDiscreteGaussian`)**: Canonne–Kamath–Steinke exact rational integer sampling via `int64` / `math/big` + `crypto/rand` Bernoulli/rejection trials with zero floating-point rounding side channels, powering bounded integer sum (`ReleaseDPInt64Sum`) and interval Exponential-Mechanism quantile (`ReleaseDPQuantileExponential`) queries.
- **$(\varepsilon, \delta)$-DP Budget Accountant, $k$-Anonymity / $l$-Diversity & `FedAvg` (`v0.1.0` preserved)**: `BudgetAccountant`, `LaplaceMechanism`, `GaussianMechanism`, `DPHistogram`, `AnonymizeDataset`, and `FedAvgCoordinator`.
