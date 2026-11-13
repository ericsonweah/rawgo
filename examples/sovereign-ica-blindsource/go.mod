module github.com/ericsonweah/rawgo/examples/sovereign-ica-blindsource

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/changepoint v0.1.0
	github.com/ericsonweah/rawgo/primitives/dsp v0.1.0
	github.com/ericsonweah/rawgo/primitives/ica v0.1.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/ica => ../../primitives/ica
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
