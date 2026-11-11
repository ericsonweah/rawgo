module rawgo.local/examples/sovereign-disaster-response

go 1.27

require (
	rawgo.local/primitives/delaunay v0.1.0
	rawgo.local/primitives/fountain v0.1.0
	rawgo.local/primitives/geo v0.1.0
	rawgo.local/primitives/provenance v0.1.0
	rawgo.local/primitives/queueing v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/delaunay => ../../primitives/delaunay
	rawgo.local/primitives/fountain => ../../primitives/fountain
	rawgo.local/primitives/geo => ../../primitives/geo
	rawgo.local/primitives/provenance => ../../primitives/provenance
	rawgo.local/primitives/queueing => ../../primitives/queueing
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
