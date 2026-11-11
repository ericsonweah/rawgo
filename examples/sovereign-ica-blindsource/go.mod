module rawgo.local/examples/sovereign-ica-blindsource

go 1.27

require (
	rawgo.local/primitives/changepoint v0.1.0
	rawgo.local/primitives/dsp v0.1.0
	rawgo.local/primitives/ica v0.1.0
	rawgo.local/primitives/kalmansmooth v0.1.0
	rawgo.local/primitives/live v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/dsp => ../../primitives/dsp
	rawgo.local/primitives/ica => ../../primitives/ica
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
