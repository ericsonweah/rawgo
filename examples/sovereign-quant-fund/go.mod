module github.com/ericsonweah/rawgo/examples/sovereign-quant-fund

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/causal v0.2.0
	github.com/ericsonweah/rawgo/primitives/gametheory v0.1.0
	github.com/ericsonweah/rawgo/primitives/mechanism v0.1.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/pareto v0.1.0
	github.com/ericsonweah/rawgo/primitives/pgm v0.1.0
	github.com/ericsonweah/rawgo/primitives/sde v0.4.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/causal => ../../primitives/causal
	github.com/ericsonweah/rawgo/primitives/gametheory => ../../primitives/gametheory
	github.com/ericsonweah/rawgo/primitives/mechanism => ../../primitives/mechanism
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/pareto => ../../primitives/pareto
	github.com/ericsonweah/rawgo/primitives/pgm => ../../primitives/pgm
	github.com/ericsonweah/rawgo/primitives/sde => ../../primitives/sde
)
