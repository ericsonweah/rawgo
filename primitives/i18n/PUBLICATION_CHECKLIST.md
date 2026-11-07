# Publication Checklist — `primitives/i18n`

- [x] Zero third-party dependencies (`go.mod` has only `module` and `go 1.27`).
- [x] Zero sibling RawGo primitive dependencies (`verify_isolation.sh`).
- [x] Unit, race, and fuzz tests (`FuzzAcceptLanguageAndICUFormat`).
- [x] Standalone showcase (`examples/i18n-showcase`) and `mvc` integration (`mvc/i18n_mvc.go`).
