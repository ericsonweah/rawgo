module github.com/ericsonweah/rawgo/examples/sovereign-ldpc-satcom

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/arithcode v0.2.0
	github.com/ericsonweah/rawgo/primitives/bdf v0.1.0
	github.com/ericsonweah/rawgo/primitives/fountain v0.2.0
	github.com/ericsonweah/rawgo/primitives/ldpc v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/voronoi v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/arithcode => ../../primitives/arithcode
	github.com/ericsonweah/rawgo/primitives/bdf => ../../primitives/bdf
	github.com/ericsonweah/rawgo/primitives/fountain => ../../primitives/fountain
	github.com/ericsonweah/rawgo/primitives/ldpc => ../../primitives/ldpc
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/voronoi => ../../primitives/voronoi
)
