# Sovereign Flagship #150 (150 Sovereign Flagship Applications Milestone) — `sovereign-rkc-chebyshev`

**Sovereign Sommeijer-Shampine-Verwer `RKC2` Damped Chebyshev Explicit Stabilized Parabolic PDE Lab (`150 Sovereign Flagship Applications Milestone`)** uniting **7 standalone zero-dependency RawGo primitives** with **RawGo Live Magnetosphere v1.1 (`v0.11.0`)**:

1. `github.com/ericsonweah/rawgo/primitives/rkc` — Sommeijer, Shampine & Verwer 2nd-order damped Chebyshev explicit stabilized Runge-Kutta (`RKC2`, 3-term shifted Chebyshev recurrence with quadratic real-axis stability boundary $\beta(s) \approx 0.653 s^2$ and `0` matrix factorizations) across 256-state periodic 2D anisotropic heat diffusion and 80-node nonlinear Fisher-KPP reaction-diffusion wavefronts.
2. `github.com/ericsonweah/rawgo/primitives/ode` — Companion `IntegrateRKC2` trajectory parity check on the 256-state 2D anisotropic Laplacian.
3. `github.com/ericsonweah/rawgo/primitives/imex` — Ascher-Ruuth-Spiteri `ARS(4,4,3)` $L$-stable IMEX-ARK partitioned advection-diffusion PDE integration.
4. `github.com/ericsonweah/rawgo/primitives/pade` — Higham `[13/13]` scaling-and-squaring matrix exponential $\exp(tA)$ & $\varphi_1(tA)b$ propagator.
5. `github.com/ericsonweah/rawgo/primitives/live` (`v0.11.0` Magnetosphere v1.1) — 2D Marching-Squares `RenderContourSVG`, WAI-ARIA `role="treegrid"` `TreeGridInspector`, Declarative Invoker `<dialog>` `RenderCommandDialogHTML`, Exobase v1.0 & Thermosphere v0.9.
6. `github.com/ericsonweah/rawgo/primitives/router` — Radix HTTP router (`/`, `/api/rkc-chebyshev`, `/healthz` on `127.0.0.1:8161`).
7. `github.com/ericsonweah/rawgo/primitives/view` — Subresource Integrity & CSP `script-src` import-map SHA-256 hashing.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run . > /dev/null
```
