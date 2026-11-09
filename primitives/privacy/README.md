# RawGo `primitives/privacy`

Zero-dependency $(\epsilon, \delta)$-Differential Privacy engine, privacy-budget composition accountant, $k$-anonymity / $l$-diversity dataset anonymizer, and L2-clipped DP Federated Averaging (`FedAvg`) coordinator.

## Capabilities

- **$(\epsilon, \delta)$-Differential Privacy & Budget Accountant**: Laplace (`scale = sensitivity / epsilon`) and Gaussian (`sigma = sensitivity * sqrt(2 ln(1.25/delta)) / epsilon`) mechanisms with strict composition accounting (`BudgetAccountant`).
- **$k$-Anonymity & $l$-Diversity Anonymizer**: Suppresses direct identifiers, generalizes quasi-identifiers into buckets/prefixes, and enforces equivalence-class $k$-anonymity and sensitive-attribute $l$-diversity.
- **Federated Learning Aggregator (`FedAvgCoordinator`)**: Per-client $L_2$-norm gradient clipping and sample-weighted Federated Averaging with calibrated central DP noise.
