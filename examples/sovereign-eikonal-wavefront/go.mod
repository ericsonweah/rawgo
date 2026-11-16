module github.com/ericsonweah/rawgo/examples/sovereign-eikonal-wavefront

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/delaunay v0.1.0
	github.com/ericsonweah/rawgo/primitives/eikonal v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/spatial v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/waveeq v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/delaunay => ../../primitives/delaunay
	github.com/ericsonweah/rawgo/primitives/eikonal => ../../primitives/eikonal
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/spatial => ../../primitives/spatial
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/waveeq => ../../primitives/waveeq
)
