module github.com/ericsonweah/rawgo/examples/sovereign-disaster-response

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/delaunay v0.1.0
	github.com/ericsonweah/rawgo/primitives/fountain v0.2.0
	github.com/ericsonweah/rawgo/primitives/geo v0.1.0
	github.com/ericsonweah/rawgo/primitives/provenance v0.1.0
	github.com/ericsonweah/rawgo/primitives/queueing v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/delaunay => ../../primitives/delaunay
	github.com/ericsonweah/rawgo/primitives/fountain => ../../primitives/fountain
	github.com/ericsonweah/rawgo/primitives/geo => ../../primitives/geo
	github.com/ericsonweah/rawgo/primitives/provenance => ../../primitives/provenance
	github.com/ericsonweah/rawgo/primitives/queueing => ../../primitives/queueing
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
