module rawgo.local/examples/sovereign-semiconductor-fab

go 1.27

require (
	rawgo.local/primitives/control v0.0.0
	rawgo.local/primitives/delaunay v0.0.0
	rawgo.local/primitives/provenance v0.0.0
	rawgo.local/primitives/queueing v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tsdb v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/delaunay => ../../primitives/delaunay
	rawgo.local/primitives/provenance => ../../primitives/provenance
	rawgo.local/primitives/queueing => ../../primitives/queueing
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tsdb => ../../primitives/tsdb
	rawgo.local/primitives/view => ../../primitives/view
)
