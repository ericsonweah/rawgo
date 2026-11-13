module github.com/ericsonweah/rawgo/examples/sovereign-logistics-twin

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/causal v0.1.0
	github.com/ericsonweah/rawgo/primitives/mechanism v0.1.0
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/pareto v0.1.0
	github.com/ericsonweah/rawgo/primitives/pgm v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/sim v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/causal => ../../primitives/causal
	github.com/ericsonweah/rawgo/primitives/mechanism => ../../primitives/mechanism
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/pareto => ../../primitives/pareto
	github.com/ericsonweah/rawgo/primitives/pgm => ../../primitives/pgm
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sim => ../../primitives/sim
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
