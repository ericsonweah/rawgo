module github.com/ericsonweah/rawgo/examples/sovereign-dlx-exactcover

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/dlx v0.1.0
	github.com/ericsonweah/rawgo/primitives/hopcroftkarp v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.11.0
	github.com/ericsonweah/rawgo/primitives/router v0.1.0
	github.com/ericsonweah/rawgo/primitives/solver v0.1.0
	github.com/ericsonweah/rawgo/primitives/vf2 v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dlx => ../../primitives/dlx
	github.com/ericsonweah/rawgo/primitives/hopcroftkarp => ../../primitives/hopcroftkarp
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/vf2 => ../../primitives/vf2
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
