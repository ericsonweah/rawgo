module github.com/ericsonweah/rawgo/examples/sovereign-inertial-navigation

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/copula v0.0.0
	github.com/ericsonweah/rawgo/primitives/ergodic v0.0.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.0.0
	github.com/ericsonweah/rawgo/primitives/kolmogorov v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/tsdb v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/copula => ../../primitives/copula
	github.com/ericsonweah/rawgo/primitives/ergodic => ../../primitives/ergodic
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/kolmogorov => ../../primitives/kolmogorov
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tsdb => ../../primitives/tsdb
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
