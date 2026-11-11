module rawgo.local/examples/sovereign-vortex-aerodynamics

go 1.27

require (
	rawgo.local/primitives/lbm v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sim v0.0.0
	rawgo.local/primitives/sph v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/vortex v0.0.0
)

replace (
	rawgo.local/primitives/lbm => ../../primitives/lbm
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sim => ../../primitives/sim
	rawgo.local/primitives/sph => ../../primitives/sph
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/vortex => ../../primitives/vortex
)
