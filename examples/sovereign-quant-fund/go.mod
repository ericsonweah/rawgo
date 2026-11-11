module rawgo.local/examples/sovereign-quant-fund

go 1.27

require (
	rawgo.local/primitives/causal v0.1.0
	rawgo.local/primitives/gametheory v0.1.0
	rawgo.local/primitives/mechanism v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/pareto v0.1.0
	rawgo.local/primitives/pgm v0.1.0
	rawgo.local/primitives/sde v0.1.0
)

replace (
	rawgo.local/primitives/causal => ../../primitives/causal
	rawgo.local/primitives/gametheory => ../../primitives/gametheory
	rawgo.local/primitives/mechanism => ../../primitives/mechanism
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/pareto => ../../primitives/pareto
	rawgo.local/primitives/pgm => ../../primitives/pgm
	rawgo.local/primitives/sde => ../../primitives/sde
)
