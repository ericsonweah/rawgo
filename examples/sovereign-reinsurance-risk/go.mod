module github.com/ericsonweah/rawgo/examples/sovereign-reinsurance-risk

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/access v0.3.0
	github.com/ericsonweah/rawgo/primitives/analytics v0.1.0
	github.com/ericsonweah/rawgo/primitives/evt v0.2.0
	github.com/ericsonweah/rawgo/primitives/fca v0.1.0
	github.com/ericsonweah/rawgo/primitives/monitor v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/shapley v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/access => ../../primitives/access
	github.com/ericsonweah/rawgo/primitives/analytics => ../../primitives/analytics
	github.com/ericsonweah/rawgo/primitives/evt => ../../primitives/evt
	github.com/ericsonweah/rawgo/primitives/fca => ../../primitives/fca
	github.com/ericsonweah/rawgo/primitives/monitor => ../../primitives/monitor
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/shapley => ../../primitives/shapley
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
