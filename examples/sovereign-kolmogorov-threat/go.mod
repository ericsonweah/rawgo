module rawgo.local/examples/sovereign-kolmogorov-threat

go 1.27

require (
	rawgo.local/primitives/chordal v0.0.0
	rawgo.local/primitives/ergodic v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/kolmogorov v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tsdb v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/waf v0.0.0
)

replace (
	rawgo.local/primitives/chordal => ../../primitives/chordal
	rawgo.local/primitives/ergodic => ../../primitives/ergodic
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/kolmogorov => ../../primitives/kolmogorov
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tsdb => ../../primitives/tsdb
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/waf => ../../primitives/waf
)
