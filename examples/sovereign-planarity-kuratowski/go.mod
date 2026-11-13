module github.com/ericsonweah/rawgo/examples/sovereign-planarity-kuratowski

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/graph v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/planarity v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/tutte v0.0.0
	github.com/ericsonweah/rawgo/primitives/vf2 v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/planarity => ../../primitives/planarity
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tutte => ../../primitives/tutte
	github.com/ericsonweah/rawgo/primitives/vf2 => ../../primitives/vf2
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
