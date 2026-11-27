# `primitives/analyzer` — Zero-Dependency Static Program Analyzer, AST Security Taint Scanner & Automated Refactoring Engine

`github.com/ericsonweah/rawgo/primitives/analyzer` provides a 100% zero-dependency `go/ast` & `go/parser` dataflow taint analyzer (`RULE_TAINT_SINK`), concurrency race-hazard detector (`RULE_GOROUTINE_LOOP_CAPTURE`), architectural import boundary linter (`RULE_FORBIDDEN_IMPORT`), and `go/format`-backed automated AST refactoring engine.
