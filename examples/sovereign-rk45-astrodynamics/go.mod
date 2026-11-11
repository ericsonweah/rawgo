module rawgo.local/examples/sovereign-rk45-astrodynamics

go 1.27.3

require (
	rawgo.local/primitives/eikonal v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/ode v0.0.0
	rawgo.local/primitives/rk45 v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/eikonal => ../../primitives/eikonal
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/rk45 => ../../primitives/rk45
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
