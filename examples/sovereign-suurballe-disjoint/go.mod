module rawgo.local/examples/sovereign-suurballe-disjoint

go 1.27.3

require (
	rawgo.local/primitives/dinic v0.0.0
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/johnson v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/suurballe v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/dinic => ../../primitives/dinic
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/johnson => ../../primitives/johnson
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/suurballe => ../../primitives/suurballe
	rawgo.local/primitives/view => ../../primitives/view
)
