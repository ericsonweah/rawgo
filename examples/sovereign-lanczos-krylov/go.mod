module rawgo.local/examples/sovereign-lanczos-krylov

go 1.27.3

require (
	rawgo.local/primitives/dmd v0.0.0
	rawgo.local/primitives/lanczos v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/rpca v0.0.0
	rawgo.local/primitives/spectral v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/dmd => ../../primitives/dmd
	rawgo.local/primitives/lanczos => ../../primitives/lanczos
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/rpca => ../../primitives/rpca
	rawgo.local/primitives/spectral => ../../primitives/spectral
	rawgo.local/primitives/view => ../../primitives/view
)
