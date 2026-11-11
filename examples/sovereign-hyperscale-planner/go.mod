module rawgo.local/examples/sovereign-hyperscale-planner

go 1.27

require (
	rawgo.local/primitives/access v0.1.0
	rawgo.local/primitives/lattice v0.1.0
	rawgo.local/primitives/netcalc v0.1.0
	rawgo.local/primitives/provenance v0.1.0
	rawgo.local/primitives/queueing v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/scheduler v0.1.0
	rawgo.local/primitives/servicemesh v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/access => ../../primitives/access
	rawgo.local/primitives/lattice => ../../primitives/lattice
	rawgo.local/primitives/netcalc => ../../primitives/netcalc
	rawgo.local/primitives/provenance => ../../primitives/provenance
	rawgo.local/primitives/queueing => ../../primitives/queueing
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/scheduler => ../../primitives/scheduler
	rawgo.local/primitives/servicemesh => ../../primitives/servicemesh
	rawgo.local/primitives/view => ../../primitives/view
)
