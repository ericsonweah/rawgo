module github.com/ericsonweah/rawgo/examples/sovereign-semiconductor-fab

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/control v0.0.0
	github.com/ericsonweah/rawgo/primitives/delaunay v0.0.0
	github.com/ericsonweah/rawgo/primitives/provenance v0.0.0
	github.com/ericsonweah/rawgo/primitives/queueing v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/tsdb v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/delaunay => ../../primitives/delaunay
	github.com/ericsonweah/rawgo/primitives/provenance => ../../primitives/provenance
	github.com/ericsonweah/rawgo/primitives/queueing => ../../primitives/queueing
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tsdb => ../../primitives/tsdb
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
