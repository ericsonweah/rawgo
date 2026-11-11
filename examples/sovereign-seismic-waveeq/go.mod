module rawgo.local/examples/sovereign-seismic-waveeq

go 1.27

require (
	rawgo.local/primitives/changepoint v0.0.0
	rawgo.local/primitives/dsp v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/waveeq v0.0.0
)

replace (
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/dsp => ../../primitives/dsp
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/waveeq => ../../primitives/waveeq
)
