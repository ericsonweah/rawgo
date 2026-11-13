module github.com/ericsonweah/rawgo/examples/sovereign-bitap-myers

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/automata v0.1.0
	github.com/ericsonweah/rawgo/primitives/bitap v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.11.0
	github.com/ericsonweah/rawgo/primitives/ntt v0.1.0
	github.com/ericsonweah/rawgo/primitives/polar v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/automata => ../../primitives/automata
	github.com/ericsonweah/rawgo/primitives/bitap => ../../primitives/bitap
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/ntt => ../../primitives/ntt
	github.com/ericsonweah/rawgo/primitives/polar => ../../primitives/polar
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
