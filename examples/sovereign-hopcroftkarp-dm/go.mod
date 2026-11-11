module rawgo.local/examples/sovereign-hopcroftkarp-dm

go 1.27.3

require (
	rawgo.local/primitives/dinic v0.1.0
	rawgo.local/primitives/hopcroftkarp v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/matching v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/tarjan v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/dinic => ../../primitives/dinic
	rawgo.local/primitives/hopcroftkarp => ../../primitives/hopcroftkarp
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tarjan => ../../primitives/tarjan
	rawgo.local/primitives/view => ../../primitives/view
)
