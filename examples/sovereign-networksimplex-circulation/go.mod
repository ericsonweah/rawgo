module rawgo.local/examples/sovereign-networksimplex-circulation

go 1.27.3

require (
	rawgo.local/primitives/dinic v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/mincostflow v0.1.0
	rawgo.local/primitives/networksimplex v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/yen v0.1.0
)

replace (
	rawgo.local/primitives/dinic => ../../primitives/dinic
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/networksimplex => ../../primitives/networksimplex
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/yen => ../../primitives/yen
)
