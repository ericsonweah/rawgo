module github.com/ericsonweah/rawgo/examples/sovereign-voronoi-cvt

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/delaunay v0.0.0
	github.com/ericsonweah/rawgo/primitives/eikonal v0.0.0
	github.com/ericsonweah/rawgo/primitives/fem v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/voronoi v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/delaunay => ../../primitives/delaunay
	github.com/ericsonweah/rawgo/primitives/eikonal => ../../primitives/eikonal
	github.com/ericsonweah/rawgo/primitives/fem => ../../primitives/fem
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/voronoi => ../../primitives/voronoi
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
