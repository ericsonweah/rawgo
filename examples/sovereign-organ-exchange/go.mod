module github.com/ericsonweah/rawgo/examples/sovereign-organ-exchange

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/matching v0.0.0
	github.com/ericsonweah/rawgo/primitives/provenance v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/scheduler v0.0.0
	github.com/ericsonweah/rawgo/primitives/shapley v0.0.0
	github.com/ericsonweah/rawgo/primitives/treewidth v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/provenance => ../../primitives/provenance
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/scheduler => ../../primitives/scheduler
	github.com/ericsonweah/rawgo/primitives/shapley => ../../primitives/shapley
	github.com/ericsonweah/rawgo/primitives/treewidth => ../../primitives/treewidth
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
