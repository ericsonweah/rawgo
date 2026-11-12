module rawgo.local/examples/sovereign-bronkerbosch-clique

go 1.27

require (
	rawgo.local/primitives/bronkerbosch v0.0.0
	rawgo.local/primitives/dlx v0.0.0
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/planarity v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/vf2 v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bronkerbosch => ../../primitives/bronkerbosch
	rawgo.local/primitives/dlx => ../../primitives/dlx
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/planarity => ../../primitives/planarity
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/vf2 => ../../primitives/vf2
	rawgo.local/primitives/view => ../../primitives/view
)
