module github.com/ericsonweah/rawgo/examples/sovereign-mincostflow-backbone

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/sharding v0.0.0
	github.com/ericsonweah/rawgo/primitives/tutte v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sharding => ../../primitives/sharding
	github.com/ericsonweah/rawgo/primitives/tutte => ../../primitives/tutte
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
