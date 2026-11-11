module rawgo.local/examples/sovereign-dlx-exactcover

go 1.27.3

require (
	rawgo.local/primitives/dlx v0.1.0
	rawgo.local/primitives/hopcroftkarp v0.1.0
	rawgo.local/primitives/live v0.11.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/solver v0.1.0
	rawgo.local/primitives/vf2 v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/dlx => ../../primitives/dlx
	rawgo.local/primitives/hopcroftkarp => ../../primitives/hopcroftkarp
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/solver => ../../primitives/solver
	rawgo.local/primitives/vf2 => ../../primitives/vf2
	rawgo.local/primitives/view => ../../primitives/view
)
