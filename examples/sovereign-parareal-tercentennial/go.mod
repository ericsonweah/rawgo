module rawgo.local/examples/sovereign-parareal-tercentennial

go 1.27

require (
	rawgo.local/primitives/chebyshev v0.0.0
	rawgo.local/primitives/dg v0.0.0
	rawgo.local/primitives/etdrk4 v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/gaussquad v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/ode v0.0.0
	rawgo.local/primitives/parareal v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/chebyshev => ../../primitives/chebyshev
	rawgo.local/primitives/dg => ../../primitives/dg
	rawgo.local/primitives/etdrk4 => ../../primitives/etdrk4
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/gaussquad => ../../primitives/gaussquad
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/parareal => ../../primitives/parareal
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
