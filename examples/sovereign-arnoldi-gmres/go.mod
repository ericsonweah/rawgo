module rawgo.local/examples/sovereign-arnoldi-gmres

go 1.27.3

require (
	rawgo.local/primitives/arnoldi v0.0.0
	rawgo.local/primitives/chebyshev v0.0.0
	rawgo.local/primitives/lanczos v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/solver v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/arnoldi => ../../primitives/arnoldi
	rawgo.local/primitives/chebyshev => ../../primitives/chebyshev
	rawgo.local/primitives/lanczos => ../../primitives/lanczos
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/solver => ../../primitives/solver
	rawgo.local/primitives/view => ../../primitives/view
)
