module rawgo.local/examples/sovereign-rosenbrock-stiff

go 1.27.3

require (
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/ode v0.1.0
	rawgo.local/primitives/pade v0.1.0
	rawgo.local/primitives/radau v0.1.0
	rawgo.local/primitives/rosenbrock v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/pade => ../../primitives/pade
	rawgo.local/primitives/radau => ../../primitives/radau
	rawgo.local/primitives/rosenbrock => ../../primitives/rosenbrock
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
