# Sovereign Flagship #97 — Nong-Zhang-Chan $O(N)$ SA-IS & Burrows-Wheeler Pan-Genomics Engine

`examples/sovereign-bwt-genomics` unites **7 standalone RawGo primitives** (`bwt`, `fmindex`, `ukkonen`, `glushkov`, `live`, `router`, `view`) with **100% zero third-party dependencies**:

1. **`primitives/bwt`**: Nong-Zhang-Chan $O(N)$ recursive Induced Suffix Sorting (`SA-IS`), Kasai LCP construction, sentinel Burrows-Wheeler Transform, Move-To-Front + Zero-RLE compression, $O(|P|)$ backward pattern search, and LF-bijection lossless inversion.
2. **`primitives/fmindex`**: Companion SA-IS BWT compression bridge (`BuildSAISBWTAndCompress`).
3. **`primitives/ukkonen`**: Online $O(N)$ Suffix Tree and Palindromic Eertree detecting restriction-site palindromes (`GAATTC`).
4. **`primitives/glushkov`**: $\varepsilon$-free position NFA recognizing Open Reading Frame (`ATG...TAA`) codon motifs.
5. **`primitives/live`**, **`primitives/router`**, **`primitives/view`**: Thermosphere v0.9 (`RenderHeatmapSVG`, `NewSplitPane`, `ShortcutAttrs`), Exosphere v0.8, Stratosphere v0.7, WCAG A11y audit, and CSP SHA-256 import-map hash.

## Isolated Verification

```sh
cd examples/sovereign-bwt-genomics
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off go list -m all
```
