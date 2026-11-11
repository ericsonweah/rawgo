module rawgo.local/examples/sovereign-radau-dae

go 1.27.3

require (
	rawgo.local/primitives/bdf v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/ode v0.0.0
	rawgo.local/primitives/radau v0.0.0
	rawgo.local/primitives/rk45 v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bdf => ../../primitives/bdf
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/radau => ../../primitives/radau
	rawgo.local/primitives/rk45 => ../../primitives/rk45
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
