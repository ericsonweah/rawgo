module rawgo.local/examples/sovereign-bitap-myers

go 1.27.3

require (
	rawgo.local/primitives/automata v0.1.0
	rawgo.local/primitives/bitap v0.1.0
	rawgo.local/primitives/live v0.11.0
	rawgo.local/primitives/ntt v0.1.0
	rawgo.local/primitives/polar v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/automata => ../../primitives/automata
	rawgo.local/primitives/bitap => ../../primitives/bitap
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ntt => ../../primitives/ntt
	rawgo.local/primitives/polar => ../../primitives/polar
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
