# RawGo Flagship Application: Zero-Knowledge Oblivious Cloud, Threshold Cryptography & Formal Protocol Mesh (`examples/sovereign-oblivious-cloud`)

`examples/sovereign-oblivious-cloud` is a 100% zero-third-party-dependency oblivious storage, dealerless threshold cryptography, and formally verified network protocol platform uniting 9 RawGo primitives:

1. **`primitives/oram`**: Stefanov `PathORAM` binary tree with per-access leaf re-randomization, information-theoretic 2-Server XOR Private Information Retrieval (`GenerateTwoServerPIRQueries`, `ReconstructPIRBlock`), and Curtmola HMAC-trapdoor Searchable Symmetric Encryption (`SSEIndex`).
2. **`primitives/dkg`**: Dealerless Joint-Feldman Distributed Key Generation (`RunJointFeldmanDKG`) with automatic Byzantine dealer disqualification and 3-of-5 `ThresholdSignSchnorr` / `VerifySchnorrSignature`.
3. **`primitives/sessiontype`**: Honda-Vasconcelos-Kubo multiparty choreography projection (`ProjectGlobalProtocol`, `AreDual`), Paige-Tarjan strong bisimulation (`AreStronglyBisimilar`), and Hoare CSP trace/stable-failures refinement (`CheckCSPRefinement`).
4. **`primitives/absinterp`**: Relational Difference-Bound Matrix (`DBM`) Floyd-Warshall transitive closure and Cousot-Cousot widening/narrowing loop array-bounds safety verification (`AnalyzeLoopFixpoint`).
5. **`primitives/netcalc`**: Le Boudec & Thiran Min-Plus Network Calculus Pay-Bursts-Only-Once (`ComparePayBurstsOnlyOnce`) and Parekh-Gallager virtual-time Weighted Fair Queueing (`WFQScheduler`).
6. **`primitives/fountain`**: Luby Transform (`LTEncoder`, `LTDecoder`) rateless fountain codes over 25% packet-loss erasure channels and systematic `Hamming74Encode` / `Hamming74DecodeWithSyndrome`.
7. **`primitives/entropy`**: Cascaded `LZ77Compress` + 64-bit byte-renormalized Range Asymmetric Numeral Systems (`RANSEncode`).
8. **`primitives/succinct`**: Quasi-succinct monotone `EncodeEliasFano` ($O(1)$ `NextGEQ`) and hierarchical `WaveletTree` (`RangeQuantile`).
9. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/enclaves/:enclaveId/{oblivious-ram,threshold-dkg,formal-session}`) with partial leaf layout diffing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
