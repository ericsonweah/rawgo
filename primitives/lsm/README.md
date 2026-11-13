# github.com/ericsonweah/rawgo/primitives/lsm

Zero-dependency Log-Structured Merge-Tree (LSM-Tree) and SSTable storage engine with:

- **CRC32-Verified Write-Ahead Log (WAL)**: Durable append-only mutation log with crash recovery replay.
- **Skip-List MemTable**: Ordered in-memory skiplist with MVCC sequence numbers, tombstones, and optional TTL expiration.
- **Prefix-Compressed Block-Indexed SSTables**: Immutable sorted string tables (`RGSST\x01\x00\x00`) with shared-prefix delta key compression, sparse block index, and footer metadata.
- **64-Bit Kirsch-Mitzenmacher Bloom Filters**: Double-hashing ($h_1 + i \cdot h_2$) Bloom filters embedded per SSTable to bypass unnecessary disk block reads on point lookups.
- **Leveled Compaction & K-Way Merge Iterators**: Multi-level (`L0..Ln`) k-way merge compaction resolving highest sequence numbers, pruning tombstones/expired keys, and supporting `Scan` and `ScanPrefix` range iterators.
