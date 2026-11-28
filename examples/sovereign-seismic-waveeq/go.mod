module github.com/ericsonweah/rawgo/examples/sovereign-seismic-waveeq

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/changepoint v0.1.0
	github.com/ericsonweah/rawgo/primitives/dsp v0.1.0
	github.com/ericsonweah/rawgo/primitives/fem v0.3.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/waveeq v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/fem => ../../primitives/fem
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/waveeq => ../../primitives/waveeq
)
