# Sovereign Duval Lyndon Factorization & Canonical De Bruijn Necklace Studio (Flagship #141)

Sovereign Flagship Application **#141** uniting **7 standalone RawGo primitives** (`lyndon`, `automata`, `manacher`, `sais`, `live`, `router`, `view`) with zero third-party dependencies:

1. **`github.com/ericsonweah/rawgo/primitives/lyndon`**: Jean-Pierre Duval's $O(N)$ time, $O(1)$-space Chen-Fox-Lyndon factorization $s = w_1 \ge w_2 \ge \dots \ge w_m$, Kellogg Booth & Duval minimal cyclic rotation (circular plasmid canonicalization), Fredricksen-Maiorana universal De Bruijn necklace generation $B(k, n)$, and Dan Gusfield's $O(N)$ Z-array LCP & sentinel-free pattern matching.
2. **`github.com/ericsonweah/rawgo/primitives/automata`**: Companion parity bridge (`FactorizeLyndonAndNecklace`).
3. **`github.com/ericsonweah/rawgo/primitives/manacher`** & **`github.com/ericsonweah/rawgo/primitives/sais`**: Rubinchik-Shur Palindromic Automaton (`Eertree`) and $O(N)$ induced-sorting suffix array (`SA-IS`).
4. **`github.com/ericsonweah/rawgo/primitives/live`**, **`github.com/ericsonweah/rawgo/primitives/router`** & **`github.com/ericsonweah/rawgo/primitives/view`**: RawGo Live Thermosphere v0.9 + Exobase v1.0, HTTP routing, and SHA-256 CSP import-map verification.
