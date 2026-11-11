module rawgo.local/examples/sovereign-mincostflow-backbone

go 1.27

require (
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mincostflow v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sharding v0.0.0
	rawgo.local/primitives/tutte v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sharding => ../../primitives/sharding
	rawgo.local/primitives/tutte => ../../primitives/tutte
	rawgo.local/primitives/view => ../../primitives/view
)
