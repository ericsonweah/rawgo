# Sovereign Flagship #149 — `sovereign-bitap-myers`

**Sovereign Wu-Manber Shift-And $k$-Edit Automaton & Gene Myers (1999) Bit-Vector Genomics Studio** uniting **7 standalone zero-dependency RawGo primitives** with **RawGo Live Magnetosphere v1.1 (`v0.11.0`)**:

1. `github.com/ericsonweah/rawgo/primitives/bitap` — Multi-word 64-bit Wu-Manber `Shift-And` $k$-edit / $k$-mismatch automaton and Gene Myers' $O(\lceil m/64 \rceil N)$ vertical/horizontal delta (`VP, VN, HP, HN`) bit-vector Levenshtein scan with `bits.Add64` carry propagation across 64-bit word blocks (23-nt SpCas9 CRISPR off-target scan + 84-bp 2-word Nanopore/PacBio seed alignment).
2. `github.com/ericsonweah/rawgo/primitives/automata` — Companion `SearchApproximateBitapAndMyers` parity check.
3. `github.com/ericsonweah/rawgo/primitives/ntt` — Exact 2-prime Garner CRT polynomial convolution over $\mathbb{Z}[X]$.
4. `github.com/ericsonweah/rawgo/primitives/polar` — Erdal Arikan Channel-Polarizing Codes & Tal-Vardy `CA-SCL` ($L=8$).
5. `github.com/ericsonweah/rawgo/primitives/live` (`v0.11.0` Magnetosphere v1.1) — 2D Marching-Squares `RenderContourSVG`, WAI-ARIA `role="treegrid"` `TreeGridInspector`, Declarative Invoker `<dialog>` `RenderCommandDialogHTML`, Exobase v1.0 & Thermosphere v0.9.
6. `github.com/ericsonweah/rawgo/primitives/router` — Radix HTTP router (`/`, `/api/bitap-myers`, `/healthz` on `127.0.0.1:8160`).
7. `github.com/ericsonweah/rawgo/primitives/view` — Subresource Integrity & CSP `script-src` import-map SHA-256 hashing.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run . > /dev/null
```
