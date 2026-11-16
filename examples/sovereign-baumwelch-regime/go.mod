module github.com/ericsonweah/rawgo/examples/sovereign-baumwelch-regime

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/baumwelch v0.1.0
	github.com/ericsonweah/rawgo/primitives/belief v0.2.0
	github.com/ericsonweah/rawgo/primitives/changepoint v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/telemetry v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/baumwelch => ../../primitives/baumwelch
	github.com/ericsonweah/rawgo/primitives/belief => ../../primitives/belief
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/telemetry => ../../primitives/telemetry
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
