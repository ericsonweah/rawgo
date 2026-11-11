module rawgo.local/examples/sovereign-cyber-changepoint

go 1.27

require (
	rawgo.local/primitives/aho v0.0.0
	rawgo.local/primitives/changepoint v0.0.0
	rawgo.local/primitives/hypergraph v0.0.0
	rawgo.local/primitives/kolmogorov v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/security v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/aho => ../../primitives/aho
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/hypergraph => ../../primitives/hypergraph
	rawgo.local/primitives/kolmogorov => ../../primitives/kolmogorov
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/security => ../../primitives/security
	rawgo.local/primitives/view => ../../primitives/view
)
