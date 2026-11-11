module rawgo.local/examples/sovereign-ntt-lattice

go 1.27

require (
	rawgo.local/primitives/ldpc v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/ntt v0.0.0
	rawgo.local/primitives/polar v0.0.0
	rawgo.local/primitives/pqc v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/ldpc => ../../primitives/ldpc
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ntt => ../../primitives/ntt
	rawgo.local/primitives/polar => ../../primitives/polar
	rawgo.local/primitives/pqc => ../../primitives/pqc
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
