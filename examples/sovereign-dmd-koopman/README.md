# Sovereign Spatiotemporal Fluid & Plasma Koopman Spectral Lab (Flagship #90)

Unites seven standalone RawGo primitives with zero third-party dependencies:
- `primitives/dmd`: Peter Schmid's Exact Dynamic Mode Decomposition (SVD truncation, reduced Koopman operator $\tilde{A}$, Francis QR eigensolver, continuous-time frequencies & growth rates).
- `primitives/dsp`: Embedded `AnalyzeSignalKoopmanDMD` companion bridge.
- `primitives/lyapunov`: Discrete-time Stein equation ($\tilde{A}^T P \tilde{A} - P = -Q$) Cholesky stability & dual $H_2$ Gramian certification on $\tilde{A}$.
- `primitives/lbm`: Mesoscopic D2Q9 BGK Lattice Boltzmann channel simulation.
- `primitives/live`: RawGo Live Thermosphere v0.9 (`RenderHeatmapSVG`, `SplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, and Zenith v0.4.
- `primitives/router` & `primitives/view`: HTTP routing and CSP import-map hash generation.
