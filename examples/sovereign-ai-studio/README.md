# RawGo Collaborative AI, CRDT, Reactive Spreadsheet & WebRTC Studio (`examples/sovereign-ai-studio`)

A flagship real-time collaborative CRDT document canvas, reactive topological spreadsheet, STUN/ICE/SDP WebRTC signaling, hybrid BM25F+HNSW retrieval, and ISO 32000-1 PDF 1.7 publishing studio built on **RawGo** with **100% zero third-party dependencies**.

## Integrated Primitives & Architecture

1. **Multi-Replica CRDT Collaborative Engine (`github.com/ericsonweah/rawgo/primitives/crdt`)**:
   - Synchronizes RGA collaborative text, PN-Counters, LWW-Registers, and OR-Sets across replicas via causal vector-clock deltas (`ExportDeltaSince`, `ApplyDelta`) and verifies SHA-256 `MerkleDigest` convergence.
2. **Incremental Topological Dependency DAG Spreadsheet (`github.com/ericsonweah/rawgo/primitives/formula`)**:
   - Evaluates `=SUM(A1:A3)` and `=AVG(A1:A3) * 1.25` in topological order and returns minimal cell deltas on value mutation.
3. **RFC 5389 STUN & RFC 8866 SDP WebRTC Signaling (`github.com/ericsonweah/rawgo/primitives/webrtc`)**:
   - Encodes/decodes STUN `XOR-MAPPED-ADDRESS` + CRC32 `FINGERPRINT` packets (`EncodeSTUNBindingSuccess`, `DecodeSTUNMessage`) and formats/parses ICE candidate SDP offers (`FormatSDP`, `ParseSDP`).
4. **Hybrid Okapi BM25F + HNSW Semantic Retrieval & ISO 32000-1 PDF 1.7 Publisher (`github.com/ericsonweah/rawgo/primitives/search`, `github.com/ericsonweah/rawgo/primitives/vector`, `github.com/ericsonweah/rawgo/primitives/pdf`)**:
   - Retrieves architecture knowledge via BM25F and HNSW cosine similarity, and generates + inspects FlateDecode-compressed PDF 1.7 executive briefs (`pdf.Document.Render`, `pdf.InspectPDF`).
5. **NexosJS v0.2.0 Collaborative Studio Console (`github.com/ericsonweah/rawgo/primitives/nexosjs`)**:
   - Serves `/workspaces/:workspaceId/{canvas,spreadsheet,studio-ai}` with Nested Layouts (`root` -> `workspace-shell`), Parallel Slots (`@sidebar`, `@rtc-inspector`), Out-of-Order Streaming Suspense (`B2-crdt-formula-webrtc` flushing ahead of `B1-pdf-hybrid-rag`), RSC Flight Wire Protocol, and R1.49 Snapshot-Restore Epoch Recovery (`409 Conflict`).

## Verification

```bash
cd examples/sovereign-ai-studio
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
