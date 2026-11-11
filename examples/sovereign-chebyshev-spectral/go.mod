module rawgo.local/examples/sovereign-chebyshev-spectral

go 1.27.3

require (
	rawgo.local/primitives/chebyshev v0.0.0
	rawgo.local/primitives/eikonal v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/rk45 v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/chebyshev => ../../primitives/chebyshev
	rawgo.local/primitives/eikonal => ../../primitives/eikonal
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/rk45 => ../../primitives/rk45
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
