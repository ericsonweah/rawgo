module github.com/ericsonweah/rawgo/examples/sovereign-admm-compressed

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/admm v0.0.0
	github.com/ericsonweah/rawgo/primitives/changepoint v0.0.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/opt v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/admm => ../../primitives/admm
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
