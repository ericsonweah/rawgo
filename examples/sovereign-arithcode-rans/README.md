# Sovereign Sub-Bit-Per-Symbol Entropy Codec & Asymmetric Numeral Systems Studio (`sovereign-arithcode-rans` — Flagship #109)

Flagship **#109** unites **7 standalone RawGo primitives** (`arithcode`, `entropy`, `lz77`, `bwt`, `live`, `router`, `view`) with zero third-party dependencies:

1. **Witten-Neal-Cleary 32-Bit Fenwick Arithmetic Coding & Jarek Duda 64-Bit rANS (`primitives/arithcode`)**: $O(\log |\Sigma|)$ Fenwick-tree adaptive cumulative frequency tables, static empirical arithmetic coding, and byte-aligned 64-bit Range Asymmetric Numeral Systems achieving $< 1.0$ bit/symbol below the prefix Huffman floor.
2. **Entropy Companion Codec Bridge (`primitives/entropy`)**: Verifies exact compressed byte parity and Huffman-floor outperformance.
3. **DP Bit-Optimal LZ77/LZSS (`primitives/lz77`)**: Backward shortest-path DAG dictionary parsing.
4. **Nong-Zhang-Chan $O(N)$ SA-IS Burrows-Wheeler Transform (`primitives/bwt`)**: Context-sorting MTF + Zero-RLE benchmark.
5. **Thermosphere v0.9 + Exosphere v0.8 + Stratosphere v0.7 UI (`primitives/live`, `primitives/router`, `primitives/view`)**: Accessible split panes, SVG heatmaps, `Alt+E` shortcuts, undo/redo history, sortable data grids, and SHA-256 CSP import-map hashes.

## Isolated Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
