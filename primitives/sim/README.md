# `primitives/sim` — Zero-Dependency Deterministic Discrete-Event Queueing Simulator, Erlang-C $M/M/c$ Solver & Universal Scalability Law Engine

`primitives/sim` provides a 100% pure-Go, zero-dependency capacity modeling and discrete-event simulation engine combining analytical Erlang-C $M/M/c$ queueing theory (`SolveMMc`), Gunther's Universal Scalability Law (`EvaluateUSL`), and a deterministic priority-heap discrete-event simulator (`SimulateMMcQueue`) with tail-latency (`P50`, `P95`, `P99`) and retry-amplification modeling.

## Highlights

- **Analytical Erlang-C $M/M/c$ (`SolveMMc`)**: Computes exact utilization $\rho = \lambda/(c\mu)$, Erlang-C delay probability $C(c, \lambda/\mu)$, expected queue wait $W_q$, total sojourn time $W$, and Little's Law $L = \lambda W$.
- **Universal Scalability Law (`EvaluateUSL`)**: Models Amdahl contention ($\sigma$) and coherency crosstalk ($\kappa$) along with exact retrograde peak concurrency $N_{\max} = \sqrt{(1-\sigma)/\kappa}$.
- **Deterministic Discrete-Event Simulator (`SimulateMMcQueue`)**: Simulates multi-server queues with bounded buffers, timeouts, and retry storms over a priority event heap.
