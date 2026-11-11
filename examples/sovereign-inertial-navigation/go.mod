module rawgo.local/examples/sovereign-inertial-navigation

go 1.27

require (
	rawgo.local/primitives/copula v0.0.0
	rawgo.local/primitives/ergodic v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/kolmogorov v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tsdb v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/copula => ../../primitives/copula
	rawgo.local/primitives/ergodic => ../../primitives/ergodic
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/kolmogorov => ../../primitives/kolmogorov
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tsdb => ../../primitives/tsdb
	rawgo.local/primitives/view => ../../primitives/view
)
