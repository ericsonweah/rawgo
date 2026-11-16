module github.com/ericsonweah/rawgo/examples/sovereign-planetary-gossip

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/ergodic v0.1.0
	github.com/ericsonweah/rawgo/primitives/gossip v0.2.0
	github.com/ericsonweah/rawgo/primitives/kolmogorov v0.1.0
	github.com/ericsonweah/rawgo/primitives/matching v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/waf v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/ergodic => ../../primitives/ergodic
	github.com/ericsonweah/rawgo/primitives/gossip => ../../primitives/gossip
	github.com/ericsonweah/rawgo/primitives/kolmogorov => ../../primitives/kolmogorov
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/waf => ../../primitives/waf
)
