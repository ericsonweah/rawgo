module rawgo.local/examples/sovereign-logistics-twin

go 1.27

require (
	rawgo.local/primitives/causal v0.1.0
	rawgo.local/primitives/mechanism v0.1.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/pareto v0.1.0
	rawgo.local/primitives/pgm v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sim v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/causal => ../../primitives/causal
	rawgo.local/primitives/mechanism => ../../primitives/mechanism
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/pareto => ../../primitives/pareto
	rawgo.local/primitives/pgm => ../../primitives/pgm
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sim => ../../primitives/sim
	rawgo.local/primitives/view => ../../primitives/view
)
