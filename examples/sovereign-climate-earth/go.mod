module github.com/ericsonweah/rawgo/examples/sovereign-climate-earth

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/geo v0.1.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/sde v0.1.0
	github.com/ericsonweah/rawgo/primitives/tda v0.1.0
	github.com/ericsonweah/rawgo/primitives/tsdb v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
	github.com/ericsonweah/rawgo/primitives/wavelet v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/geo => ../../primitives/geo
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sde => ../../primitives/sde
	github.com/ericsonweah/rawgo/primitives/tda => ../../primitives/tda
	github.com/ericsonweah/rawgo/primitives/tsdb => ../../primitives/tsdb
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/wavelet => ../../primitives/wavelet
)
