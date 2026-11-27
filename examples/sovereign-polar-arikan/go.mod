module github.com/ericsonweah/rawgo/examples/sovereign-polar-arikan

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/arithcode v0.2.0
	github.com/ericsonweah/rawgo/primitives/erasure v0.2.0
	github.com/ericsonweah/rawgo/primitives/ldpc v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/polar v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/arithcode => ../../primitives/arithcode
	github.com/ericsonweah/rawgo/primitives/erasure => ../../primitives/erasure
	github.com/ericsonweah/rawgo/primitives/ldpc => ../../primitives/ldpc
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/polar => ../../primitives/polar
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
