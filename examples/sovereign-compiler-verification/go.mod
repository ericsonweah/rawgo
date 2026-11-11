module rawgo.local/examples/sovereign-compiler-verification

go 1.27

require (
	rawgo.local/primitives/absinterp v0.1.0
	rawgo.local/primitives/egraph v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sessiontype v0.1.0
	rawgo.local/primitives/solver v0.1.0
	rawgo.local/primitives/vass v0.1.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/wasi v0.1.0
	rawgo.local/primitives/wasm v0.1.0
)

replace (
	rawgo.local/primitives/absinterp => ../../primitives/absinterp
	rawgo.local/primitives/egraph => ../../primitives/egraph
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sessiontype => ../../primitives/sessiontype
	rawgo.local/primitives/solver => ../../primitives/solver
	rawgo.local/primitives/vass => ../../primitives/vass
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/wasi => ../../primitives/wasi
	rawgo.local/primitives/wasm => ../../primitives/wasm
)
