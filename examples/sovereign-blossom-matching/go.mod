module rawgo.local/examples/sovereign-blossom-matching

go 1.27.3

require (
	rawgo.local/primitives/blossom v0.0.0
	rawgo.local/primitives/karger v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/matching v0.0.0
	rawgo.local/primitives/mincostflow v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/blossom => ../../primitives/blossom
	rawgo.local/primitives/karger => ../../primitives/karger
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/mincostflow => ../../primitives/mincostflow
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
