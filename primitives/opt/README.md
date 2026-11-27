# github.com/ericsonweah/rawgo/primitives/opt

Zero-dependency mathematical optimization: $O(N^3)$ Kuhn-Munkres Hungarian bipartite assignment solver, Duchi $O(N \log N)$ probability simplex projection, convex Quadratic Programming (`SolveSimplexQP`, `SolveBoxQP`), and logarithmic-barrier interior-point optimizer.

## Capabilities
- $O(N^2 M)$ Kuhn-Munkres Hungarian solver (`SolveHungarianAssignment`)
- Duchi $O(N \log N)$ simplex projection (`ProjectOntoSimplex`)
- Convex Quadratic Programming (`SolveSimplexQP`, `SolveBoxQP`)
- Logarithmic-barrier interior-point solver (`SolveLogBarrierQP`)
