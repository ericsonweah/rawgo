module rawgo.local/examples/sovereign-dinic-maxflow

go 1.27.3

require (
	rawgo.local/primitives/dinic v0.0.0
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/pushrelabel v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/stoerwagner v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/dinic => ../../primitives/dinic
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/pushrelabel => ../../primitives/pushrelabel
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/stoerwagner => ../../primitives/stoerwagner
	rawgo.local/primitives/view => ../../primitives/view
)
