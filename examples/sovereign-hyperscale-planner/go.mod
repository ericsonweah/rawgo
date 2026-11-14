module github.com/ericsonweah/rawgo/examples/sovereign-hyperscale-planner

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/access v0.1.0
	github.com/ericsonweah/rawgo/primitives/lattice v0.1.0
	github.com/ericsonweah/rawgo/primitives/netcalc v0.1.0
	github.com/ericsonweah/rawgo/primitives/provenance v0.1.0
	github.com/ericsonweah/rawgo/primitives/queueing v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/scheduler v0.1.0
	github.com/ericsonweah/rawgo/primitives/servicemesh v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/access => ../../primitives/access
	github.com/ericsonweah/rawgo/primitives/lattice => ../../primitives/lattice
	github.com/ericsonweah/rawgo/primitives/netcalc => ../../primitives/netcalc
	github.com/ericsonweah/rawgo/primitives/provenance => ../../primitives/provenance
	github.com/ericsonweah/rawgo/primitives/queueing => ../../primitives/queueing
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/scheduler => ../../primitives/scheduler
	github.com/ericsonweah/rawgo/primitives/servicemesh => ../../primitives/servicemesh
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
