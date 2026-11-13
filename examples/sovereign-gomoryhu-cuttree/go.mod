module github.com/ericsonweah/rawgo/examples/sovereign-gomoryhu-cuttree

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/gomoryhu v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/mesh v0.0.0
	github.com/ericsonweah/rawgo/primitives/pushrelabel v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/tutte v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/gomoryhu => ../../primitives/gomoryhu
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mesh => ../../primitives/mesh
	github.com/ericsonweah/rawgo/primitives/pushrelabel => ../../primitives/pushrelabel
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tutte => ../../primitives/tutte
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
