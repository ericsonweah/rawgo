module github.com/ericsonweah/rawgo/examples/sovereign-changepoint-radar

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/changepoint v0.1.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/monitor v0.2.0
	github.com/ericsonweah/rawgo/primitives/particlefilter v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/monitor => ../../primitives/monitor
	github.com/ericsonweah/rawgo/primitives/particlefilter => ../../primitives/particlefilter
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
