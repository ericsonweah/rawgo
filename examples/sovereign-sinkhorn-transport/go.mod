module github.com/ericsonweah/rawgo/examples/sovereign-sinkhorn-transport

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/copula v0.2.0
	github.com/ericsonweah/rawgo/primitives/infogeo v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/sinkhorn v0.3.1
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/copula => ../../primitives/copula
	github.com/ericsonweah/rawgo/primitives/infogeo => ../../primitives/infogeo
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sinkhorn => ../../primitives/sinkhorn
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
