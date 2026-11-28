module github.com/ericsonweah/rawgo/examples/sovereign-porous-cfd

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/delaunay v0.1.1
	github.com/ericsonweah/rawgo/primitives/geo v0.1.1
	github.com/ericsonweah/rawgo/primitives/lbm v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/sim v0.3.1
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/delaunay => ../../primitives/delaunay
	github.com/ericsonweah/rawgo/primitives/geo => ../../primitives/geo
	github.com/ericsonweah/rawgo/primitives/lbm => ../../primitives/lbm
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sim => ../../primitives/sim
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
