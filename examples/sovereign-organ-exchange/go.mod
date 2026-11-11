module rawgo.local/examples/sovereign-organ-exchange

go 1.27

require (
	rawgo.local/primitives/matching v0.0.0
	rawgo.local/primitives/provenance v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/scheduler v0.0.0
	rawgo.local/primitives/shapley v0.0.0
	rawgo.local/primitives/treewidth v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/provenance => ../../primitives/provenance
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/scheduler => ../../primitives/scheduler
	rawgo.local/primitives/shapley => ../../primitives/shapley
	rawgo.local/primitives/treewidth => ../../primitives/treewidth
	rawgo.local/primitives/view => ../../primitives/view
)
