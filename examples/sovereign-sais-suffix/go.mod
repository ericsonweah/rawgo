module rawgo.local/examples/sovereign-sais-suffix

go 1.27.3

require (
	rawgo.local/primitives/bwt v0.1.0
	rawgo.local/primitives/csa v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/lz77 v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sais v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/bwt => ../../primitives/bwt
	rawgo.local/primitives/csa => ../../primitives/csa
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lz77 => ../../primitives/lz77
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sais => ../../primitives/sais
	rawgo.local/primitives/view => ../../primitives/view
)
