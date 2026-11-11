module rawgo.local/examples/sovereign-admm-compressed

go 1.27

require (
	rawgo.local/primitives/admm v0.0.0
	rawgo.local/primitives/changepoint v0.0.0
	rawgo.local/primitives/kalmansmooth v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/admm => ../../primitives/admm
	rawgo.local/primitives/changepoint => ../../primitives/changepoint
	rawgo.local/primitives/kalmansmooth => ../../primitives/kalmansmooth
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
