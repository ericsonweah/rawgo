module rawgo.local/examples/sovereign-changepoint-radar

go 1.27

require (
	rawgo.local/primitives/changepoint v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/monitor v0.0.0
	rawgo.local/primitives/particlefilter v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/monitor => ../../primitives/monitor
	rawgo.local/primitives/particlefilter => ../../primitives/particlefilter
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
