module github.com/ericsonweah/rawgo/examples/sovereign-pushrelabel-cut

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.2.0
	github.com/ericsonweah/rawgo/primitives/pushrelabel v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/tutte v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/pushrelabel => ../../primitives/pushrelabel
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tutte => ../../primitives/tutte
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
