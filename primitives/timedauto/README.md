# `primitives/timedauto` — Zero-Dependency Timed Automata (`Alur-Dill`), Difference-Bound Matrix (`DBM`) Clock-Zone Reachability, $k$-Normalization & Real-Time Protocol Verifier

`primitives/timedauto` provides a 100% zero-dependency Alur-Dill Timed Automata symbolic model checker and Difference-Bound Matrix (`DBM`) clock-zone engine for RawGo:

1. **Dill Packed Difference-Bound Matrix (`ClockZoneDBM`)**:
   - Encodes convex clock zones $x_i - x_j \prec_{ij} c_{ij}$ ($\prec_{ij} \in \{<, \le\}$) using Dill's bit-packed algebra (`2*c` for $< c$, `2*c + 1` for $\le c$), supporting $O(C^3)$ Floyd-Warshall canonical closure, emptiness detection, time-elapse $Z^\uparrow$ (`Future`), guard/invariant intersection (`Constrain`), clock resets (`Reset`), $k$-extrapolation (`NormalizeK`), and $O(C^2)$ zone inclusion subsumption (`Includes`).
2. **Symbolic Zone-Graph Reachability & Safety Model Checker (`VerifyTimedReachability`)**:
   - Performs forward symbolic BFS exploration with location invariants, transition guards, clock resets, $k$-normalization, and zone subsumption to decide real-time location reachability and deadline safety.
