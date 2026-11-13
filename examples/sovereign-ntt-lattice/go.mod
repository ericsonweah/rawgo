module github.com/ericsonweah/rawgo/examples/sovereign-ntt-lattice

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/ldpc v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/ntt v0.0.0
	github.com/ericsonweah/rawgo/primitives/polar v0.0.0
	github.com/ericsonweah/rawgo/primitives/pqc v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/ldpc => ../../primitives/ldpc
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/ntt => ../../primitives/ntt
	github.com/ericsonweah/rawgo/primitives/polar => ../../primitives/polar
	github.com/ericsonweah/rawgo/primitives/pqc => ../../primitives/pqc
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
