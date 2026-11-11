module rawgo.local/examples/sovereign-fem-multiphysics

go 1.27

require (
	rawgo.local/primitives/delaunay v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/lbm v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/spatial v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/delaunay => ../../primitives/delaunay
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/lbm => ../../primitives/lbm
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/spatial => ../../primitives/spatial
	rawgo.local/primitives/view => ../../primitives/view
)
