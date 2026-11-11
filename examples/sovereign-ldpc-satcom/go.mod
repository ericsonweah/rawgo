module rawgo.local/examples/sovereign-ldpc-satcom

go 1.27.3

require (
	rawgo.local/primitives/arithcode v0.0.0
	rawgo.local/primitives/bdf v0.0.0
	rawgo.local/primitives/fountain v0.0.0
	rawgo.local/primitives/ldpc v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/voronoi v0.0.0
)

replace (
	rawgo.local/primitives/arithcode => ../../primitives/arithcode
	rawgo.local/primitives/bdf => ../../primitives/bdf
	rawgo.local/primitives/fountain => ../../primitives/fountain
	rawgo.local/primitives/ldpc => ../../primitives/ldpc
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/voronoi => ../../primitives/voronoi
)
