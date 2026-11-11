module rawgo.local/examples/sovereign-smc-bayesopt

go 1.27

require (
	rawgo.local/primitives/anomaly v0.0.0
	rawgo.local/primitives/gp v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/particlefilter v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/anomaly => ../../primitives/anomaly
	rawgo.local/primitives/gp => ../../primitives/gp
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/particlefilter => ../../primitives/particlefilter
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
