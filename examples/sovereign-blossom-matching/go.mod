module github.com/ericsonweah/rawgo/examples/sovereign-blossom-matching

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/blossom v0.0.0
	github.com/ericsonweah/rawgo/primitives/karger v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/matching v0.0.0
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/blossom => ../../primitives/blossom
	github.com/ericsonweah/rawgo/primitives/karger => ../../primitives/karger
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
