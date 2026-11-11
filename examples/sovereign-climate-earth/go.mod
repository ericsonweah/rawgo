module rawgo.local/examples/sovereign-climate-earth

go 1.27

require (
	rawgo.local/primitives/geo v0.1.0
	rawgo.local/primitives/ode v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sde v0.1.0
	rawgo.local/primitives/tda v0.1.0
	rawgo.local/primitives/tsdb v0.1.0
	rawgo.local/primitives/view v0.1.0
	rawgo.local/primitives/wavelet v0.1.0
)

replace (
	rawgo.local/primitives/geo => ../../primitives/geo
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sde => ../../primitives/sde
	rawgo.local/primitives/tda => ../../primitives/tda
	rawgo.local/primitives/tsdb => ../../primitives/tsdb
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/wavelet => ../../primitives/wavelet
)
