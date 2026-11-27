module github.com/ericsonweah/rawgo/examples/sovereign-bicgstab-krylov

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/arnoldi v0.1.0
	github.com/ericsonweah/rawgo/primitives/bicgstab v0.1.0
	github.com/ericsonweah/rawgo/primitives/lanczos v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/solver v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/arnoldi => ../../primitives/arnoldi
	github.com/ericsonweah/rawgo/primitives/bicgstab => ../../primitives/bicgstab
	github.com/ericsonweah/rawgo/primitives/lanczos => ../../primitives/lanczos
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
