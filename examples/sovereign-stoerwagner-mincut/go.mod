module rawgo.local/examples/sovereign-stoerwagner-mincut

go 1.27

require (
	rawgo.local/primitives/gomoryhu v0.0.0
	rawgo.local/primitives/graph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mincostflow v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/stoerwagner v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/gomoryhu => ../../primitives/gomoryhu
	rawgo.local/primitives/graph => ../../primitives/graph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/stoerwagner => ../../primitives/stoerwagner
	rawgo.local/primitives/view => ../../primitives/view
)
