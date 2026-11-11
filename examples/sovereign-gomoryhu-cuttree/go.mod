module rawgo.local/examples/sovereign-gomoryhu-cuttree

go 1.27

require (
	rawgo.local/primitives/gomoryhu v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mesh v0.0.0
	rawgo.local/primitives/pushrelabel v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tutte v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/gomoryhu => ../../primitives/gomoryhu
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mesh => ../../primitives/mesh
	rawgo.local/primitives/pushrelabel => ../../primitives/pushrelabel
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tutte => ../../primitives/tutte
	rawgo.local/primitives/view => ../../primitives/view
)
