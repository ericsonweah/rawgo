module rawgo.local/examples/sovereign-vf2-isomorphism

go 1.27.3

require (
	rawgo.local/primitives/graph v0.1.0
	rawgo.local/primitives/johnson v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/tarjan v0.1.0
	rawgo.local/primitives/vf2 v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/johnson => ../../primitives/johnson
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tarjan => ../../primitives/tarjan
	rawgo.local/primitives/vf2 => ../../primitives/vf2
	rawgo.local/primitives/view => ../../primitives/view
)
