# `primitives/causal` (`v0.2.0`) — Pearl Causal Hierarchy (Rung 1–3), Twin-Network Counterfactuals, PC Discovery & Sensitivity Bounds

Zero-dependency standalone Go Causal Inference engine providing:
- **Rung 1 & 2 (`do`-Calculus & Propensity)**: Ancestral moralization $d$-separation, Backdoor & Frontdoor adjustment estimators, L2-regularized logistic propensity scores, Hajek IPW, and 1-NN Propensity-Score Matching (`PSM`).
- **Rung 3 (`StructuralCausalModel`, `EvaluateCounterfactual`, `EvaluateAdditiveNoiseCounterfactual`)**: Pearl's 3-step **Abduction–Action–Prediction** Twin-Network counterfactual engine ($P(Y_{x'} \mid E = e)$ and unit-level additive-noise residual abduction), plus exact & **Tian–Pearl (2000)** sharp nonparametric Fréchet bounds on Probabilities of Causation (`PN`, `PS`, `PNS`, and monotonic point identification).
- **Causal Structure Discovery (`DiscoverPCCPDAG`)**: Spirtes–Glymour–Scheines **PC algorithm** with Fisher's $z$-transformed partial correlations, unshielded v-structure collider detection, and **Meek's orientation closure rules (`R1`–`R3`)**.
- **Omitted-Variable Bias Sensitivity (`ComputeOmittedVariableSensitivity`)**: Cinelli & Hazlett (*JRSS-B* 2020) partial $R^2$ bias bounds and exact **Robustness Values (`RV_q` & `RV_{q,alpha}`)**.
