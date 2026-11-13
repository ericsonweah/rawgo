# Sovereign Ascher-Ruuth-Spiteri `IMEX-ARK` Partitioned PDE Lab (Flagship #142)

Sovereign Flagship Application **#142** uniting **7 standalone RawGo primitives** (`imex`, `ode`, `dirk`, `rosenbrock`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`github.com/ericsonweah/rawgo/primitives/imex`**: Uri M. Ascher, Steven J. Ruuth & Raymond J. Spiteri's `ARS(4,4,3)` Order-3(2) and `ARS(2,3,2)` Order-2(1) globally stiffly-accurate $L$-stable Implicit-Explicit Additive Runge-Kutta (`IMEX-ARK`) integrators for partitioned $y'(t) = f_{\text{exp}}(t, y) + g_{\text{imp}}(t, y)$ advection-diffusion, stiff reaction-transport, and analytical Cole-Hopf viscous Burgers PDEs.
2. **`github.com/ericsonweah/rawgo/primitives/ode`**: Companion parity bridge (`IntegrateIMEXARS443`).
3. **`github.com/ericsonweah/rawgo/primitives/dirk`** & **`github.com/ericsonweah/rawgo/primitives/rosenbrock`**: Shared-stage-LU `SDIRK4` and linearly-implicit zero-Newton `RODAS4` cross-family stiff integrators.
4. **`github.com/ericsonweah/rawgo/primitives/live`**, **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: RawGo Live **Magnetosphere v1.1** (`RenderContourSVG` Marching-Squares isolines, `NewTreeGridInspector` 2D roving tabindex `role="treegrid"`, `RenderCommandDialogHTML` native `<dialog closedby="any">` + `command="show-modal"`), Exobase v1.0, Thermosphere v0.9, HTTP routing, and SHA-256 CSP import-map verification.
