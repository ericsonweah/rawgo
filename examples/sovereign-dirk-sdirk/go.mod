module rawgo.local/examples/sovereign-dirk-sdirk

go 1.27.3

require (
	rawgo.local/primitives/dirk v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/ode v0.1.0
	rawgo.local/primitives/radau v0.1.0
	rawgo.local/primitives/rosenbrock v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/dirk => ../../primitives/dirk
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/radau => ../../primitives/radau
	rawgo.local/primitives/rosenbrock => ../../primitives/rosenbrock
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
