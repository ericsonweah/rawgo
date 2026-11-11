module rawgo.local/examples/sovereign-structural-reliability

go 1.27

require (
	rawgo.local/primitives/changepoint v0.0.0
	rawgo.local/primitives/delaunay v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tutte v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/delaunay => ../../primitives/delaunay
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tutte => ../../primitives/tutte
	rawgo.local/primitives/view => ../../primitives/view
)
