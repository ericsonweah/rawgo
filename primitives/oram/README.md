# github.com/ericsonweah/rawgo/primitives/oram

Zero-dependency Stefanov Path ORAM (`PathORAM`), Information-Theoretic Two-Server XOR Private Information Retrieval (`GenerateTwoServerPIRQueries`, `AnswerPIRQuery`, `ReconstructPIRBlock`), and Curtmola Searchable Symmetric Encryption (`SSEIndex`).

## Capabilities
- Stefanov `PathORAM` binary tree with client position map, stash, and per-access leaf remapping (`Read`, `Write`, `Access`)
- Information-theoretic 2-Server XOR Private Information Retrieval (`GenerateTwoServerPIRQueries`, `AnswerPIRQuery`, `ReconstructPIRBlock`)
- HMAC-SHA256 trapdoor Searchable Symmetric Encryption (`SSEIndex`, `GenerateTrapdoor`, `SearchTrapdoor`)
