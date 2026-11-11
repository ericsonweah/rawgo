module rawgo.local/examples/sovereign-planetary-gossip

go 1.27

require (
	rawgo.local/primitives/ergodic v0.0.0
	rawgo.local/primitives/gossip v0.0.0
	rawgo.local/primitives/kolmogorov v0.0.0
	rawgo.local/primitives/matching v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/waf v0.0.0
)

replace (
	rawgo.local/primitives/ergodic => ../../primitives/ergodic
	rawgo.local/primitives/gossip => ../../primitives/gossip
	rawgo.local/primitives/kolmogorov => ../../primitives/kolmogorov
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/waf => ../../primitives/waf
)
