module github.com/ericsonweah/rawgo/examples/sovereign-compiler-verification

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/absinterp v0.1.0
	github.com/ericsonweah/rawgo/primitives/egraph v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/sessiontype v0.1.0
	github.com/ericsonweah/rawgo/primitives/solver v0.1.0
	github.com/ericsonweah/rawgo/primitives/vass v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
	github.com/ericsonweah/rawgo/primitives/wasi v0.1.0
	github.com/ericsonweah/rawgo/primitives/wasm v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/absinterp => ../../primitives/absinterp
	github.com/ericsonweah/rawgo/primitives/egraph => ../../primitives/egraph
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sessiontype => ../../primitives/sessiontype
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/vass => ../../primitives/vass
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/wasi => ../../primitives/wasi
	github.com/ericsonweah/rawgo/primitives/wasm => ../../primitives/wasm
)
