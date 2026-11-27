# `github.com/ericsonweah/rawgo/primitives/ergodic`

Zero-dependency Ergodic Theory, Discrete-Time Markov Chain (`DTMC`) Stationary Distribution ($\pi P = \pi$), Kemeny & Snell Fundamental Matrix $Z = (I - P + \mathbf{1}\pi^\top)^{-1}$, Kemeny's Constant $K = \operatorname{Tr}(Z) - 1$, Mean First-Passage Time (`MFPT`) Matrix $M_{ij}$, Spectral Mixing Time $\tau_{\text{mix}}(\varepsilon)$, Shannon-McMillan-Breiman Entropy Rate $H(\mathcal{X})$, and Propp-Wilson Coupling-from-the-Past (`CFTP`) exact perfect sampling engine.

## Highlights

- **Stationary Distribution, Fundamental Matrix $Z$ & Kemeny's Constant**: `AnalyzeMarkovChainErgodicity` solves $\pi P = \pi$, inverts $I - P + \mathbf{1}\pi^\top$ via Gauss-Jordan elimination to obtain the Kemeny-Snell fundamental matrix $Z$, computes exact Mean First-Passage Times $M_{ij} = (Z_{jj} - Z_{ij}) / \pi_j$, and verifies that $\sum_j \pi_j M_{ij} = \operatorname{Tr}(Z) - 1$ is invariant across all starting states $i$ (Kemeny's Constant).
- **Spectral Gap, Mixing Time & Entropy Rate**: Computes total-variation mixing time $\tau_{\text{mix}}(\varepsilon)$ and Shannon-McMillan-Breiman Markov entropy rate $H(\mathcal{X}) = -\sum_{i,j} \pi_i P_{ij} \log_2 P_{ij}$.
- **Propp-Wilson Coupling-from-the-Past (`CFTP`)**: `SampleCouplingFromThePast` generates exact stationary draws by backward doubling $T = 1, 2, 4, \dots$ until all $n$ state trajectories coalesce at time $0$.
