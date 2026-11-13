# `github.com/ericsonweah/rawgo/primitives/processmine`

Zero-dependency Process Mining (`Alpha` & `Heuristic` Miner), Token-Replay Conformance Checking, and Bottleneck Discovery Engine:
- **Van der Aalst $\alpha$-Algorithm (`DiscoverAlphaNet`)**: Footprint relations ($>_L$, $\to_L$, $\parallel_L$, $\#_L$), maximal causal place extraction, and Workflow Net synthesis.
- **Weijters Heuristic Miner (`DiscoverHeuristicDependencies`)**: Noise-resilient dependency measure $D(a \Rightarrow b) = \frac{|a > b| - |b > a|}{|a > b| + |b > a| + 1}$.
- **Token-Replay Conformance Checking (`CheckTokenReplayConformance`)**: Exact $(p, c, m, r)$ token accounting and fitness score $F = \frac{1}{2}(1 - \frac{m}{c}) + \frac{1}{2}(1 - \frac{r}{p})$.
- **Transition Bottleneck Analyzer (`AnalyzeBottlenecks`)**: Mean, p95, and max sojourn latency attribution across directly-follows edges.
