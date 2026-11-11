module rawgo.local/examples/sovereign-karger-mincut

go 1.27

require (
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/karger v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/pushrelabel v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/stoerwagner v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/karger => ../../primitives/karger
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/pushrelabel => ../../primitives/pushrelabel
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/stoerwagner => ../../primitives/stoerwagner
	rawgo.local/primitives/view => ../../primitives/view
)
