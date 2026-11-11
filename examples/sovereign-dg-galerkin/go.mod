module rawgo.local/examples/sovereign-dg-galerkin

go 1.27

require (
	rawgo.local/primitives/dg v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/imex v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/weno v0.0.0
)

replace (
	rawgo.local/primitives/dg => ../../primitives/dg
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/imex => ../../primitives/imex
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/weno => ../../primitives/weno
)
