# `github.com/ericsonweah/rawgo/primitives/vcs`

Zero-dependency Git-compatible SHA-256 content-addressable object store (`blob`, `tree`, `commit`, `tag`), zlib packfile codec, Myers $O(ND)$ diff engine, deterministic 3-way merge with conflict markers, and branch/commit DAG version control engine for Go.

## Capabilities

- **Content-Addressable Object Store & Packfiles (`Repository`, `WriteBlob`, `WriteTree`, `WriteCommit`, `ExportPackfile`, `ImportPackfile`)**:
  - Hashes `<type> <size>\x00<payload>` objects with SHA-256 and exports/imports zlib-compressed packfiles.
- **Myers $O(ND)$ Shortest-Edit-Script Diff (`DiffLines`, `FormatUnifiedDiff`, `DiffCommits`)**:
  - Computes minimal line-level `EQUAL` / `INSERT` / `DELETE` edit scripts and unified diff patches.
- **3-Way Merge & Lowest Common Ancestor (`Merge3Way`, `FindCommonAncestor`, `MergeBranches`)**:
  - Automatically merges non-overlapping changes across branches and emits `<<<<<<< OURS` / `=======` / `>>>>>>> THEIRS` conflict blocks when concurrent edits collide.
