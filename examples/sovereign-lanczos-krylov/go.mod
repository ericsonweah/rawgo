module github.com/ericsonweah/rawgo/examples/sovereign-lanczos-krylov

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/dmd v0.0.0
	github.com/ericsonweah/rawgo/primitives/lanczos v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/rpca v0.0.0
	github.com/ericsonweah/rawgo/primitives/spectral v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dmd => ../../primitives/dmd
	github.com/ericsonweah/rawgo/primitives/lanczos => ../../primitives/lanczos
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/rpca => ../../primitives/rpca
	github.com/ericsonweah/rawgo/primitives/spectral => ../../primitives/spectral
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
