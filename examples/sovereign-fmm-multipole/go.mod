module rawgo.local/examples/sovereign-fmm-multipole

go 1.27

require (
	rawgo.local/primitives/bem v0.0.0
	rawgo.local/primitives/fmm v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/spatial v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/voronoi v0.0.0
	rawgo.local/primitives/vortex v0.0.0
)

replace (
	rawgo.local/primitives/bem => ../../primitives/bem
	rawgo.local/primitives/fmm => ../../primitives/fmm
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/spatial => ../../primitives/spatial
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/voronoi => ../../primitives/voronoi
	rawgo.local/primitives/vortex => ../../primitives/vortex
)
