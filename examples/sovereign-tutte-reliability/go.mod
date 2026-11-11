module rawgo.local/examples/sovereign-tutte-reliability

go 1.27

require (
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/matroid v0.0.0
	rawgo.local/primitives/mesh v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tutte v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/matroid => ../../primitives/matroid
	rawgo.local/primitives/mesh => ../../primitives/mesh
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tutte => ../../primitives/tutte
	rawgo.local/primitives/view => ../../primitives/view
)
