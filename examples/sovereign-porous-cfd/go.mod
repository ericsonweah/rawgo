module rawgo.local/examples/sovereign-porous-cfd

go 1.27

require (
	rawgo.local/primitives/delaunay v0.0.0
	rawgo.local/primitives/geo v0.0.0
	rawgo.local/primitives/lbm v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sim v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/delaunay => ../../primitives/delaunay
	rawgo.local/primitives/geo => ../../primitives/geo
	rawgo.local/primitives/lbm => ../../primitives/lbm
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sim => ../../primitives/sim
	rawgo.local/primitives/view => ../../primitives/view
)
