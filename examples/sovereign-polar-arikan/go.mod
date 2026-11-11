module rawgo.local/examples/sovereign-polar-arikan

go 1.27.3

require (
	rawgo.local/primitives/arithcode v0.1.0
	rawgo.local/primitives/erasure v0.1.0
	rawgo.local/primitives/ldpc v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/polar v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/arithcode => ../../primitives/arithcode
	rawgo.local/primitives/erasure => ../../primitives/erasure
	rawgo.local/primitives/ldpc => ../../primitives/ldpc
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/polar => ../../primitives/polar
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
