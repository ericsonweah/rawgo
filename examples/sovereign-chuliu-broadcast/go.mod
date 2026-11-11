module rawgo.local/examples/sovereign-chuliu-broadcast

go 1.27.3

require (
	rawgo.local/primitives/chuliu v0.0.0
	rawgo.local/primitives/dinic v0.0.0
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/johnson v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/chuliu => ../../primitives/chuliu
	rawgo.local/primitives/dinic => ../../primitives/dinic
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/johnson => ../../primitives/johnson
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
