module github.com/ericsonweah/rawgo/examples/sovereign-smc-bayesopt

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/anomaly v0.0.0
	github.com/ericsonweah/rawgo/primitives/gp v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/opt v0.0.0
	github.com/ericsonweah/rawgo/primitives/particlefilter v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/anomaly => ../../primitives/anomaly
	github.com/ericsonweah/rawgo/primitives/gp => ../../primitives/gp
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/particlefilter => ../../primitives/particlefilter
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
