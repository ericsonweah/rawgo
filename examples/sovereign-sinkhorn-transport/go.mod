module rawgo.local/examples/sovereign-sinkhorn-transport

go 1.27

require (
	rawgo.local/primitives/copula v0.0.0
	rawgo.local/primitives/infogeo v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mincostflow v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sinkhorn v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/copula => ../../primitives/copula
	rawgo.local/primitives/infogeo => ../../primitives/infogeo
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sinkhorn => ../../primitives/sinkhorn
	rawgo.local/primitives/view => ../../primitives/view
)
