module github.com/ericsonweah/rawgo/examples/sovereign-cca-multimodal

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/analytics v0.1.0
	github.com/ericsonweah/rawgo/primitives/cca v0.1.0
	github.com/ericsonweah/rawgo/primitives/ica v0.1.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/analytics => ../../primitives/analytics
	github.com/ericsonweah/rawgo/primitives/cca => ../../primitives/cca
	github.com/ericsonweah/rawgo/primitives/ica => ../../primitives/ica
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
