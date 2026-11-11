module rawgo.local/examples/sovereign-cca-multimodal

go 1.27

require (
	rawgo.local/primitives/analytics v0.0.0
	rawgo.local/primitives/cca v0.0.0
	rawgo.local/primitives/ica v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/analytics => ../../primitives/analytics
	rawgo.local/primitives/cca => ../../primitives/cca
	rawgo.local/primitives/ica => ../../primitives/ica
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
