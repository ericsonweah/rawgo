module rawgo.local/examples/sovereign-weno-hyperbolic

go 1.27.3

require (
	rawgo.local/primitives/chebyshev v0.0.0
	rawgo.local/primitives/fvm v0.0.0
	rawgo.local/primitives/lbm v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/weno v0.0.0
)

replace (
	rawgo.local/primitives/chebyshev => ../../primitives/chebyshev
	rawgo.local/primitives/fvm => ../../primitives/fvm
	rawgo.local/primitives/lbm => ../../primitives/lbm
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/weno => ../../primitives/weno
)
