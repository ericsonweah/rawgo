module rawgo.local/examples/sovereign-christofides-routing

go 1.27

require (
	rawgo.local/primitives/christofides v0.0.0
	rawgo.local/primitives/delaunay v0.0.0
	rawgo.local/primitives/geo v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mincostflow v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/christofides => ../../primitives/christofides
	rawgo.local/primitives/delaunay => ../../primitives/delaunay
	rawgo.local/primitives/geo => ../../primitives/geo
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
