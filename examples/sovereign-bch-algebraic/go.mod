module rawgo.local/examples/sovereign-bch-algebraic

go 1.27

require (
	rawgo.local/primitives/bch v0.0.0
	rawgo.local/primitives/erasure v0.0.0
	rawgo.local/primitives/ldpc v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/polar v0.0.0
	rawgo.local/primitives/reedsolomon v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bch => ../../primitives/bch
	rawgo.local/primitives/erasure => ../../primitives/erasure
	rawgo.local/primitives/ldpc => ../../primitives/ldpc
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/polar => ../../primitives/polar
	rawgo.local/primitives/reedsolomon => ../../primitives/reedsolomon
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
