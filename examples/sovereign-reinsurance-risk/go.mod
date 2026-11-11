module rawgo.local/examples/sovereign-reinsurance-risk

go 1.27

require (
	rawgo.local/primitives/access v0.1.0
	rawgo.local/primitives/analytics v0.1.0
	rawgo.local/primitives/evt v0.1.0
	rawgo.local/primitives/fca v0.1.0
	rawgo.local/primitives/monitor v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/shapley v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/access => ../../primitives/access
	rawgo.local/primitives/analytics => ../../primitives/analytics
	rawgo.local/primitives/evt => ../../primitives/evt
	rawgo.local/primitives/fca => ../../primitives/fca
	rawgo.local/primitives/monitor => ../../primitives/monitor
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/shapley => ../../primitives/shapley
	rawgo.local/primitives/view => ../../primitives/view
)
