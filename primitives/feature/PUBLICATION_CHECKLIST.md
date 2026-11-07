# Publication Checklist — `primitives/feature`

- [x] Zero third-party dependencies (`go.mod` has only `module` and `go 1.27`).
- [x] Zero sibling RawGo primitive dependencies (`verify_isolation.sh`).
- [x] Unit, race, WAL recovery, and fuzz tests (`FuzzEvaluateAndBucketing`).
- [x] Standalone showcase (`examples/feature-showcase`) and `mvc` integration (`mvc/feature_mvc.go`).
