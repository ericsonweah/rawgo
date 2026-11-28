module github.com/ericsonweah/rawgo/examples/sovereign-cyber-changepoint

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/aho v0.2.0
	github.com/ericsonweah/rawgo/primitives/changepoint v0.1.0
	github.com/ericsonweah/rawgo/primitives/hypergraph v0.1.0
	github.com/ericsonweah/rawgo/primitives/kolmogorov v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/security v0.2.1
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/aho => ../../primitives/aho
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/hypergraph => ../../primitives/hypergraph
	github.com/ericsonweah/rawgo/primitives/kolmogorov => ../../primitives/kolmogorov
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/security => ../../primitives/security
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
