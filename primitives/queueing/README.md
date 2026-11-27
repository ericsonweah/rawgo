# `primitives/queueing` — Zero-Dependency Queueing Network Theory, Open Jackson Networks, Buzen's Convolution, Mean Value Analysis (`MVA`) & Erlang-B / Erlang-C Capacity Engine

`primitives/queueing` provides a 100% zero-dependency stochastic queueing network and capacity planning engine for RawGo:

1. **Erlang-B Blocking & Erlang-C Waiting Probability Engine (`ErlangB`, `ErlangC`, `EvaluateMMcQueue`)**:
   - Computes exact $M/M/c/c$ blocking probability $B(c, A)$ via overflow-free recurrence and $M/M/c$ waiting probability $C(c, A)$, queue length $L_q$, system occupancy $L$, waiting time $W_q$, response time $W$, and Little's Law invariant $L = \lambda W$.
2. **Open Jackson Product-Form Queueing Network Solver (`SolveOpenJacksonNetwork`)**:
   - Solves the network traffic equations $(I - P^\top)\boldsymbol{\lambda} = \boldsymbol{\gamma}$ via partial-pivoting Gaussian elimination, verifies station stability $\rho_i = \frac{\lambda_i}{c_i \mu_i} < 1$, and computes per-node and global Little's Law metrics.
3. **Closed Queueing Network Mean Value Analysis (`SolveClosedMVA`) & Buzen's Convolution (`BuzenNormalizingConstants`)**:
   - Computes exact residence times $R_i(N)$, queue lengths $L_i(N)$, utilizations $U_i(N)$, throughput $X(N)$, and partition function normalizing constants $G(0 \dots N)$ for $N$ circulating jobs across $M$ service centers.
