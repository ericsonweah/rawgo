module github.com/ericsonweah/rawgo/examples/sovereign-fmm-multipole

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bem v0.0.0
	github.com/ericsonweah/rawgo/primitives/fmm v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/spatial v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/voronoi v0.0.0
	github.com/ericsonweah/rawgo/primitives/vortex v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bem => ../../primitives/bem
	github.com/ericsonweah/rawgo/primitives/fmm => ../../primitives/fmm
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/spatial => ../../primitives/spatial
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/voronoi => ../../primitives/voronoi
	github.com/ericsonweah/rawgo/primitives/vortex => ../../primitives/vortex
)
